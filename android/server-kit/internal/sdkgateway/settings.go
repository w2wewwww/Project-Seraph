package sdkgateway

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const ClonePackage = "com.heavenburnsred.seraph"
const GatewayKind = "seraph-android-sdk-gateway"

type ClientFingerprint struct {
	VersionName     string `json:"versionName"`
	VersionCode     int    `json:"versionCode"`
	MetadataVersion int    `json:"metadataVersion"`
	Il2cppBuildID   string `json:"il2cppBuildId"`
	Il2cppSHA256    string `json:"il2cppSha256"`
	MetadataSHA256  string `json:"metadataSha256"`
}

// Fingerprints describe installed bytes; instance and signer scope protect the registry.
func validClientFingerprint(value ClientFingerprint) bool {
	if len(value.VersionName) < 1 || len(value.VersionName) > 64 || strings.Contains(value.VersionName, "..") ||
		value.VersionCode < 1 || value.MetadataVersion < 1 || value.MetadataVersion > 1024 ||
		len(value.Il2cppBuildID) < 8 || len(value.Il2cppBuildID) > 128 || len(value.Il2cppBuildID)%2 != 0 ||
		!lowerHex(value.Il2cppBuildID, len(value.Il2cppBuildID)) || !lowerHex(value.Il2cppSHA256, 64) || !lowerHex(value.MetadataSHA256, 64) {
		return false
	}
	first := value.VersionName[0]
	if !(first >= 'a' && first <= 'z' || first >= 'A' && first <= 'Z' || first >= '0' && first <= '9') {
		return false
	}
	for _, c := range value.VersionName {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._+-", c)) {
			return false
		}
	}
	return true
}

type Settings struct {
	SchemaVersion     int                        `json:"schemaVersion"`
	Kind              string                     `json:"kind"`
	Enabled           bool                       `json:"enabled"`
	InstanceID        string                     `json:"instanceId"`
	PackageName       string                     `json:"packageName"`
	ClientFingerprint ClientFingerprint          `json:"clientFingerprint"`
	ServerURL         string                     `json:"serverUrl"`
	LilypadOrigin     string                     `json:"lilypadOrigin"`
	ConsumerKey       string                     `json:"consumerKey"`
	ConsumerSecret    string                     `json:"consumerSecret"`
	EnableMigration   bool                       `json:"enableMigration"`
	Config            map[string]json.RawMessage `json:"config"`
	instanceRoot      string
}

// String keeps accidental formatted diagnostics from exposing the private key.
func (Settings) String() string { return "Seraph Android SDK settings [private]" }

type instanceMarker struct {
	SchemaVersion            int                `json:"schemaVersion"`
	Kind                     string             `json:"kind"`
	State                    string             `json:"state"`
	InstanceID               string             `json:"instanceId"`
	Target                   string             `json:"target"`
	AssetVersion             string             `json:"assetVersion"`
	ClientFingerprint        *ClientFingerprint `json:"clientFingerprint,omitempty"`
	ContainsImportedAccounts *bool              `json:"containsImportedAccounts"`
	Ports                    struct {
		Game     int `json:"game"`
		Postgres int `json:"postgres"`
		Admin    int `json:"admin"`
	} `json:"ports"`
}

// LoadSettings requires a separate private file, the prepared instance marker,
// the instance's actual game-config path, and matching client/upstream ports.
// Merely passing a file is not the command's explicit enable switch.
func LoadSettings(path, gameConfigPath, listen, expectedUpstream string) (Settings, error) {
	var settings Settings
	absolute, err := filepath.Abs(path)
	if err != nil || filepath.Base(absolute) != "sdk-gateway.json" || filepath.Base(filepath.Dir(absolute)) != "private" {
		return settings, errors.New("SDK configuration must be the instance's private/sdk-gateway.json")
	}
	rootPath := filepath.Dir(filepath.Dir(absolute))
	if err := rejectSymlinkPath(rootPath); err != nil {
		return settings, err
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return settings, errors.New("cannot open SDK test instance")
	}
	defer root.Close()
	body, err := readPrivate(root, "private/sdk-gateway.json", 64<<10)
	if err != nil || strictJSON(body, &settings, true) != nil {
		return settings, errors.New("invalid private SDK configuration")
	}
	if err := settings.validate(); err != nil {
		return Settings{}, err
	}
	markerBody, err := readPrivate(root, "instance.json", 1<<20)
	var marker instanceMarker
	if err != nil || strictJSON(markerBody, &marker, false) != nil || marker.SchemaVersion != 1 || marker.Kind != "seraph-android-test" || marker.State != "prepared" || marker.InstanceID != settings.InstanceID || marker.ContainsImportedAccounts == nil || *marker.ContainsImportedAccounts {
		return Settings{}, errors.New("SDK configuration needs an empty prepared Android test instance")
	}
	// A marker may lag private settings during an interrupted client update.
	// Its descriptor is independent of the server's master-resource version.
	if marker.ClientFingerprint != nil && !validClientFingerprint(*marker.ClientFingerprint) {
		return Settings{}, errors.New("invalid SDK instance client descriptor")
	}
	if marker.Target != "windows-amd64" && marker.Target != "android-arm64" && marker.Target != "linux-arm64" {
		return Settings{}, errors.New("unsupported isolated SDK instance target")
	}
	ports := []int{marker.Ports.Game, marker.Ports.Admin, marker.Ports.Postgres}
	for i, port := range ports {
		if port < 1024 || port > 65535 {
			return Settings{}, errors.New("invalid SDK instance ports")
		}
		for j := 0; j < i; j++ {
			if ports[j] == port {
				return Settings{}, errors.New("SDK instance ports must be distinct")
			}
		}
	}
	gameAbsolute, err := filepath.Abs(gameConfigPath)
	if err != nil || gameAbsolute != filepath.Join(rootPath, "lilypad", "config.android-test.yaml") {
		return Settings{}, errors.New("SDK gateway must use this test instance's game configuration")
	}
	if err := rejectSymlinkWithin(rootPath, gameAbsolute); err != nil {
		return Settings{}, err
	}
	client, _ := loopbackOrigin(settings.ServerURL)
	upstream, _ := loopbackOrigin(settings.LilypadOrigin)
	if settings.LilypadOrigin != expectedUpstream || client.Host != listen || client.Port() != strconv.Itoa(marker.Ports.Admin) || upstream.Port() != strconv.Itoa(marker.Ports.Game) {
		return Settings{}, errors.New("SDK origins, bridge listener and isolated instance do not match")
	}
	settings.instanceRoot = rootPath
	return settings, nil
}

