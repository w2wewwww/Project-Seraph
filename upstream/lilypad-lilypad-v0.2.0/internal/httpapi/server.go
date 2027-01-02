// Package httpapi implements the game-API HTTP surface: it decodes the wire
// codec, dispatches by route, then encodes and signs the response. Handlers are
// pinned to captured traffic shapes (see internal/protocol).
package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"lilypad/internal/account"
	"lilypad/internal/buildinfo"
	"lilypad/internal/clientversion"
	"lilypad/internal/codec"
	"lilypad/internal/config"
	"lilypad/internal/gameclock"
	"lilypad/internal/gem"
	"lilypad/internal/master"
	"lilypad/internal/protocol"
	"lilypad/internal/sign"
	"lilypad/internal/store"
)

// Server holds the game-API dependencies and route table.
type Server struct {
	cfg      *config.Config
	signer   sign.Signer
	accounts account.Provider
	store    store.Store             // optional; enables DeltaComm save-sync routes when non-nil
	master   *master.Data            // optional; enables economy RPC routes when non-nil
	gems     gem.Store               // optional; set when the store implements gem.Store
	sessions store.SessionStore      // optional; set when the store implements it (401 session guard)
	versions *clientversion.Registry // installed-build version from clientpatch reports
	clock    *gameclock.Clock
	log      *slog.Logger

	systemLocks []protocol.SystemLock
	lotteryShop []int

	// Auto lottery-shop scheduling (official MasterRelease windows). When
	// poolsAuto is on, the served lotteryShop list is derived from release
	// windows and adjusted by force-open/closed overrides persisted in
	// poolOverridesPath; see pools.go.
	poolsAuto         bool
	adminToken        string
	poolOverridesPath string

	poolMu             sync.Mutex
	pools              []int
	poolsAt            time.Time
	poolsClockRevision uint64
	poolOverrides      map[int64]string
	poolWindows        map[int64]poolWindow
	poolOverridesMT    time.Time

	// webShopProducts is the configured user_web_shop_product row set served
	// by /api/web/shop/product/list (from cfg.Constants.WebShopProducts).
	webShopProducts []map[string]any

	// regGifts is the resolved registration gift set minted into
	// user_server_gift for a still-new account (see reggift.go).
	regGifts []regGiftRow

	// purchases is the simulated-purchase ledger (per-account per-product
	// counts, JSON persisted; see purchases.go).
	purchases       *purchaseLedger
	confirmLauncher func(*http.Request, purchaseConfirm, string)

	mux      *chi.Mux
	saveSync *saveSyncService
}

