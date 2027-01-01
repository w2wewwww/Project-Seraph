// Package config loads LilyPad configuration from YAML with environment
// overrides. Secrets (DB DSN, signing key) are expected via local config or
// environment and are never committed.
package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"lilypad/internal/protocol"
	"net/url"
	"os"
	"time"

	"gopkg.in/yaml.v3"
)

type TLS struct {
	Enabled bool   `yaml:"enabled"`
	Cert    string `yaml:"cert"`
	Key     string `yaml:"key"`
}

type DB struct {
	DSN string `yaml:"dsn"`
}

type Signing struct {
	Mode          string `yaml:"mode"` // noop | rsa
	PrivateKeyPEM string `yaml:"private_key_pem"`
}

type SMTP struct {
	Host string `yaml:"host"`
	Port int    `yaml:"port"`
	User string `yaml:"user"`
	Pass string `yaml:"pass"`
	From string `yaml:"from"`
}

type Portal struct {
	BaseURL                  string `yaml:"base_url"`
	RequireEmailVerification bool   `yaml:"require_email_verification"`
	SMTP                     SMTP   `yaml:"smtp"`
	// CountryCode/CurrencyCode are reported by the platform shim's
	// payment/purchase/steam/userinfo (the real platform derives them from the
	// Steam store region). Empty = the shim defaults (CN/CNY).
	CountryCode  string `yaml:"country_code"`
	CurrencyCode string `yaml:"currency_code"`
}

type Asset struct {
	Version string `yaml:"version"`
	Hash    string `yaml:"hash"`
}

type Constants struct {
	SystemLock  []any `yaml:"systemLock"`
	LotteryShop []any `yaml:"lotteryShop"`
	// LotteryShopAuto serves the game's gacha tab list from MasterLotteryShop
	// release windows (official behavior) instead of the static LotteryShop
	// allowlist. Overrides pin individual shops on top (see below).
	LotteryShopAuto bool `yaml:"lotteryShopAuto"`
	// LotteryShopOverridesFile is the JSON file holding force-open/close
	// overrides managed via /api/admin/lottery-shops. Required when
	// LotteryShopAuto is on and the admin panel should be able to write.
	LotteryShopOverridesFile string `yaml:"lotteryShopOverridesFile"`
	// AdminToken guards the /api/admin/* routes (X-Admin-Token header).
	// Empty disables the admin surface entirely.
	AdminToken string `yaml:"adminToken"`
	// ServerClockFile persists the adjustable game calendar. Empty uses
	// server-clock.json beside the event or lottery overrides file.
	ServerClockFile string `yaml:"serverClockFile"`
	// WebShopProducts is the platform-catalog product list served by
	// /api/web/shop/product/list as user_web_shop_product rows. The row fields
	// (_masterGamelibProductId, _campaignType, _campaignMode, _priority,
	// _consumable, _endDatetime, _limitedDatetime, _limitedCount) come from the
	// platform's product metadata, not the game master data, so they are
	// configured here. Empty = no web-shop sale running.
	WebShopProducts []any `yaml:"web_shop_products"`
	// NewPlayerGifts is the registration gift set minted into user_server_gift
	// for an account whose registration is still inside NewPlayerGiftDays.
	// Official ships these as ops-pushed server gifts; their payloads are not
	// in the client master, so each entry names a MasterReward group (preferred,
	// self-describing) or one item / hard-currency grant. Empty = disabled.
	NewPlayerGifts []NewPlayerGift `yaml:"newPlayerGifts"`
	// NewPlayerGiftDays bounds both the mint window (an account older than this
	// at login never gets the set) and each gift's expiry, matching the client's
	// own 30-day gift lifetime (GiftUtils.thirtyDaysSeconds). Defaults to 30.
	NewPlayerGiftDays int64 `yaml:"newPlayerGiftDays"`
	// ShopPacks explicitly lists pack SKUs; when ShopPacksAuto is off this is
	// the whole shelf, when it is on these entries pin/override prices (an
	// auto entry with the same id is skipped in favor of the explicit one).
	ShopPacks []ShopPack `yaml:"shopPacks"`
	// ShopPacksAuto discovers the pack shelf from master data instead of the
	// static shopPacks list: production packs and type=0 quartz sales whose
	// effective release window is dated and currently open (plus the
	// account-relative startdash family) is served automatically. The window
	// rules live in master.product.go packWindowOpen/hasDatedWindow.
	ShopPacksAuto bool `yaml:"shopPacksAuto"`
	// ShopPacksAutoPrice is the fallback yen price for auto-discovered packs
	// whose description does not name a 有償クォーツ amount. 0 = 4750.
	ShopPacksAutoPrice int64 `yaml:"shopPacksAutoPrice"`
	// ShopPackOverridesFile is the JSON file holding per-pack force-open/closed
	// and custom-window overrides managed via /api/admin/shop-packs/override.
	// Optional; hot-reloaded on mtime change like lotteryShopOverridesFile.
	ShopPackOverridesFile string `yaml:"shopPackOverridesFile"`
	// EventOverridesFile is the JSON file holding per-event schedule
	// overrides (force open/closed or custom window); see
	// internal/master/eventoverrides.go. Empty disables persistence.
	EventOverridesFile string `yaml:"eventOverridesFile"`
	// ExchangeOverridesFile holds independent exchange-shop schedules. Empty
	// uses exchange-overrides.json beside the event overrides file.
	ExchangeOverridesFile string `yaml:"exchangeOverridesFile"`
	// PurchaseLedgerFile is the JSON file holding the per-account purchase
	// counts written by the admin simulated-purchase endpoint
	// (/api/admin/shop-packs/purchase). Optional.
	PurchaseLedgerFile string `yaml:"purchaseLedgerFile"`
}

