package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"lilypad/internal/hashing"
	"lilypad/internal/master"
	"lilypad/internal/model"
	"lilypad/internal/store"
)

// Save sync transfers gameplay tables and quartz. user_version describes the
// receiving client and stays local. Table-version tokens and login identities
// are never transferred or used as content fingerprints.
const saveSyncProtocol = 1

// This client-declared boolean can be absent from server-created login rows.
// The exception describes layout only; saved values and content hashes stay exact.
var syncOptionalFields = map[string]map[string]string{
	"user_login_bonus": {"/_isInitialChecked": "boolean"},
}

type syncContract struct {
	Protocol   int                  `json:"protocol"`
	Format     string               `json:"format"`
	Schema     string               `json:"schemaSha256"`
	Master     string               `json:"masterSha256"`
	Asset      string               `json:"assetVersion"`
	MasterData master.Compatibility `json:"masterData"`
}

type syncSnapshot struct {
	Node     string       `json:"nodeId"`
	Contract syncContract `json:"contract"`
	Digest   string       `json:"digest"`
	Archive  adminArchive `json:"archive"`
}

func syncHash(value any) (string, error) {
	raw, err := hashing.CanonicalJSON(value)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func syncContent(doc adminArchive) (string, error) {
	tables := make(map[string][]store.Row, len(doc.Tables))
	for name, rows := range doc.Tables {
		if name != "user_version" && !(len(rows) == 0 && model.SpecFor(name).Kind == model.Collection) {
			tables[name] = rows
		}
	}
	return syncHash(map[string]any{"tables": tables, "wallet": doc.Extras["paymentBalance"]})
}

func (s *Server) syncContract() syncContract {
	schema, _ := syncHash(map[string]any{"keys": model.Keys(), "localTables": []string{"user_version"}, "emptyKnownCollections": "neutral", "protocol": saveSyncProtocol,
		"masterCompatibility": master.MasterDataAlgorithm, "masterContract": []string{"algorithm", "mode", "dataSha256", "typesSha256", "tableCount", "proofStatus", "error"},
		"optionalFields": syncOptionalFields})
	master := s.master.Fingerprint()
	if s.master.FileCount() == 0 {
		master = ""
	}
	return syncContract{Protocol: saveSyncProtocol, Format: adminArchiveFormat,
		Schema: schema, Master: master, Asset: s.cfg.Asset.Version, MasterData: s.master.Compatibility()}
}

func (s *Server) syncSnapshot(uid int64, snapshot store.Snapshot) (syncSnapshot, error) {
	doc, err := makeAdminArchive(uid, snapshot)
	if err != nil {
		return syncSnapshot{}, err
	}
	digest, err := syncContent(doc)
	return syncSnapshot{Node: s.saveSync.node, Contract: s.syncContract(), Digest: digest, Archive: doc}, err
}

type syncShape struct {
	types map[string]map[string]bool
	open  map[string]bool
}

func (s *syncShape) add(path, kind string) {
	if s.types[path] == nil {
		s.types[path] = map[string]bool{}
	}
	s.types[path][kind] = true
}

func (s *syncShape) visit(value any, path string, depth int) error {
	if depth > 100 {
		return errors.New("save nesting exceeds compatibility boundary")
	}
	switch v := value.(type) {
	case nil:
		s.add(path, "null")
	case map[string]any:
		s.add(path, "object")
		if len(v) == 0 {
			s.open[path] = true
		}
		for key, child := range v {
			key = strings.ReplaceAll(strings.ReplaceAll(key, "~", "~0"), "/", "~1")
			if err := s.visit(child, path+"/"+key, depth+1); err != nil {
				return err
			}
		}
	case []any:
		s.add(path, "array")
		if len(v) == 0 {
			s.open[path] = true
		}
		for _, child := range v {
			if err := s.visit(child, path+"/*", depth+1); err != nil {
				return err
			}
		}
	case []store.Row:
		items := make([]any, len(v))
		for i := range v {
			items[i] = v[i]
		}
		return s.visit(items, path, depth)
	case string:
		s.add(path, "string")
	case bool:
		s.add(path, "boolean")
	case json.Number, int, int32, int64, uint32, uint64, float64:
		s.add(path, "number")
	default:
		return errors.New("unsupported save value type")
	}
	return nil
}

func tableSyncShape(rows []store.Row) (*syncShape, error) {
	shape := &syncShape{types: map[string]map[string]bool{}, open: map[string]bool{}}
	for _, row := range rows {
		if err := shape.visit(row, "", 0); err != nil {
			return nil, err
		}
	}
	// An empty container is unknown only when no populated instance contributed
	// children. One empty row cannot hide a conflicting populated row's schema.
	for path := range shape.open {
		for other := range shape.types {
			if strings.HasPrefix(other, path+"/") {
				delete(shape.open, path)
				break
			}
		}
	}
	return shape, nil
}

func (s *syncShape) unknown(path string) bool {
	for {
		if s.open[path] || s.types[path]["null"] && len(s.types[path]) == 1 {
			return true
		}
		index := strings.LastIndex(path, "/")
		if index < 0 {
			return false
		}
		path = path[:index]
	}
}

func compareSyncShapes(a, b *syncShape) bool {
	for path, kinds := range a.types {
		other, exists := b.types[path]
		if !exists {
			if !b.unknown(path) {
				return false
			}
			continue
		}
		for kind := range kinds {
			if kind != "null" && !other[kind] && !(other["null"] && len(other) == 1) {
				return false
			}
		}
	}
	return true
}

func applySyncOptionalFields(table string, shape *syncShape) error {
	for path, kind := range syncOptionalFields[table] {
		kinds, present := shape.types[path]
		if !present {
			shape.add(path, kind)
			continue
		}
		if len(kinds) != 1 || !kinds[kind] {
			return fmt.Errorf("save field type differs at %s%s", table, path)
		}
	}
	return nil
}

func compatibleSync(a, b syncSnapshot) error {
	if a.Node == b.Node || a.Contract.Protocol != saveSyncProtocol || b.Contract.Protocol != saveSyncProtocol ||
		a.Contract.Format != adminArchiveFormat || b.Contract.Format != adminArchiveFormat ||
		!adminRevisionPattern.MatchString(a.Contract.Schema) || a.Contract.Schema != b.Contract.Schema {
		return errors.New("save protocol or table-key schema differs")
	}
	if !adminRevisionPattern.MatchString(a.Contract.Master) || !adminRevisionPattern.MatchString(b.Contract.Master) {
		return errors.New("loaded master file identity is missing")
	}
	for _, data := range []master.Compatibility{a.Contract.MasterData, b.Contract.MasterData} {
		if data.Error != "" || data.Algorithm != master.MasterDataAlgorithm || data.TableCount < 1 ||
			!adminRevisionPattern.MatchString(data.DataSHA256) || !adminRevisionPattern.MatchString(data.TypesSHA256) ||
			!(data.Mode == "typed-json" && data.ProofStatus == "verified" || data.Mode == "exact-json" && data.ProofStatus == "missing") {
			return errors.New("loaded master compatibility evidence is missing or invalid")
		}
	}
	leftData, rightData := a.Contract.MasterData, b.Contract.MasterData
	if leftData.Mode != rightData.Mode || leftData.TypesSHA256 != rightData.TypesSHA256 || leftData.TableCount != rightData.TableCount {
		return errors.New("loaded master game-table types or coverage differ")
	}
	if leftData.DataSHA256 != rightData.DataSHA256 {
		return errors.New("loaded master game data differs; synchronize matching master data first")
	}
	if len(a.Archive.Tables) == 0 || len(b.Archive.Tables) == 0 {
		return errors.New("complete save table sets differ")
	}
	all := map[string]bool{}
	for name := range a.Archive.Tables {
		all[name] = true
	}
	for name := range b.Archive.Tables {
		all[name] = true
	}
	names := make([]string, 0, len(all))
	for name := range all {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		left, leftExists := a.Archive.Tables[name]
		right, rightExists := b.Archive.Tables[name]
		if !leftExists || !rightExists {
			present := left
			if rightExists {
				present = right
			}
			if present != nil && len(present) == 0 && model.SpecFor(name).Kind == model.Collection {
				continue
			}
			return fmt.Errorf("save table set differs at %s", name)
		}
		if left == nil || right == nil {
			return fmt.Errorf("save table set differs at %s", name)
		}
		if name == "user_version" || (len(left) == 0 || len(right) == 0) && len(syncOptionalFields[name]) == 0 {
			continue
		}
		x, err := tableSyncShape(left)
		if err != nil {
			return err
		}
		y, err := tableSyncShape(right)
		if err != nil {
			return err
		}
		if err := applySyncOptionalFields(name, x); err != nil {
			return err
		}
		if err := applySyncOptionalFields(name, y); err != nil {
			return err
		}
		if len(left) == 0 || len(right) == 0 {
			continue
		}
		if !compareSyncShapes(x, y) || !compareSyncShapes(y, x) {
			return fmt.Errorf("save field shape differs at %s", name)
		}
	}
	return nil
}

func syncDirection(base, local, peer string) string {
	if local == peer {
		return "equal"
	}
	if base == "" {
		return "initial-conflict"
	}
	if local == base {
		return "pull"
	}
	if peer == base {
		return "push"
	}
	return "conflict"
}

type syncConfig struct {
	Enabled   bool   `json:"enabled"`
	LocalUID  int64  `json:"localUserId"`
	PeerUID   int64  `json:"peerUserId"`
	PeerURL   string `json:"peerUrl"`
	PeerToken string `json:"peerToken,omitempty"`
	PeerNode  string `json:"peerNodeId"`
}

type syncResult struct {
	Phase   string `json:"phase"`
	Message string `json:"message"`
	At      int64  `json:"checkedAt"`
	Local   string `json:"localDigest,omitempty"`
	Peer    string `json:"peerDigest,omitempty"`
	Backup  string `json:"backup,omitempty"`
}

type syncDisk struct {
	Protocol int        `json:"protocol"`
	Config   syncConfig `json:"config"`
	Base     string     `json:"baseDigest,omitempty"`
	Last     syncResult `json:"last"`
}

type saveSyncService struct {
	server          *Server
	node, directory string
	runMu           sync.Mutex
	mu              sync.Mutex
	disk            syncDisk
	loadErr         error
	leaseMu         sync.Mutex
	leases          map[string]*syncLease
	users           map[int64]bool
	leaseDuration   time.Duration
}

func newSaveSyncService(s *Server) *saveSyncService {
	id := sha256.Sum256([]byte("lilypad-save-sync-node/1:" + s.adminToken))
	directory, pathErr := filepath.Abs(filepath.Join(s.saveBackupDir(), "save-sync"))
	svc := &saveSyncService{server: s, node: hex.EncodeToString(id[:]), directory: directory,
		disk: syncDisk{Protocol: saveSyncProtocol}, leases: map[string]*syncLease{}, users: map[int64]bool{}, leaseDuration: 30 * time.Second}
	if pathErr != nil {
		svc.loadErr = pathErr
		return svc
	}
	info, err := os.Lstat(directory)
	if errors.Is(err, os.ErrNotExist) {
		return svc
	}
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		svc.loadErr = errors.New("unsafe save sync directory")
		return svc
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		svc.loadErr = err
		return svc
	}
	defer root.Close()
	info, err = root.Lstat("state.json")
	if errors.Is(err, os.ErrNotExist) {
		return svc
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
		svc.loadErr = errors.New("unsafe save sync state")
		return svc
	}
	file, err := root.Open("state.json")
	if err != nil {
		svc.loadErr = err
		return svc
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(raw) > 65536 || decodeAdminEditorJSON(raw, &svc.disk, true) != nil || svc.disk.Protocol != saveSyncProtocol {
		svc.loadErr = errors.New("save sync state cannot be read; preserve it before recovery")
	}
	if svc.disk.Base != "" && !adminRevisionPattern.MatchString(svc.disk.Base) {
		svc.loadErr = errors.New("invalid save sync baseline")
	}
	if svc.disk.Config.Enabled {
		c := svc.disk.Config
		_, err := validateSyncURL(c.PeerURL)
		if err != nil || c.LocalUID <= 0 || c.PeerUID <= 0 || !adminRevisionPattern.MatchString(c.PeerNode) || len(c.PeerToken) < 16 || strings.ContainsAny(c.PeerToken, "\r\n") {
			svc.loadErr = errors.New("invalid persisted save sync pairing")
		}
	}
	return svc
}

func validateSyncURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.RawPath != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("peer must be a server base URL without credentials, query or path")
	}
	if u.Scheme != "https" {
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "http" || ip == nil || !ip.IsLoopback() {
			return nil, errors.New("peer needs HTTPS or an HTTP loopback USB tunnel")
		}
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid peer port")
		}
	}
	u.Path = ""
	return u, nil
}

