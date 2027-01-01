package sdkgateway

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const registryDirectory = "state/sdk-gateway"
const registryFile = registryDirectory + "/registry.json"
const maxDevices = 512
const maxNonces = 4096
const maxConsumerMigrations = 64

type pendingMigration struct {
	Alias           string `json:"alias"`
	TokenSHA256     string `json:"tokenSha256"`
	Expires         int64  `json:"expires,omitempty"`
	SourceOwnerUUID string `json:"sourceOwnerUuid,omitempty"`
}

// A fresh SDK has no requestor identity while checking migration credentials.
// Keep only the verified alias and a short-lived token digest until completion
// supplies the installation public key. This record grants no account access.
type consumerMigration struct {
	Alias           string `json:"alias"`
	TokenSHA256     string `json:"tokenSha256"`
	Expires         int64  `json:"expires"`
	SourceOwnerUUID string `json:"sourceOwnerUuid,omitempty"`
}

type deviceRecord struct {
	UUID string `json:"uuid"`
	// New records store a framed consumer/device/public-key installation hash.
	// Legacy records retain their raw device ID and pinned key unchanged.
	DeviceID     string            `json:"deviceId"`
	PublicKeyDER string            `json:"publicKeyDer"`
	CreatedAt    int64             `json:"createdAt"`
	Aliases      []string          `json:"aliases,omitempty"`
	Pending      *pendingMigration `json:"pendingMigration,omitempty"`
}

func installationID(consumerKey, deviceID, publicKeyDER string) string {
	identity, _ := json.Marshal([]string{"seraph-android-sdk-installation-v1", consumerKey, deviceID, publicKeyDER})
	hash := sha256.Sum256(identity)
	return "sdk-install-" + hex.EncodeToString(hash[:])
}

type nonceRecord struct {
	SHA256  string `json:"sha256"`
	Expires int64  `json:"expires"`
}

type registryState struct {
	SchemaVersion      int                 `json:"schemaVersion"`
	Kind               string              `json:"kind"`
	InstanceID         string              `json:"instanceId"`
	PackageName        string              `json:"packageName"`
	Fingerprint        ClientFingerprint   `json:"clientFingerprint"`
	ConsumerKey        string              `json:"consumerKey"`
	SecretSHA256       string              `json:"secretSha256"`
	LastRealUnix       int64               `json:"lastRealUnix"`
	Devices            []deviceRecord      `json:"devices"`
	Nonces             []nonceRecord       `json:"nonces"`
	ConsumerMigrations []consumerMigration `json:"consumerMigrations,omitempty"`
}

type registry struct {
	root     *os.Root
	lock     *os.File
	info     os.FileInfo
	state    registryState
	poisoned bool
}