// New wires the router and precomputes config-derived constants. st and md
// may be nil (canned/Phase-2 builds); the DeltaComm save-sync routes register
// only with a store, and the economy RPC routes only with both a store and
// master data.
func New(cfg *config.Config, signer sign.Signer, accounts account.Provider, st store.Store, md *master.Data, log *slog.Logger) *Server {
	if log == nil {
		log = slog.Default()
	}
	s := &Server{cfg: cfg, signer: signer, accounts: accounts, store: st, master: md, log: log,
		purchases: &purchaseLedger{path: cfg.Constants.PurchaseLedgerFile}, clock: gameclock.New()}
	if gs, ok := st.(gem.Store); ok {
		s.gems = gs
	}
	if ss, ok := st.(store.SessionStore); ok {
		s.sessions = ss
	}
	var gvs clientversion.GlobalStore
	if gs, ok := st.(clientversion.GlobalStore); ok {
		gvs = gs
	}
	s.versions = clientversion.New(gvs, log)

	// Config constants are loaded as generic YAML; normalize to typed shapes once.
	_ = convert(cfg.Constants.SystemLock, &s.systemLocks)
	_ = convert(cfg.Constants.LotteryShop, &s.lotteryShop)
	_ = convert(cfg.Constants.WebShopProducts, &s.webShopProducts)
	if s.systemLocks == nil {
		s.systemLocks = []protocol.SystemLock{}
	}
	if s.lotteryShop == nil {
		s.lotteryShop = []int{}
	}
	s.poolsAuto = cfg.Constants.LotteryShopAuto
	s.adminToken = cfg.Constants.AdminToken
	s.saveSync = newSaveSyncService(s)
	s.poolOverridesPath = cfg.Constants.LotteryShopOverridesFile
	if regGifts, err := buildRegGifts(md, cfg.Constants.NewPlayerGifts); err != nil {
		log.Error("newPlayerGifts disabled", "err", err)
	} else {
		s.regGifts = regGifts
	}
	if packs, err := shopPackSKUs(md, cfg.Constants.ShopPacks); err != nil {
		log.Error("shopPacks disabled", "err", err)
	} else if md != nil {
		md.SetShopPacks(packs)
	}
	if md != nil && cfg.Constants.PurchaseLedgerFile != "" {
		md.SetProductPricesPath(filepath.Join(filepath.Dir(cfg.Constants.PurchaseLedgerFile), "shop-product-prices.json"))
	}
	if cfg.Constants.ShopPacksAuto {
		md.SetShopPacksAuto(true, cfg.Constants.ShopPacksAutoPrice)
		log.Info("shopPacks auto-discovery enabled",
			"explicitPacks", len(cfg.Constants.ShopPacks),
			"fallbackPrice", cfg.Constants.ShopPacksAutoPrice)
	}
	if cfg.Constants.ShopPackOverridesFile != "" {
		md.SetPackOverridesPath(cfg.Constants.ShopPackOverridesFile)
	}
	if cfg.Constants.EventOverridesFile != "" {
		md.SetEventOverridesPath(cfg.Constants.EventOverridesFile)
	}
	exchangePath := cfg.Constants.ExchangeOverridesFile
	if exchangePath == "" && s.adminToken != "" {
		exchangePath = filepath.Join(filepath.Dir(cfg.Constants.EventOverridesFile), "exchange-overrides.json")
	}
	md.SetExchangeOverridesPath(exchangePath)
	s.poolOverrides = map[int64]string{}
	s.poolWindows = map[int64]poolWindow{}

	r := chi.NewRouter()
	r.Use(maxBodyMiddleware)
	r.Use(s.clockMiddleware)
	r.Use(s.masterMiddleware)
	r.Use(s.requestMiddleware)
	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		buildinfo.SetHeaders(w)
		w.Header().Set("X-Lilypad-Master-SHA256", md.Fingerprint())
		w.Header().Set("X-Lilypad-Master-Files", strconv.Itoa(md.FileCount()))
		data := md.Compatibility()
		w.Header().Set("X-Lilypad-Master-Data-SHA256", data.DataSHA256)
		w.Header().Set("X-Lilypad-Master-Types-SHA256", data.TypesSHA256)
		w.Header().Set("X-Lilypad-Master-Game-Tables", strconv.Itoa(data.TableCount))
		w.Header().Set("X-Lilypad-Master-Compatibility", data.Mode+":"+data.ProofStatus)
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "ok")
	})
	r.Get("/readyz", func(w http.ResponseWriter, r *http.Request) {
		buildinfo.SetHeaders(w)
		w.Header().Set("X-Lilypad-Master-SHA256", md.Fingerprint())
		w.Header().Set("X-Lilypad-Master-Files", strconv.Itoa(md.FileCount()))
		data := md.Compatibility()
		w.Header().Set("X-Lilypad-Master-Data-SHA256", data.DataSHA256)
		w.Header().Set("X-Lilypad-Master-Types-SHA256", data.TypesSHA256)
		w.Header().Set("X-Lilypad-Master-Game-Tables", strconv.Itoa(data.TableCount))
		w.Header().Set("X-Lilypad-Master-Compatibility", data.Mode+":"+data.ProofStatus)
		if cfg.DataDir != "" && md == nil || cfg.DB.DSN != "" && st == nil {
			http.Error(w, "required dependency unavailable", http.StatusServiceUnavailable)
			return
		}
		if p, ok := st.(interface{ Ping(context.Context) error }); ok {
			if err := p.Ping(r.Context()); err != nil {
				http.Error(w, "database unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		_, _ = io.WriteString(w, "ok")
	})
	r.Post("/api/app/start", s.handleAppStart)
	r.Post("/api/clientpatch/version", s.handleClientVersionReport)
	r.Post("/api/user/client/id", s.handleClientID)
	if st != nil {
		r.Post("/api/user/confirm", s.handleConfirm)
		r.Post("/api/user/pull", s.handlePull)
		r.Post("/api/user/push", s.handlePush)
		r.Post("/api/user/migration/prepare", s.handleMigrationPrepare)
		r.Post("/api/user/migration/id", s.handleMigrationID)
		r.Post("/api/random/setup", s.handleRandomSetup)
		// Economy RPCs that compute server-authoritative rewards from master data.
		r.Post("/api/lottery/draw", s.handleLotteryDraw)
		r.Post("/api/lottery/card/exchange", s.handleLotteryCardExchange)
		r.Post("/api/item/lottery/draw", s.handleItemLotteryDraw)
		r.Post("/api/mission/loop/receive", s.handleLoopMissionReceive)
		r.Post("/api/lottery/prepare", s.handleLotteryPrepare)
		r.Post("/api/daily/update", s.handleDailyUpdate)
		r.Post("/api/mission/receive", s.handleMissionReceive)
		r.Post("/api/gift/receive", s.handleGiftReceive)
		r.Post("/api/invite/reward/receive", s.handleInviteRewardReceive)
		r.Post("/api/stockable_regular_reward/receive", s.handleStockableRegularRewardReceive)
		r.Post("/api/web/shop/product/list", s.handleWebShopProductList)
		r.Post("/api/stamina/recover", s.handleStaminaRecover)
		r.Post("/api/spirit/recover", s.handleSpiritRecover)
		r.Post("/api/life/recover", s.handleLifeRecover)
		r.Post("/api/user/profile", s.handleUserProfile)
		r.Post("/api/live/ranking", s.handleLiveRanking)
		r.Post("/api/arcade/ranking/list", s.handleArcadeRankingList)
		r.Post("/api/user/other/arcade/result/fetch", s.handleArcadeResultFetch)
		r.Post("/api/wave_battle/ranking/list", s.handleWaveBattleRankingList)
		r.Post("/api/user/other/wave_battle/result/fetch", s.handleWaveBattleResultFetch)
		r.Post("/api/octopus/hunting/ranking/list", s.handleOctopusRankingList)
	}
	// Server-admin surface (pool management). Plain JSON, X-Admin-Token
	// guarded, session-independent; see pools.go.
	r.Get("/api/admin/lottery-shops", s.handleAdminLotteryShops)
	r.Get("/api/admin/server-clock", s.handleAdminServerClock)
	r.Post("/api/admin/server-clock", s.handleAdminServerClockChange)
	r.Post("/api/admin/lottery-shops/override", s.handleAdminLotteryOverride)
	r.Get("/api/admin/shop-packs", s.handleAdminShopPacks)
	r.Post("/api/admin/shop-packs/override", s.handleAdminPackOverride)
	r.Post("/api/admin/shop-packs/purchase", s.handleAdminPackPurchase)
	r.Post("/api/admin/shop-packs/repair-items", s.handleAdminPackItemRepair)
	r.Post("/api/admin/lottery/repair-payment", s.handleAdminLotteryPaymentRepair)
	r.Post("/api/admin/lottery/repair-paid-payment", s.handleAdminLotteryPaidRepair)
	// 外部购买确认：插件拦截 queryOrder 后请求拉起浏览器确认页，玩家在
	// 游戏外确认/取消；插件轮询 confirm-status 拿结果后才继续状态机。
	r.Post("/api/admin/shop-packs/confirm-request", s.handleAdminPackConfirmRequest)
	r.Get("/api/admin/shop-packs/confirm-status", s.handleAdminPackConfirmStatus)
	r.Post("/api/admin/subscription/confirm-request", s.handleAdminSubscriptionConfirmRequest)
	r.Get("/api/admin/subscription/confirm-status", s.handleAdminPackConfirmStatus)
	r.Get("/confirm/{token}", s.handlePurchaseConfirmPage)
	r.Post("/confirm/{token}/decide", s.handlePurchaseConfirmDecide)
	// 礼物箱道具发放（admin 面板）：mint 进 user_server_gift，游戏内领取
	r.Post("/api/admin/gift/grant", s.handleAdminGiftGrant)
	r.Get("/api/admin/gift/list", s.handleAdminGiftList)
	r.Get("/api/admin/gift/catalog", s.handleAdminGiftCatalog)
	r.Post("/api/admin/gift/delete", s.handleAdminGiftDelete)
	r.Get("/api/admin/events", s.handleAdminEvents)
	r.Post("/api/admin/events/override", s.handleAdminEventOverride)
	r.Get("/api/admin/exchange-shops", s.handleAdminExchangeShops)
	r.Post("/api/admin/exchange-shops/override", s.handleAdminExchangeOverride)
	r.Get("/api/admin/save/state", s.handleAdminSaveState)
	r.Post("/api/admin/save/modify", s.handleAdminSaveModify)
	r.Get("/api/admin/save/export", s.handleAdminSaveExport)
	r.Post("/api/admin/save/import", s.handleAdminSaveImport)
	r.Get("/save-sync", s.handleSaveSyncPage)
	r.Get("/save-sync/", s.handleSaveSyncPage)
	r.Get("/api/admin/save-sync/status", s.handleSaveSyncStatus)
	r.Post("/api/admin/save-sync/configure", s.handleSaveSyncConfigure)
	r.Post("/api/admin/save-sync/run", s.handleSaveSyncRun)
	r.Post("/api/admin/save-sync/resolve", s.handleSaveSyncRun)
	r.Post("/api/admin/save-sync/prepare", s.handleSaveSyncPrepare)
	r.Post("/api/admin/save-sync/commit", s.handleSaveSyncLease)
	r.Post("/api/admin/save-sync/release", s.handleSaveSyncLease)
	// 月费订阅：原生流程（方案/契约 → queryOrder）由 ShopFix 拦截后到此结算。
	r.Get("/api/admin/subscription/products", s.handleAdminSubscriptionProducts)
	r.Post("/api/admin/subscription/purchase", s.handleAdminSubscriptionPurchase)
	// 支付网关协议探测：clientpatch 把 PAYMENT 平台 base 重写到本地址，
	// 客户端的网关请求（queryOrder/submit/…）会打到未实现路径。记录方法/
	// 路径/请求体前 400 字节，用于逆向确认协议形状后逐个实现。
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 400))
		s.log.Warn("payment-gateway probe: unimplemented route",
			"method", r.Method, "path", r.URL.Path, "query", r.URL.RawQuery,
			"body", string(body), "ct", r.Header.Get("Content-Type"))
		writeAdminJSON(w, http.StatusNotFound, map[string]any{"result": "NG", "code": 404, "message": "not found"})
	})
	s.mux = r
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }

// Handler exposes the underlying router (for mounting alongside Portal/shim).
func (s *Server) Handler() http.Handler { return s.mux }

// --- handlers ---

func (s *Server) handleAppStart(w http.ResponseWriter, r *http.Request) {
	var req protocol.AppStartRequest
	if err := s.decode(r, &req); err != nil {
		s.log.Warn("app/start decode", "err", err) // lenient: proceed with zero values
	}
	assetVersion, assetHash := s.cfg.Asset.Version, s.cfg.Asset.Hash
	if rep, ok := s.versions.Resolve(r.Header.Get("x-clientpatch-id")); ok &&
		rep.AssetVersion != "" && rep.AssetHash != "" {
		assetVersion, assetHash = rep.AssetVersion, rep.AssetHash
	}
	// Private clients use local Lua/master data; this server does not publish
	// the official Lua integrity manifest required by newer startup flows.
	s.respond(w, r, protocol.AppStartResponse{
		Code:                      0,
		AssetVersion:              assetVersion,
		AssetHash:                 assetHash,
		LuaIntegrityCheckDisabled: true,
		Tables:                    []any{},
		Hashes:                    []any{},
		ServerCommand:             []any{},
		SystemLock:                s.systemLocks,
		LotteryShop:               s.lotteryShopIDs(r.Context()),
	})
}