func syncClient() *http.Client {
	return &http.Client{Timeout: 25 * time.Second, Transport: &http.Transport{Proxy: nil},
		CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("save sync redirects are refused") }}
}

func (svc *saveSyncService) state() syncDisk {
	svc.mu.Lock()
	defer svc.mu.Unlock()
	return svc.disk
}

func (svc *saveSyncService) persist(value syncDisk) error {
	if err := os.MkdirAll(svc.directory, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(svc.directory)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("unsafe save sync directory")
	}
	root, err := os.OpenRoot(svc.directory)
	if err != nil {
		return err
	}
	defer root.Close()
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err = syncAtomicWrite(root, "state.json", raw); err != nil {
		return err
	}
	svc.mu.Lock()
	svc.disk = value
	svc.mu.Unlock()
	return nil
}

func syncAtomicWrite(root *os.Root, name string, raw []byte) error {
	token, err := syncRandomToken()
	if err != nil {
		return err
	}
	tmp := ".sync-" + token + ".tmp"
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer root.Remove(tmp)
	_, err = file.Write(raw)
	if err == nil {
		err = file.Sync()
	}
	err = errors.Join(err, file.Close())
	if err != nil {
		return err
	}
	if err = root.Rename(tmp, name); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		directory, err := root.Open(".")
		if err != nil {
			return err
		}
		err = errors.Join(directory.Sync(), directory.Close())
		if err != nil {
			return err
		}
	}
	return nil
}