func openRegistry(settings Settings) (result *registry, err error) {
	if settings.instanceRoot == "" || !validClientFingerprint(settings.ClientFingerprint) {
		return nil, errors.New("SDK settings must be loaded from an isolated private file")
	}
	root, err := os.OpenRoot(settings.instanceRoot)
	if err != nil {
		return nil, errors.New("cannot open SDK registry instance")
	}
	r := &registry{root: root}
	defer func() {
		if err != nil {
			_ = r.close()
		}
	}()
	stateInfo, err := root.Lstat("state")
	if err != nil || !stateInfo.IsDir() || stateInfo.Mode()&os.ModeSymlink != 0 || validatePrivateMode(stateInfo) != nil {
		return nil, errors.New("invalid private SDK state directory")
	}
	if err = root.Mkdir(registryDirectory, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, errors.New("cannot create SDK registry directory")
	}
	dirInfo, err := root.Lstat(registryDirectory)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || validatePrivateMode(dirInfo) != nil {
		return nil, errors.New("invalid SDK registry directory identity or permissions")
	}
	dir, err := root.Open(registryDirectory)
	if err != nil {
		return nil, errors.New("cannot inspect SDK registry directory")
	}
	names, err := dir.Readdirnames(-1)
	_ = dir.Close()
	if err != nil {
		return nil, errors.New("cannot inspect SDK registry files")
	}
	for _, name := range names {
		if name != "registry.json" && name != "registry.lock" {
			return nil, errors.New("unknown SDK registry file; preserve it for explicit recovery")
		}
	}
	lockName := registryDirectory + "/registry.lock"
	before, statErr := root.Lstat(lockName)
	if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return nil, errors.New("cannot inspect SDK registry lock")
	}
	if statErr == nil && (!before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 || validatePrivateMode(before) != nil) {
		return nil, errors.New("invalid SDK registry lock")
	}
	r.lock, err = root.OpenFile(lockName, os.O_CREATE|os.O_RDWR|noFollowFlag, 0600)
	if err != nil {
		return nil, errors.New("cannot open SDK registry lock")
	}
	after, err := r.lock.Stat()
	if err != nil || validatePrivateMode(after) != nil || statErr == nil && !os.SameFile(before, after) {
		return nil, errors.New("SDK registry lock changed")
	}
	if err = lockExclusive(r.lock); err != nil {
		return nil, errors.New("SDK registry is already in use")
	}
	secretHash := sha256.Sum256([]byte(settings.ConsumerSecret))
	expected := registryState{SchemaVersion: 1, Kind: GatewayKind + "-registry", InstanceID: settings.InstanceID, PackageName: settings.PackageName, Fingerprint: settings.ClientFingerprint, ConsumerKey: settings.ConsumerKey, SecretSHA256: hex.EncodeToString(secretHash[:]), Devices: []deviceRecord{}, Nonces: []nonceRecord{}}
	migrateFingerprint := false
	r.info, err = root.Lstat(registryFile)
	if errors.Is(err, os.ErrNotExist) {
		body, marshalErr := json.MarshalIndent(expected, "", "  ")
		if marshalErr != nil {
			return nil, marshalErr
		}
		file, createErr := root.OpenFile(registryFile, os.O_CREATE|os.O_EXCL|os.O_WRONLY|noFollowFlag, 0600)
		if createErr != nil {
			return nil, errors.New("cannot create SDK registry")
		}
		_, err = file.Write(append(body, '\n'))
		if err == nil {
			err = file.Sync()
		}
		closeErr := file.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = syncRegistryDirectory(root, registryDirectory)
		}
		if err != nil {
			return nil, errors.New("cannot persist new SDK registry")
		}
		r.info, err = root.Lstat(registryFile)
		r.state = expected
	} else if err == nil {
		body, readErr := readPrivate(root, registryFile, 8<<20)
		if readErr != nil || strictJSON(body, &r.state, true) != nil {
			return nil, errors.New("invalid existing SDK registry")
		}
		if r.state.SchemaVersion != expected.SchemaVersion || r.state.Kind != expected.Kind || r.state.InstanceID != expected.InstanceID || r.state.PackageName != expected.PackageName || !validClientFingerprint(r.state.Fingerprint) || r.state.ConsumerKey != expected.ConsumerKey || r.state.SecretSHA256 != expected.SecretSHA256 {
			return nil, errors.New("SDK registry belongs to another instance, client or signer key")
		}
		migrateFingerprint = r.state.Fingerprint != expected.Fingerprint
	} else {
		return nil, errors.New("cannot inspect SDK registry")
	}
	if err != nil || validateRegistry(r.state) != nil {
		return nil, errors.New("invalid SDK registry records")
	}
	if migrateFingerprint {
		// Preserve device keys, account aliases, replay state and signer scope.
		// The ordinary locked/fsync/rename transaction changes only the ABI.
		next := r.state
		next.Fingerprint = expected.Fingerprint
		if err = r.commit(next); err != nil {
			return nil, err
		}
	}
	return r, nil
}

