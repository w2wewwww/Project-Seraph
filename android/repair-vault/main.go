package main

import (
	"archive/tar"
	"compress/gzip"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const kit = "2026.12.30-r1"
const vaultPath = "/data/adb/seraph/repair-vault/r1"
const serverPath = "/data/user/0/org.seraph.manager/files/seraph-server"
const keyFingerprint = "ebce22e6867c560884ac506170174c6b7dc1bab483224ccb0fc33b12f07339cd"
const resourceVersion = "6.14.0"
const catalogHash = "2bff7498f7ca69545bcf8af2f86a16fb86d34615"
const maxArchive = 512 << 20
const maxExpanded = 2 << 30

var parts = []string{"instance/instance.json", "instance/private", "instance/state", "instance/lilypad", "instance/master", "instance/backups", "pg/data"}

type Meta struct {
	Schema     int    `json:"schemaVersion"`
	Kit        string `json:"kitVersion"`
	Archive    string `json:"archive"`
	SHA256     string `json:"sha256"`
	KeySHA256  string `json:"publicKeySha256"`
	Created    int64  `json:"createdUnix"`
	PostgreSQL string `json:"postgresqlMajor"`
	FileCount  int    `json:"fileCount"`
	Expanded   int64  `json:"expandedBytes"`
}

func fail(s string) error { return errors.New(s) }
func regular(p string, owner int, limit int64) (os.FileInfo, error) {
	i, e := os.Lstat(p)
	if e != nil || !i.Mode().IsRegular() || i.Size() < 0 || i.Size() > limit {
		return nil, fail("unsafe regular file")
	}
	st, ok := i.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != owner || st.Nlink != 1 || i.Mode().Perm()&0077 != 0 {
		return nil, fail("unsafe private file metadata")
	}
	return i, nil
}
func privateDir(p string, owner int) error {
	i, e := os.Lstat(p)
	if e != nil || !i.IsDir() || i.Mode()&os.ModeSymlink != 0 {
		return fail("unsafe private directory")
	}
	st, ok := i.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != owner || i.Mode().Perm()&0077 != 0 {
		return fail("unsafe directory metadata")
	}
	return nil
}
func rid() string {
	var b [16]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic("random source unavailable")
	}
	return hex.EncodeToString(b[:])
}
func sum(p string) (string, error) {
	f, e := os.Open(p)
	if e != nil {
		return "", e
	}
	defer f.Close()
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func syncDir(p string) error {
	f, e := os.Open(p)
	if e != nil {
		return e
	}
	defer f.Close()
	return f.Sync()
}
func atomicFile(p string, b []byte, uid int) error {
	if i, e := os.Lstat(p); e == nil {
		if !i.Mode().IsRegular() || i.Mode()&os.ModeSymlink != 0 {
			return fail("unsafe replacement target")
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	tmp := p + ".repair-" + rid()
	f, e := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	ok := false
	defer func() {
		f.Close()
		if !ok {
			os.Remove(tmp)
		}
	}()
	if _, e = f.Write(b); e != nil {
		return e
	}
	if e = f.Chown(uid, uid); e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(tmp, p); e != nil {
		return e
	}
	if e = syncDir(filepath.Dir(p)); e != nil {
		return e
	}
	ok = true
	return nil
}
func keyDigest(b []byte) (string, error) {
	p, rest := pem.Decode(b)
	if p == nil || len(strings.TrimSpace(string(rest))) != 0 {
		return "", fail("invalid signing PEM")
	}
	var k *rsa.PrivateKey
	if x, e := x509.ParsePKCS1PrivateKey(p.Bytes); e == nil {
		k = x
	} else {
		v, e := x509.ParsePKCS8PrivateKey(p.Bytes)
		if e != nil {
			return "", fail("invalid signing key")
		}
		var ok bool
		k, ok = v.(*rsa.PrivateKey)
		if !ok {
			return "", fail("non-RSA signing key")
		}
	}
	if k.N.BitLen() != 2048 || k.E != 65537 || k.Validate() != nil {
		return "", fail("unexpected RSA profile")
	}
	h := sha256.Sum256(x509.MarshalPKCS1PublicKey(&k.PublicKey))
	return hex.EncodeToString(h[:]), nil
}
func loadMeta(v, expected string) (Meta, error) {
	var m Meta
	if e := privateDir(v, 0); e != nil {
		return m, e
	}
	if _, e := regular(filepath.Join(v, "vault.json"), 0, 65536); e != nil {
		return m, e
	}
	b, e := os.ReadFile(filepath.Join(v, "vault.json"))
	if e != nil {
		return m, e
	}
	if json.Unmarshal(b, &m) != nil {
		return m, fail("invalid vault metadata")
	}
	if m.Schema != 1 || m.Kit != kit || m.KeySHA256 != expected || m.Created <= 0 || m.FileCount < 1 || m.Expanded < 1 || m.Expanded > maxExpanded || !strings.HasPrefix(m.Archive, "snapshot-") || !strings.HasSuffix(m.Archive, ".tar.gz") || filepath.Base(m.Archive) != m.Archive || len(m.SHA256) != 64 {
		return m, fail("vault identity mismatch")
	}
	p := filepath.Join(v, m.Archive)
	if _, e = regular(p, 0, maxArchive); e != nil {
		return m, e
	}
	h, e := sum(p)
	if e != nil || h != m.SHA256 {
		return m, fail("checkpoint digest mismatch")
	}
	p = filepath.Join(v, "signer.pem")
	if _, e = regular(p, 0, 8192); e != nil {
		return m, e
	}
	b, e = os.ReadFile(p)
	if e != nil {
		return m, e
	}
	h, e = keyDigest(b)
	if e != nil || h != expected {
		return m, fail("signing pair mismatch")
	}
	return m, nil
}
func allowed(rel string) bool {
	if rel == "." {
		return true
	}
	for _, p := range parts {
		if rel == p || strings.HasPrefix(rel, p+"/") || strings.HasPrefix(p, rel+"/") {
			return true
		}
	}
	return false
}
func checkpoint(server, v string, uid int, expected string) (Meta, error) {
	var m Meta
	if _, e := os.Stat(filepath.Join(server, "pg/data/postmaster.pid")); !errors.Is(e, os.ErrNotExist) {
		return m, fail("checkpoint requires verified stopped PostgreSQL")
	}
	if e := os.MkdirAll(v, 0700); e != nil {
		return m, e
	}
	if e := privateDir(v, 0); e != nil {
		return m, e
	}
	kp := filepath.Join(server, "instance/private/game-response-rsa.pem")
	if _, e := regular(kp, uid, 8192); e != nil {
		return m, e
	}
	kb, e := os.ReadFile(kp)
	if e != nil {
		return m, e
	}
	kh, e := keyDigest(kb)
	if e != nil || kh != expected {
		return m, fail("checkpoint signing identity mismatch")
	}
	pg, e := os.ReadFile(filepath.Join(server, "pg/data/PG_VERSION"))
	if e != nil {
		return m, fail("PostgreSQL marker unavailable")
	}
	major := strings.TrimSpace(string(pg))
	if _, e = strconv.Atoi(major); e != nil {
		return m, fail("invalid PostgreSQL marker")
	}
	name := "snapshot-" + rid() + ".tar.gz"
	out := filepath.Join(v, name)
	f, e := os.OpenFile(out, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return m, e
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	ok := false
	defer func() {
		tw.Close()
		gz.Close()
		f.Close()
		if !ok {
			os.Remove(out)
		}
	}()
	seen := map[string]bool{}
	count := 0
	var expanded int64
	for _, part := range parts {
		base := filepath.Join(server, filepath.FromSlash(part))
		if _, e = os.Lstat(base); errors.Is(e, os.ErrNotExist) {
			if part == "instance/backups" {
				continue
			}
			return m, fail("required checkpoint part absent")
		}
		e = filepath.WalkDir(base, func(p string, d fs.DirEntry, we error) error {
			if we != nil {
				return we
			}
			rel, e := filepath.Rel(server, p)
			if e != nil {
				return e
			}
			rel = filepath.ToSlash(rel)
			if seen[rel] {
				return nil
			}
			seen[rel] = true
			i, e := os.Lstat(p)
			if e != nil {
				return e
			}
			if i.Mode()&os.ModeSymlink != 0 || !i.IsDir() && !i.Mode().IsRegular() {
				return fail("checkpoint special file refused")
			}
			st, valid := i.Sys().(*syscall.Stat_t)
			if !valid || int(st.Uid) != uid && int(st.Uid) != 0 || i.Mode().IsRegular() && st.Nlink != 1 {
				return fail("checkpoint ownership boundary")
			}
			if !allowed(rel) {
				return fail("checkpoint path not allowlisted")
			}
			h, e := tar.FileInfoHeader(i, "")
			if e != nil {
				return e
			}
			h.Name = "payload/" + rel
			h.Uid = uid
			h.Gid = uid
			h.Uname = ""
			h.Gname = ""
			if i.IsDir() {
				h.Mode = 0700
			} else {
				h.Mode = 0600
				count++
				expanded += i.Size()
				if count > 20000 || expanded > maxExpanded {
					return fail("checkpoint size boundary")
				}
			}
			if e = tw.WriteHeader(h); e != nil {
				return e
			}
			if i.IsDir() {
				return nil
			}
			r, e := os.Open(p)
			if e != nil {
				return e
			}
			n, e := io.Copy(tw, r)
			r.Close()
			if e != nil || n != i.Size() {
				return fail("checkpoint read incomplete")
			}
			a, e := os.Stat(p)
			if e != nil || a.Size() != i.Size() || !a.ModTime().Equal(i.ModTime()) {
				return fail("checkpoint source changed")
			}
			return nil
		})
		if e != nil {
			return m, e
		}
	}
	if e = tw.Close(); e != nil {
		return m, e
	}
	if e = gz.Close(); e != nil {
		return m, e
	}
	if e = f.Sync(); e != nil {
		return m, e
	}
	if e = f.Close(); e != nil {
		return m, e
	}
	h, e := sum(out)
	if e != nil {
		return m, e
	}
	if _, e = regular(out, 0, maxArchive); e != nil {
		return m, e
	}
	if e = atomicFile(filepath.Join(v, "signer.pem"), kb, 0); e != nil {
		return m, e
	}
	m = Meta{1, kit, name, h, expected, time.Now().Unix(), major, count, expanded}
	b, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return m, e
	}
	if e = atomicFile(filepath.Join(v, "vault.json"), append(b, '\n'), 0); e != nil {
		return m, e
	}
	ok = true
	return m, nil
}
func restore(server, v string, uid int, expected string) (bool, error) {
	if _, e := os.Stat(filepath.Join(server, "pg/data/PG_VERSION")); e == nil {
		if _, e = os.Stat(filepath.Join(server, "instance/instance.json")); e != nil {
			return false, fail("existing database lacks instance identity")
		}
		return false, nil
	}
	if es, e := os.ReadDir(server); e == nil && len(es) != 0 {
		return false, fail("nonempty incomplete server state not overwritten")
	}
	m, e := loadMeta(v, expected)
	if e != nil {
		return false, e
	}
	parent := filepath.Dir(server)
	if e = os.MkdirAll(parent, 0700); e != nil {
		return false, e
	}
	stage := filepath.Join(parent, ".seraph-restore-"+rid())
	if e = os.Mkdir(stage, 0700); e != nil {
		return false, e
	}
	defer os.RemoveAll(stage)
	in, e := os.Open(filepath.Join(v, m.Archive))
	if e != nil {
		return false, e
	}
	defer in.Close()
	gz, e := gzip.NewReader(in)
	if e != nil {
		return false, e
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	count := 0
	var size int64
	for {
		h, e := tr.Next()
		if e == io.EOF {
			break
		}
		if e != nil {
			return false, e
		}
		name := filepath.ToSlash(filepath.Clean(h.Name))
		if !strings.HasPrefix(name, "payload/") || strings.Contains(h.Name, "\\") || strings.HasPrefix(h.Name, "/") {
			return false, fail("unsafe checkpoint entry")
		}
		rel := strings.TrimPrefix(name, "payload/")
		if !allowed(rel) || strings.Contains(rel, "../") || seen[name] {
			return false, fail("invalid checkpoint path")
		}
		seen[name] = true
		p := filepath.Join(stage, filepath.FromSlash(name))
		if !strings.HasPrefix(p, stage+string(os.PathSeparator)) {
			return false, fail("checkpoint escapes staging")
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if e = os.MkdirAll(p, 0700); e != nil {
				return false, e
			}
			if e = os.Chown(p, uid, uid); e != nil {
				return false, e
			}
		case tar.TypeReg, tar.TypeRegA:
			count++
			size += h.Size
			if h.Size < 0 || count > 20000 || size > maxExpanded {
				return false, fail("checkpoint expansion limit")
			}
			if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
				return false, e
			}
			f, e := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if e != nil {
				return false, e
			}
			n, e := io.CopyN(f, tr, h.Size)
			if e == nil {
				e = f.Chown(uid, uid)
			}
			ce := f.Close()
			if e != nil || ce != nil || n != h.Size {
				return false, fail("checkpoint extraction incomplete")
			}
		default:
			return false, fail("checkpoint links refused")
		}
	}
	if count != m.FileCount || size != m.Expanded {
		return false, fail("checkpoint accounting mismatch")
	}
	payload := filepath.Join(stage, "payload")
	for _, p := range []string{"pg/data/PG_VERSION", "pg/data/global/pg_control", "instance/instance.json", "instance/private/sdk-gateway.json", "instance/private/sdk-client.json", "instance/private/game-response-rsa.pem", "instance/lilypad/config.android-test.yaml", "instance/state/sdk-gateway/registry.json"} {
		if _, e = os.Stat(filepath.Join(payload, p)); e != nil {
			return false, fail("checkpoint lacks required identity")
		}
	}
	pg, e := os.ReadFile(filepath.Join(payload, "pg/data/PG_VERSION"))
	if e != nil || strings.TrimSpace(string(pg)) != m.PostgreSQL {
		return false, fail("checkpoint PostgreSQL mismatch")
	}
	kb, e := os.ReadFile(filepath.Join(payload, "instance/private/game-response-rsa.pem"))
	if e != nil {
		return false, e
	}
	h, e := keyDigest(kb)
	if e != nil || h != expected {
		return false, fail("checkpoint signing pair mismatch")
	}
	if e = filepath.WalkDir(payload, func(p string, d fs.DirEntry, x error) error {
		if x != nil {
			return x
		}
		if e = os.Chown(p, uid, uid); e != nil {
			return e
		}
		if d.IsDir() {
			return os.Chmod(p, 0700)
		}
		return os.Chmod(p, 0600)
	}); e != nil {
		return false, e
	}
	if es, e := os.ReadDir(server); e == nil {
		if len(es) != 0 {
			return false, fail("server state appeared during restore")
		}
		if e = os.Remove(server); e != nil {
			return false, e
		}
	}
	if e = publishNewDirectory(payload, server); e != nil {
		return false, e
	}
	if e = syncDir(parent); e != nil {
		return false, e
	}
	return true, nil
}
func signedConfig(raw []byte, server, version, catalog string) ([]byte, error) {
	s := string(raw)
	n := strings.Count(s, "\nsigning:\n")
	if strings.HasPrefix(s, "signing:\n") {
		n++
	}
	if len(raw) > 65536 || n != 1 {
		return nil, fail("ambiguous signing config")
	}
	l := strings.Split(s, "\n")
	section := ""
	mode, key, ver, hash := 0, 0, 0, 0
	for i, s := range l {
		if s != "" && s[0] != ' ' && s[0] != '\t' && !strings.HasPrefix(s, "#") {
			section = strings.TrimSuffix(s, ":")
		}
		t := strings.TrimSpace(s)
		if section == "signing" {
			if strings.HasPrefix(t, "mode:") {
				l[i] = "  mode: \"rsa\""
				mode++
			}
			if strings.HasPrefix(t, "private_key_pem:") {
				l[i] = "  private_key_pem: \"" + server + "/instance/private/game-response-rsa.pem\""
				key++
			}
		}
		if section == "asset" {
			if strings.HasPrefix(t, "version:") {
				l[i] = "  version: \"" + version + "\""
				ver++
			}
			if strings.HasPrefix(t, "hash:") {
				l[i] = "  hash: \"" + catalog + "\""
				hash++
			}
		}
	}
	if mode != 1 || key != 1 || ver != 1 || hash != 1 {
		return nil, fail("incomplete signing/resource config")
	}
	return []byte(strings.Join(l, "\n")), nil
}
func apply(server, v string, uid, clone int, expected string) error {
	if _, e := loadMeta(v, expected); e != nil {
		return e
	}
	key, e := os.ReadFile(filepath.Join(v, "signer.pem"))
	if e != nil {
		return e
	}
	p := filepath.Join(server, "instance/private/game-response-rsa.pem")
	if _, e = os.Lstat(p); e == nil {
		if _, e = regular(p, uid, 8192); e != nil {
			return e
		}
		b, e := os.ReadFile(p)
		if e != nil {
			return e
		}
		h, e := keyDigest(b)
		if e != nil || h != expected {
			return fail("existing signer differs; replacement refused")
		}
	} else if errors.Is(e, os.ErrNotExist) {
		if e = os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			return e
		}
		if e = os.Chown(filepath.Dir(p), uid, uid); e != nil {
			return e
		}
		if e = atomicFile(p, key, uid); e != nil {
			return e
		}
	} else {
		return e
	}
	c := filepath.Join(server, "instance/lilypad/config.android-test.yaml")
	if _, e = regular(c, uid, 65536); e != nil {
		return e
	}
	raw, e := os.ReadFile(c)
	if e != nil {
		return e
	}
	b, e := signedConfig(raw, server, resourceVersion, catalogHash)
	if e != nil {
		return e
	}
	if string(b) != string(raw) {
		if e = atomicFile(c, b, uid); e != nil {
			return e
		}
	}
	if clone >= 10000 {
		src := filepath.Join(server, "instance/private/sdk-client.json")
		if _, e = regular(src, uid, 65536); e != nil {
			return e
		}
		b, e := os.ReadFile(src)
		if e != nil {
			return e
		}
		var x map[string]any
		if json.Unmarshal(b, &x) != nil || x["packageName"] != "com.heavenburnsred.seraph" || x["kind"] != "seraph-android-sdk-client" || x["enabled"] != true {
			return fail("invalid SDK deployment config")
		}
		app := "/data/user/0/com.heavenburnsred.seraph"
		i, e := os.Lstat(app)
		if e != nil || !i.IsDir() || i.Mode()&os.ModeSymlink != 0 {
			return fail("clone data boundary")
		}
		if int(i.Sys().(*syscall.Stat_t).Uid) != clone {
			return fail("clone UID mismatch")
		}
		files := filepath.Join(app, "files")
		if e = safeParents(app, files, clone); e != nil {
			return e
		}
		if e = os.MkdirAll(files, 0700); e != nil {
			return e
		}
		if e = os.Chown(files, clone, clone); e != nil {
			return e
		}
		target := filepath.Join(files, "seraph-sdk-client.json")
		if old, e := os.ReadFile(target); e != nil || string(old) != string(b) {
			if e = atomicFile(target, b, clone); e != nil {
				return e
			}
		}
	}
	return nil
}
func main() {
	mode := flag.String("mode", "verify", "verify|restore|apply|checkpoint|selftest")
	owner := flag.Int("owner", -1, "manager UID")
	clone := flag.Int("client-owner", -1, "clone UID")
	flag.Parse()
	if os.Geteuid() != 0 || *owner < 10000 || *owner >= 100000 {
		fmt.Fprintln(os.Stderr, "repair_root_or_user_scope_required")
		os.Exit(1)
	}
	if e := privateDir("/data/user/0/org.seraph.manager", *owner); e != nil {
		fmt.Fprintln(os.Stderr, "repair_app_boundary_failed")
		os.Exit(1)
	}
	if e := safeParents("/data/user/0/org.seraph.manager", serverPath, *owner); e != nil {
		fmt.Fprintln(os.Stderr, "repair_app_path_boundary_failed")
		os.Exit(1)
	}
	if e := os.MkdirAll(vaultPath, 0700); e != nil {
		fmt.Fprintln(os.Stderr, "repair_vault_unavailable")
		os.Exit(1)
	}
	if e := privateDir(vaultPath, 0); e != nil {
		fmt.Fprintln(os.Stderr, "repair_vault_boundary_failed")
		os.Exit(1)
	}
	p := filepath.Join(vaultPath, "control.lock")
	if i, e := os.Lstat(p); e == nil && !i.Mode().IsRegular() {
		fmt.Fprintln(os.Stderr, "repair_lock_boundary_failed")
		os.Exit(1)
	}
	lock, e := os.OpenFile(p, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		fmt.Fprintln(os.Stderr, "repair_lock_unavailable")
		os.Exit(1)
	}
	defer lock.Close()
	if e = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		fmt.Fprintln(os.Stderr, "repair_vault_busy")
		os.Exit(1)
	}
	var result string
	var er error
	switch *mode {
	case "selftest":
		// Exercise this device's actual checkpoint in a private sandbox.
		// No real application path is removed or replaced, and no DB is started.
		testdir := filepath.Join(vaultPath, "selftest-"+rid())
		if e := os.Mkdir(testdir, 0700); e != nil {
			er = e
			break
		}
		defer os.RemoveAll(testdir)
		target := filepath.Join(testdir, "server")
		changed, e := restore(target, vaultPath, *owner, keyFingerprint)
		if e != nil || !changed {
			er = fail("isolated checkpoint restoration failed")
			break
		}
		if e = apply(target, vaultPath, *owner, -1, keyFingerprint); e != nil {
			er = e
			break
		}
		marker := filepath.Join(target, "pg/data/repair-preserve-probe")
		if e = os.WriteFile(marker, []byte("keep-newer-state"), 0600); e != nil {
			er = e
			break
		}
		changed, e = restore(target, vaultPath, *owner, keyFingerprint)
		if e != nil || changed {
			er = fail("existing checkpoint database was overwritten")
			break
		}
		b, e := os.ReadFile(marker)
		if e != nil || string(b) != "keep-newer-state" {
			er = fail("newer isolated state reverted")
			break
		}
		result = "repair_selftest_ready real_app_data_untouched=true restored_signed_pair=true existing_database_preserved=true"
	case "verify":
		m, e := loadMeta(vaultPath, keyFingerprint)
		er = e
		if e == nil {
			result = fmt.Sprintf("repair_checkpoint_verified kit=%s created=%d files=%d pg=%s", kit, m.Created, m.FileCount, m.PostgreSQL)
		}
	case "restore":
		changed, e := restore(serverPath, vaultPath, *owner, keyFingerprint)
		er = e
		if e == nil {
			result = fmt.Sprintf("repair_restore_ready restored=%t", changed)
		}
	case "apply":
		er = apply(serverPath, vaultPath, *owner, *clone, keyFingerprint)
		result = "repair_signed_runtime_ready"
	case "checkpoint":
		m, e := checkpoint(serverPath, vaultPath, *owner, keyFingerprint)
		er = e
		if e == nil {
			result = fmt.Sprintf("repair_checkpoint_saved created=%d files=%d", m.Created, m.FileCount)
		}
	default:
		er = fail("unsupported repair action")
	}
	if er != nil {
		fmt.Fprintln(os.Stderr, "repair_failed: "+er.Error())
		os.Exit(1)
	}
	fmt.Println(result)
}

// Never follow app-writable directory links when executing as Root.
func safeParents(base, path string, owner int) error {
	if path != base && !strings.HasPrefix(path, base+string(os.PathSeparator)) {
		return fail("path outside trusted app")
	}
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return err
	}
	names := []string{base}
	cur := base
	if rel != "." {
		for _, part := range strings.Split(rel, string(os.PathSeparator)) {
			cur = filepath.Join(cur, part)
			names = append(names, cur)
		}
	}
	for _, name := range names {
		i, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil || !i.IsDir() || i.Mode()&os.ModeSymlink != 0 {
			return fail("app directory link refused")
		}
		st, ok := i.Sys().(*syscall.Stat_t)
		if !ok || int(st.Uid) != owner {
			return fail("app directory owner mismatch")
		}
	}
	return nil
}
func publishNewDirectory(src, dst string) error {
	a, err := syscall.BytePtrFromString(src)
	if err != nil {
		return err
	}
	b, err := syscall.BytePtrFromString(dst)
	if err != nil {
		return err
	}
	_, _, e := syscall.Syscall6(syscall.SYS_RENAMEAT2, ^uintptr(99), uintptr(unsafe.Pointer(a)), ^uintptr(99), uintptr(unsafe.Pointer(b)), 1, 0)
	runtime.KeepAlive(a)
	runtime.KeepAlive(b)
	if e != 0 {
		return e
	}
	return nil
}