func (svc *saveSyncService) preserve(snapshot syncSnapshot) error {
	if err := validSyncSnapshot(snapshot); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(svc.directory, "snapshots"), 0700); err != nil {
		return err
	}
	root, err := os.OpenRoot(filepath.Join(svc.directory, "snapshots"))
	if err != nil {
		return err
	}
	defer root.Close()
	name := snapshot.Node + "-" + strconv.FormatInt(syncArchiveUID(snapshot.Archive), 10) + "-" + snapshot.Digest + ".json"
	if info, err := root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() || info.Size() > adminArchiveLimit+(1<<20) {
			return errors.New("unsafe sync snapshot")
		}
		file, err := root.Open(name)
		if err != nil {
			return err
		}
		raw, readErr := io.ReadAll(io.LimitReader(file, adminArchiveLimit+(1<<20)+1))
		readErr = errors.Join(readErr, file.Close())
		var existing syncSnapshot
		if readErr != nil || decodeAdminEditorJSON(raw, &existing, true) != nil || validSyncSnapshot(existing) != nil ||
			existing.Node != snapshot.Node || existing.Digest != snapshot.Digest || syncArchiveUID(existing.Archive) != syncArchiveUID(snapshot.Archive) {
			return errors.New("existing sync recovery snapshot is corrupt; preserve it before retrying")
		}
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	raw, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return syncAtomicWrite(root, name, raw)
}