func validateRegistry(state registryState) error {
	if state.LastRealUnix < 0 || state.Devices == nil || state.Nonces == nil || len(state.Devices) > maxDevices || len(state.Nonces) > maxNonces || len(state.ConsumerMigrations) > maxConsumerMigrations {
		return errors.New("invalid registry record count")
	}
	identities, devices := map[string]bool{}, map[string]bool{}
	owners := map[string]string{}
	for _, device := range state.Devices {
		if !deviceUUID(device.UUID) || !printableASCII(device.DeviceID, 1, 128) || devices[device.DeviceID] || identities[device.UUID] || device.CreatedAt <= 0 || len(device.Aliases) > 8 {
			return errors.New("invalid or duplicate SDK device")
		}
		if _, err := parseDER(device.PublicKeyDER); err != nil {
			return err
		}
		devices[device.DeviceID], identities[device.UUID] = true, true
		owners[device.UUID] = device.UUID
		for _, alias := range device.Aliases {
			if !migrationAlias(alias) || identities[alias] {
				return errors.New("invalid or duplicate SDK migration alias")
			}
			identities[alias] = true
			owners[alias] = device.UUID
		}
		if device.Pending != nil && (!migrationAlias(device.Pending.Alias) || !lowerHex(device.Pending.TokenSHA256, 64) || device.Pending.Expires < 0 || device.Pending.SourceOwnerUUID != "" && !deviceUUID(device.Pending.SourceOwnerUUID)) {
			return errors.New("invalid pending SDK migration")
		}
	}
	pendingOwners := map[string]string{}
	for _, device := range state.Devices {
		if device.Pending != nil {
			alias := device.Pending.Alias
			owner := owners[alias]
			// Cross-owner reservations require the immutable owner recorded by
			// successful credential verification. Legacy records stay readable
			// but require a new expiring proof before completion.
			legacySameOwner := device.Pending.Expires == 0 && device.Pending.SourceOwnerUUID == "" && owner == device.UUID
			if owner != device.Pending.SourceOwnerUUID && !legacySameOwner {
				return errors.New("pending SDK migration source owner changed")
			}
			if owner := pendingOwners[alias]; owner != "" && owner != device.UUID {
				return errors.New("pending SDK migration alias is reserved by another device")
			}
			pendingOwners[alias] = device.UUID
		}
	}
	consumerAliases, consumerTokens := map[string]bool{}, map[string]bool{}
	for _, pending := range state.ConsumerMigrations {
		if !migrationAlias(pending.Alias) || !lowerHex(pending.TokenSHA256, 64) || pending.Expires <= 0 || pending.SourceOwnerUUID != "" && !deviceUUID(pending.SourceOwnerUUID) || consumerAliases[pending.Alias] || consumerTokens[pending.TokenSHA256] || owners[pending.Alias] != pending.SourceOwnerUUID || pendingOwners[pending.Alias] != "" {
			return errors.New("invalid or conflicting consumer migration")
		}
		consumerAliases[pending.Alias], consumerTokens[pending.TokenSHA256] = true, true
	}
	nonces := map[string]bool{}
	for _, nonce := range state.Nonces {
		if !lowerHex(nonce.SHA256, 64) || nonce.Expires <= 0 || nonces[nonce.SHA256] {
			return errors.New("invalid or duplicate SDK nonce")
		}
		nonces[nonce.SHA256] = true
	}
	return nil
}

func (r *registry) snapshot() registryState {
	next := r.state
	next.Nonces = append([]nonceRecord{}, r.state.Nonces...)
	next.ConsumerMigrations = append([]consumerMigration(nil), r.state.ConsumerMigrations...)
	next.Devices = append([]deviceRecord{}, r.state.Devices...)
	for i := range next.Devices {
		next.Devices[i].Aliases = append([]string{}, next.Devices[i].Aliases...)
		if next.Devices[i].Pending != nil {
			pending := *next.Devices[i].Pending
			next.Devices[i].Pending = &pending
		}
	}
	return next
}