// NewPlayerGift is one registration-gift entry. rewardGroup expands every
// MasterReward row of that groupLabel into its own gift (item id, amount and
// reason all come from master); otherwise num with category 1 needs itemId or
// itemLabel, and category 99 (無償クォーツ) needs no item. reasonLabel/reasonId
// override the master reason for the single-item form.
type NewPlayerGift struct {
	RewardGroup string `yaml:"rewardGroup"`
	Category    int64  `yaml:"category"`
	ItemID      int64  `yaml:"itemId"`
	ItemLabel   string `yaml:"itemLabel"`
	Num         int64  `yaml:"num"`
	ReasonID    int64  `yaml:"reasonId"`
	ReasonLabel string `yaml:"reasonLabel"`
}

// ShopPack is one configured pack SKU. productId is the MasterGamelibProduct
// id; priority and consumable default to after-the-ladder and repeatable.
type ShopPack struct {
	ProductID  int64 `yaml:"productId"`
	Price      int64 `yaml:"price"`
	ChargeGem  int64 `yaml:"chargeGem"`
	Priority   int   `yaml:"priority"`
	Consumable *int  `yaml:"consumable"`
	// LimitedCount caps purchases per account (payload limited_count).
	// 0 = official default of 1 for paid packs.
	LimitedCount int `yaml:"limitedCount"`
}

type Gem struct {
	// ValidateCost prefers a known master quartz cost for gem-paid requests.
	// Missing/non-quartz master entries fall back to the declared cost; zero
	// declared cost stays zero. False always trusts declared cost. Defaults true.
	ValidateCost *bool `yaml:"validate_cost"`
}

type Config struct {
	Listen   string `yaml:"listen"`
	TLS      TLS    `yaml:"tls"`
	DB       DB     `yaml:"db"`
	DataDir  string `yaml:"data_dir"`
	Fixtures string `yaml:"fixtures"`
	// Deprecated compatibility field: client push baselines are always checked.
	EnforcePushBaseline bool      `yaml:"enforce_push_baseline"`
	Signing             Signing   `yaml:"signing"`
	Portal              Portal    `yaml:"portal"`
	Asset               Asset     `yaml:"asset"`
	Constants           Constants `yaml:"constants"`
	Gem                 Gem       `yaml:"gem"`
}

// GemValidateCost reports whether gacha costs are taken from master data
// (server-authoritative). Defaults to true when unset.
func (c *Config) GemValidateCost() bool {
	return c.Gem.ValidateCost == nil || *c.Gem.ValidateCost
}