// clientVersionReport is the plain-JSON body clientpatch POSTs at game launch.
// It is NOT codec-encoded (clientpatch sends application/json directly), unlike
// the game's own /api/* routes.
type clientVersionReport struct {
	ClientID       string `json:"clientId"`
	ProgramVersion string `json:"programVersion"`
	AssetVersion   string `json:"assetVersion"`
	AssetHash      string `json:"assetHash"`
}

// handleClientVersionReport records a clientpatch launch report, keyed by its
// client ID, and advances the global latest. Unauthenticated, like /healthz: it
// sits on the same trust boundary as the rest of the private server.
func (s *Server) handleClientVersionReport(w http.ResponseWriter, r *http.Request) {
	var req clientVersionReport
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, `{"status":"bad request"}`, http.StatusBadRequest)
		return
	}
	if req.ClientID == "" || req.AssetVersion == "" || req.AssetHash == "" || len(req.ClientID) > 128 || len(req.AssetVersion) > 64 || len(req.ProgramVersion) > 64 || len(req.AssetHash) > 128 {
		http.Error(w, `{"status":"missing fields"}`, http.StatusBadRequest)
		return
	}
	s.versions.Report(req.ClientID, clientversion.Report{
		ProgramVersion: req.ProgramVersion,
		AssetVersion:   req.AssetVersion,
		AssetHash:      req.AssetHash,
	})
	s.log.Info("clientpatch version report",
		"client", req.ClientID,
		"program", req.ProgramVersion,
		"asset", req.AssetVersion,
		"hash", req.AssetHash,
	)
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, `{"status":"ok"}`)
}