// commit replaces only the registry inode this process previously verified.
// Write/flush/rename failures poison this handle, so no later request can obtain
// success from uncertain in-memory state. Unknown files are never removed.
func (r *registry) commit(next registryState) error {
	if r.poisoned || validateRegistry(next) != nil {
		return errors.New("SDK registry unavailable")
	}
	before, err := r.root.Lstat(registryFile)
	if err != nil || !before.Mode().IsRegular() || before.Mode()&os.ModeSymlink != 0 || !os.SameFile(before, r.info) || validatePrivateMode(before) != nil {
		r.poisoned = true
		return errors.New("SDK registry inode changed")
	}
	var random [16]byte
	if _, err = rand.Read(random[:]); err != nil {
		return errors.New("cannot generate registry transaction name")
	}
	temporary := filepath.ToSlash(filepath.Join(registryDirectory, ".registry-"+hex.EncodeToString(random[:])+".tmp"))
	file, err := r.root.OpenFile(temporary, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollowFlag, 0600)
	if err != nil {
		return errors.New("cannot create SDK registry transaction")
	}
	body, err := json.MarshalIndent(next, "", "  ")
	if err == nil {
		_, err = file.Write(append(body, '\n'))
	}
	if err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err == nil {
		err = closeErr
	}
	// Keep a failed transaction file for explicit recovery, never silently delete.
	if err != nil {
		r.poisoned = true
		return errors.New("cannot flush SDK registry transaction")
	}
	current, err := r.root.Lstat(registryFile)
	if err != nil || !os.SameFile(before, current) {
		r.poisoned = true
		return errors.New("SDK registry changed during transaction")
	}
	if err = r.root.Rename(temporary, registryFile); err == nil {
		err = syncRegistryDirectory(r.root, registryDirectory)
	}
	if err != nil {
		r.poisoned = true
		return errors.New("cannot commit SDK registry transaction")
	}
	r.info, err = r.root.Lstat(registryFile)
	if err != nil {
		r.poisoned = true
		return errors.New("cannot verify committed SDK registry")
	}
	r.state = next
	return nil
}

func (r *registry) close() error {
	var err error
	if r.lock != nil {
		_ = unlockFile(r.lock)
		err = r.lock.Close()
		r.lock = nil
	}
	if r.root != nil {
		rootErr := r.root.Close()
		r.root = nil
		if err == nil {
			err = rootErr
		}
	}
	return err
}

func parsePublicToken(token string) (string, error) {
	const begin = "-----BEGIN PUBLIC KEY-----\n"
	const end = "\n-----END PUBLIC KEY-----\n"
	if len(token) > 8192 || !strings.HasPrefix(token, begin) || !strings.HasSuffix(token, end) {
		return "", errors.New("SDK token must contain one public-key PEM block")
	}
	encoded := token[len(begin) : len(token)-len(end)]
	for _, line := range strings.Split(encoded, "\n") {
		if len(line) == 0 || len(line) > 76 {
			return "", errors.New("invalid SDK public-key line wrapping")
		}
	}
	encoded = strings.ReplaceAll(encoded, "\n", "")
	if _, err := parseDER(encoded); err != nil {
		return "", err
	}
	return encoded, nil
}

func parseDER(encoded string) (*rsa.PublicKey, error) {
	der, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(der) > 2048 || base64.StdEncoding.EncodeToString(der) != encoded {
		return nil, errors.New("invalid SDK public-key base64")
	}
	key, err := x509.ParsePKIXPublicKey(der)
	public, ok := key.(*rsa.PublicKey)
	if err != nil || !ok || public.N.BitLen() < 1024 || public.N.BitLen() > 4096 || public.E != 65537 {
		return nil, errors.New("SDK public key is outside the isolated RSA profile")
	}
	return public, nil
}

func newDeviceUUID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", errors.New("cannot generate SDK device UUID")
	}
	bytes[6], bytes[8] = bytes[6]&15|64, bytes[8]&63|128
	return fmt.Sprintf("%x-%x-%x-%x-%x", bytes[:4], bytes[4:6], bytes[6:8], bytes[8:10], bytes[10:]), nil
}

func deviceUUID(value string) bool {
	return len(value) == 36 && value[8] == '-' && value[13] == '-' && value[18] == '-' && value[23] == '-' && lowerHex(strings.ReplaceAll(value, "-", ""), 32)
}

func migrationAlias(value string) bool {
	suffix, ok := strings.CutPrefix(value, "lilypad-")
	return ok && lowerHex(suffix, 32)
}

func recordForRequestor(state registryState, requestor string) int {
	for i, device := range state.Devices {
		if device.UUID == requestor {
			return i
		}
		for _, alias := range device.Aliases {
			if alias == requestor {
				return i
			}
		}
	}
	return -1
}