// Load reads YAML from path, applies defaults, then environment overrides.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	c := &Config{}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil {
		return nil, fmt.Errorf("config: parse %s: %w", path, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("config: expected exactly one YAML document")
	}
	applyDefaults(c)
	overrideEnv(c)
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) Validate() error {
	if c.Signing.Mode != "noop" && c.Signing.Mode != "rsa" {
		return fmt.Errorf("config: signing.mode must be noop or rsa")
	}
	if c.Signing.Mode == "rsa" && c.Signing.PrivateKeyPEM == "" {
		return fmt.Errorf("config: rsa requires private_key_pem")
	}
	if c.TLS.Enabled && (c.TLS.Cert == "" || c.TLS.Key == "") {
		return fmt.Errorf("config: TLS requires cert and key")
	}
	u, err := url.Parse(c.Portal.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return fmt.Errorf("config: portal.base_url must be an absolute HTTP(S) URL")
	}
	if c.Portal.SMTP.Port < 0 || c.Portal.SMTP.Port > 65535 {
		return fmt.Errorf("config: invalid SMTP port")
	}
	if c.Portal.RequireEmailVerification && (c.Portal.SMTP.Host == "" || c.Portal.SMTP.From == "") {
		return fmt.Errorf("config: email verification requires SMTP host and from")
	}
	for _, entry := range []struct{ src, dst any }{{c.Constants.SystemLock, &[]protocol.SystemLock{}}, {c.Constants.LotteryShop, &[]int{}}, {c.Constants.WebShopProducts, &[]map[string]any{}}} {
		raw, err := json.Marshal(entry.src)
		if err != nil {
			return fmt.Errorf("config: invalid constants: %w", err)
		}
		if err := json.Unmarshal(raw, entry.dst); err != nil {
			return fmt.Errorf("config: invalid constants: %w", err)
		}
	}
	if c.Constants.NewPlayerGiftDays <= 0 || c.Constants.NewPlayerGiftDays > int64((1<<63-1)/(24*time.Hour)) {
		return fmt.Errorf("config: constants.newPlayerGiftDays must be between 1 and 106751")
	}
	for i, g := range c.Constants.NewPlayerGifts {
		if g.RewardGroup != "" {
			continue // every field of a group entry comes from master
		}
		if g.Num <= 0 {
			return fmt.Errorf("config: constants.newPlayerGifts[%d] needs num > 0 (or a rewardGroup)", i)
		}
		switch g.Category {
		case 0, 1:
			if g.ItemID == 0 && g.ItemLabel == "" {
				return fmt.Errorf("config: constants.newPlayerGifts[%d] needs itemId or itemLabel", i)
			}
		case 99:
		default:
			return fmt.Errorf("config: constants.newPlayerGifts[%d] category %d must be 1 (item) or 99 (無償クォーツ); use rewardGroup for the rest", i, g.Category)
		}
	}
	for i, p := range c.Constants.ShopPacks {
		if p.ProductID == 0 {
			return fmt.Errorf("config: constants.shopPacks[%d] needs productId", i)
		}
		if p.Price <= 0 {
			return fmt.Errorf("config: constants.shopPacks[%d] needs a JPY price", i)
		}
	}
	return nil
}

func applyDefaults(c *Config) {
	if c.Listen == "" {
		c.Listen = ":8443"
	}
	if c.Signing.Mode == "" {
		c.Signing.Mode = "noop"
	}
	if c.Portal.BaseURL == "" {
		c.Portal.BaseURL = "http://localhost:8443"
	}
	if c.Constants.NewPlayerGiftDays == 0 {
		c.Constants.NewPlayerGiftDays = 30
	}
}

func overrideEnv(c *Config) {
	if v := os.Getenv("LILYPAD_LISTEN"); v != "" {
		c.Listen = v
	}
	if v := os.Getenv("LILYPAD_DB_DSN"); v != "" {
		c.DB.DSN = v
	}
	if v, present := os.LookupEnv("LILYPAD_DATA_DIR"); present {
		c.DataDir = v
	}
	if v := os.Getenv("LILYPAD_FIXTURES"); v != "" {
		c.Fixtures = v
	}
	if v := os.Getenv("LILYPAD_SIGNING_PRIVATE_KEY_PEM"); v != "" {
		c.Signing.PrivateKeyPEM = v
	}
}