func (s Settings) validate() error {
	if s.SchemaVersion != 1 || s.Kind != GatewayKind || !s.Enabled || s.PackageName != ClonePackage || !lowerHex(s.InstanceID, 32) {
		return errors.New("SDK gateway requires explicit clone and isolated instance settings")
	}
	if !validClientFingerprint(s.ClientFingerprint) {
		return errors.New("invalid SDK client fingerprint")
	}
	if !printableASCII(s.ConsumerKey, 1, 128) || strings.ContainsAny(s.ConsumerKey, "\"\\,") || !lowerHex(s.ConsumerSecret, 64) {
		return errors.New("SDK key must be explicit; local signer secret must be 64 lowercase ASCII hex characters")
	}
	client, err := loopbackOrigin(s.ServerURL)
	if err != nil || client.Scheme != "http" {
		return errors.New("SDK client URL must be an explicit loopback HTTP origin")
	}
	upstream, err := loopbackOrigin(s.LilypadOrigin)
	if err != nil || upstream.Host == client.Host {
		return errors.New("SDK and game origins must use distinct loopback ports")
	}
	if s.Config == nil {
		return errors.New("SDK configuration must contain a JSON config object")
	}
	for name, value := range s.Config {
		if !oauthName(name) || len(value) > 4096 {
			return errors.New("invalid client config key or size")
		}
		var item any
		if strictJSON(value, &item, false) != nil {
			return errors.New("invalid client config value")
		}
		switch v := item.(type) {
		case string, float64, bool, nil:
		case map[string]any:
			if len(v) != 3 || v["value"] == nil {
				return errors.New("client rollout config needs rate_bps, salt and value")
			}
			rate, valid := v["rate_bps"].(float64)
			_, salt := v["salt"].(string)
			if !valid || rate < 0 || rate > 10000 || rate != float64(int(rate)) || !salt {
				return errors.New("invalid client rollout configuration")
			}
		default:
			return errors.New("unsupported client config type")
		}
	}
	return nil
}

func lowerHex(value string, size int) bool {
	if len(value) != size {
		return false
	}
	for _, c := range []byte(value) {
		if c < '0' || c > '9' {
			if c < 'a' || c > 'f' {
				return false
			}
		}
	}
	return true
}

func loopbackOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Path != "" || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("explicit loopback origin required")
	}
	ip := net.ParseIP(u.Hostname())
	port, err := strconv.Atoi(u.Port())
	if ip == nil || !ip.IsLoopback() || err != nil || port < 1024 || port > 65535 || raw != u.Scheme+"://"+u.Host {
		return nil, errors.New("explicit loopback origin and unprivileged port required")
	}
	return u, nil
}

func rejectSymlinkPath(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("SDK instance path unavailable: %s: %v", path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("SDK instance path contains symlink: %s", path)
	}
	return nil
}

// rejectSymlinkWithin checks the instance root and every component below it.
// Android exposes /data/user/0 as a system compatibility symlink on some
// releases, so walking ancestors above the app-private root would reject a
// valid instance before its own files are inspected.
func rejectSymlinkWithin(rootPath, path string) error {
	relative, err := filepath.Rel(rootPath, path)
	if err != nil || relative == ".." || strings.HasPrefix(relative, ".."+string(os.PathSeparator)) {
		return errors.New("SDK path must stay inside the prepared instance")
	}
	current := rootPath
	if err := rejectSymlinkPath(current); err != nil {
		return err
	}
	if relative == "." {
		return nil
	}
	for _, component := range strings.Split(relative, string(os.PathSeparator)) {
		if component == "" || component == "." {
			continue
		}
		current = filepath.Join(current, component)
		if err := rejectSymlinkPath(current); err != nil {
			return err
		}
	}
	return nil
}

func readPrivate(root *os.Root, name string, limit int64) ([]byte, error) {
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("invalid SDK private directory")
		}
	}
	before, err := root.Lstat(name)
	if err != nil || !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("invalid SDK private file")
	}
	f, err := root.OpenFile(name, os.O_RDONLY|noFollowFlag, 0)
	if err != nil {
		return nil, errors.New("cannot open SDK private file")
	}
	defer f.Close()
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) || validatePrivateMode(after) != nil {
		return nil, errors.New("SDK private file identity or permissions changed")
	}
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(body)) > limit {
		return nil, errors.New("invalid SDK private file size")
	}
	return body, nil
}