func (s *Server) handleClientID(w http.ResponseWriter, r *http.Request) {
	var req protocol.ClientIDRequest
	if err := s.decode(r, &req); err != nil {
		s.log.Warn("client/id decode", "err", err)
	}
	id := req.XUID
	if id == "" {
		id = r.Header.Get("x-player-id")
	}
	userID, ok := s.resolvePlayer(r.Context(), id)
	if !ok {
		s.fail(w, r, 1, "missing x_uid")
		return
	}
	if !s.recordSessionBase(r, userID) {
		s.fail(w, r, 1, "could not start session")
		return
	}
	s.respond(w, r, protocol.ClientIDResponse{
		UserID:        userID,
		ServerCommand: []any{},
		SystemLock:    s.systemLocks,
	})
}

// handleMigrationID answers POST /api/user/migration/id during the 引き継ぎ
// takeover: it returns the game userId for the migrated account (identified by the
// x-player-id XUID the client sends after the platform migration/code/verify).
// The response shape is Migration.Id : ResponsePayload { userId }, identical to
// client/id. The game's DataMigrationIdGetState reads userId and isUserExists()
// gates login on it, so a missing route (404) aborts to the title screen.
func (s *Server) handleMigrationID(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.playerID(r)
	if !ok {
		s.fail(w, r, 1, "missing x-player-id")
		return
	}
	if !s.recordSessionBase(r, userID) {
		s.fail(w, r, 1, "could not start session")
		return
	}
	s.respond(w, r, protocol.ClientIDResponse{
		UserID:        userID,
		ServerCommand: []any{},
		SystemLock:    s.systemLocks,
	})
}

// --- codec plumbing ---

func (s *Server) decode(r *http.Request, dst any) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("read body: %w", err)
	}
	if len(body) == 0 {
		return nil // empty / hdr-only bodies are tolerated
	}
	if err := codec.DecodeInto(body, dst); err != nil {
		return err
	}
	return nil
}

func (s *Server) respond(w http.ResponseWriter, _ *http.Request, obj any) {
	wire, err := codec.Encode(obj)
	if err != nil {
		s.log.Error("encode response", "err", err)
		http.Error(w, "encode error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	if sig, ok := s.signer.Sign(wire); ok {
		w.Header().Set("x-signature", sig)
	}
	w.WriteHeader(http.StatusOK)
	if _, err := w.Write(wire); err != nil {
		s.log.Warn("write response", "err", err)
	}
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, code int, msg string) {
	s.respond(w, r, protocol.FailedResponse{Code: code, Message: msg})
}

// maxRequestBody bounds the compressed request body. Codec bodies are
// gzip-compressed JSON, so this is generous headroom; the decompressed size is
// separately bounded by the codec.
const maxRequestBody = 16 << 20 // 16 MiB

// maxBodyMiddleware caps the request body size to mitigate memory-exhaustion DoS.
func maxBodyMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit := int64(maxRequestBody)
		if r.Method == http.MethodPost && (r.URL.Path == "/api/admin/save/import" || r.URL.Path == "/api/admin/save-sync/commit") {
			limit = adminArchiveLimit + (1 << 20)
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
		next.ServeHTTP(w, r)
	})
}

// convert re-encodes src (generic YAML/JSON values) into the typed dst.
func convert(src, dst any) error {
	b, err := json.Marshal(src)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}

// emptyMapAsArray mirrors the client's serializer, which renders an empty
// dictionary as a JSON array. Non-empty maps serialize as objects.
func emptyMapAsArray[T any](m map[string]T) any {
	if len(m) == 0 {
		return []any{}
	}
	return m
}
