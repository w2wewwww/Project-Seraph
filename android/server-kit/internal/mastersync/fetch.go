package mastersync

import (
	"archive/zip"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type APKInput struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}
type CatalogInput struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	HashPath string `json:"hashPath"`
}
type Request struct {
	SchemaVersion    int            `json:"schemaVersion"`
	OperationID      string         `json:"operationId"`
	APKs             []APKInput     `json:"apks"`
	Catalogs         []CatalogInput `json:"catalogs"`
	BuiltinVersion   string         `json:"builtinVersion"`
	BuiltinCatalogID string         `json:"builtinCatalogId"`
	IL2CPPSHA256     string         `json:"il2cppSha256"`
	MetadataSHA256   string         `json:"metadataSha256"`
	Output           string         `json:"output"`
	Cache            string         `json:"cache"`
	Progress         string         `json:"progress"`
	DNSServers       []string       `json:"dnsServers,omitempty"`
}
type CatalogRevision struct {
	ID          string `json:"id"`
	Version     string `json:"version"`
	MD5         string `json:"md5"`
	SHA256      string `json:"sha256"`
	PublishedAt int64  `json:"publishedAt"`
	URL         string `json:"url"`
}
type MasterFile struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
	Rows   int    `json:"rows"`
	Format string `json:"format"`
}
type Result struct {
	SchemaVersion        int             `json:"schemaVersion"`
	Kind                 string          `json:"kind"`
	OperationID          string          `json:"operationId"`
	Complete             bool            `json:"complete"`
	Catalog              CatalogRevision `json:"catalog"`
	IL2CPPSHA256         string          `json:"il2cppSha256"`
	MetadataSHA256       string          `json:"metadataSha256"`
	TableCount           int             `json:"tableCount"`
	JSONTableCount       int             `json:"jsonTableCount"`
	TotalRows            int             `json:"totalRows"`
	LegacyRetainedTables []string        `json:"legacyRetainedTables"`
	Files                []MasterFile    `json:"files"`
	MasterSHA256         string          `json:"masterSha256"`
	FileListSHA256       string          `json:"fileListSha256"`
	MasterTypesJSON      string          `json:"masterTypesJson,omitempty"`
	MasterTypesSHA256    string          `json:"masterTypesSha256,omitempty"`
	CheckedAt            int64           `json:"checkedAt"`
}

func SHA(b []byte) string    { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
func md5hex(b []byte) string { s := md5.Sum(b); return hex.EncodeToString(s[:]) }
func requestFile(path string) (*Request, error) {
	b, err := plainFile(path, 65536)
	if err != nil {
		return nil, err
	}
	var r Request
	decoder := json.NewDecoder(strings.NewReader(string(b)))
	decoder.DisallowUnknownFields()
	if err = decoder.Decode(&r); err != nil {
		return nil, err
	}
	if r.SchemaVersion != 1 || !regexpOperation(r.OperationID) || len(r.APKs) < 1 || len(r.APKs) > 64 || len(r.Catalogs) > 16 || !labelPattern.MatchString(r.BuiltinVersion) || strings.Contains(r.BuiltinVersion, "..") || !hex40.MatchString(r.BuiltinCatalogID) || !hex64.MatchString(r.IL2CPPSHA256) || !hex64.MatchString(r.MetadataSHA256) {
		return nil, fmt.Errorf("master-request-identity")
	}
	for _, p := range []string{r.Output, r.Cache, r.Progress} {
		if !filepath.IsAbs(p) {
			return nil, fmt.Errorf("master-request-path")
		}
	}
	if r.Output == r.Cache || filepath.Dir(r.Progress) == r.Output {
		return nil, fmt.Errorf("master-request-output-isolation")
	}
	if len(r.DNSServers) > 8 {
		return nil, fmt.Errorf("master-request-dns-count")
	}
	for _, server := range r.DNSServers {
		if !validDNSServer(server) {
			return nil, fmt.Errorf("master-request-dns-address")
		}
	}
	for _, p := range []string{r.Output, r.Cache, filepath.Dir(r.Progress)} {
		if err = privateDirectory(p); err != nil {
			return nil, err
		}
	}
	return &r, nil
}
func regexpOperation(id string) bool {
	if len(id) != 36 {
		return false
	}
	for _, c := range id {
		if c != '-' && (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
func privateDirectory(path string) error {
	clean := filepath.Clean(path)
	if clean != path {
		return fmt.Errorf("master-directory-not-canonical")
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	for p := path; p != filepath.Dir(p); p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("master-directory-link")
		}
	}
	return os.Chmod(path, 0700)
}

type programInput struct {
	apks   []*zip.ReadCloser
	schema *Schema
}

func (p *programInput) close() {
	for _, a := range p.apks {
		a.Close()
	}
}
func readProgram(r *Request) (*programInput, error) {
	p := &programInput{}
	var native, meta []byte
	counts := map[string]int{}
	seen := map[string]bool{}
	for _, entry := range r.APKs {
		if !filepath.IsAbs(entry.Path) || !hex64.MatchString(entry.SHA256) || seen[entry.Path] {
			p.close()
			return nil, fmt.Errorf("master-apk-input")
		}
		seen[entry.Path] = true
		info, err := os.Lstat(entry.Path)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<30 {
			p.close()
			return nil, fmt.Errorf("master-apk-boundary")
		}
		f, err := os.Open(entry.Path)
		if err != nil {
			p.close()
			return nil, err
		}
		h := sha256.New()
		_, err = io.Copy(h, f)
		after, statErr := f.Stat()
		f.Close()
		if err != nil || statErr != nil || !os.SameFile(info, after) || info.Size() != after.Size() || info.ModTime() != after.ModTime() || hex.EncodeToString(h.Sum(nil)) != entry.SHA256 {
			p.close()
			return nil, fmt.Errorf("master-apk-changed")
		}
		archive, err := zip.OpenReader(entry.Path)
		if err != nil {
			p.close()
			return nil, err
		}
		p.apks = append(p.apks, archive)
		for _, file := range archive.File {
			wanted := file.Name == "lib/arm64-v8a/libil2cpp.so" || file.Name == "assets/bin/Data/Managed/Metadata/global-metadata.dat"
			if !wanted {
				continue
			}
			counts[file.Name]++
			cap := int64(512 << 20)
			if strings.HasSuffix(file.Name, ".dat") {
				cap = 128 << 20
			}
			if file.UncompressedSize64 > uint64(cap) {
				p.close()
				return nil, fmt.Errorf("master-program-payload-size")
			}
			in, err := file.Open()
			if err != nil {
				p.close()
				return nil, err
			}
			b, err := limited(in, cap)
			in.Close()
			if err != nil {
				p.close()
				return nil, err
			}
			if strings.HasSuffix(file.Name, ".dat") {
				meta = b
			} else {
				native = b
			}
		}
	}
	if counts["lib/arm64-v8a/libil2cpp.so"] != 1 || counts["assets/bin/Data/Managed/Metadata/global-metadata.dat"] != 1 || SHA(native) != r.IL2CPPSHA256 || SHA(meta) != r.MetadataSHA256 {
		p.close()
		return nil, fmt.Errorf("master-program-fingerprint")
	}
	schema, err := SchemaFromProgram(native, meta)
	if err != nil {
		p.close()
		return nil, err
	}
	p.schema = schema
	return p, nil
}

type remoteClient struct{ client *http.Client }

var dnsZonePattern = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)

func validDNSServer(server string) bool {
	host := server
	if zoneAt := strings.LastIndexByte(host, '%'); zoneAt >= 0 {
		if zoneAt == 0 || !dnsZonePattern.MatchString(host[zoneAt+1:]) {
			return false
		}
		host = host[:zoneAt]
	}
	ip := net.ParseIP(host)
	return ip != nil && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast()
}

func newRemote(request ...*Request) *remoteClient {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	dialer := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = dialer.DialContext
	if len(request) > 0 && request[0] != nil && len(request[0].DNSServers) > 0 {
		servers := append([]string(nil), request[0].DNSServers...)
		resolver := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			var last error
			for _, server := range servers {
				conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(server, "53"))
				if err == nil {
					return conn, nil
				}
				last = err
			}
			if last == nil {
				last = fmt.Errorf("master-dns-unavailable")
			}
			return nil, last
		}}
		transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil || !cdnHost(host) {
				return dialer.DialContext(ctx, network, address)
			}
			ips, err := resolver.LookupIPAddr(ctx, host)
			if err != nil {
				return nil, err
			}
			var last error
			for _, ip := range ips {
				conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				last = dialErr
			}
			if last == nil {
				last = fmt.Errorf("master-cdn-address-unavailable:%s", host)
			}
			return nil, last
		}
	}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	transport.MaxConnsPerHost = 4
	return &remoteClient{&http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || !cdnURL(req.URL) || (len(via) > 0 && req.URL.Host != via[0].URL.Host) {
			return fmt.Errorf("master-cdn-redirect")
		}
		return nil
	}}}
}
func cdnHost(host string) bool {
	for _, root := range cdnRoots {
		parsed, err := url.Parse(root)
		if err == nil && strings.EqualFold(parsed.Hostname(), host) {
			return true
		}
	}
	return false
}
func cdnURL(u *url.URL) bool {
	if u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.RawPath != "" {
		return false
	}
	for _, root := range cdnRoots {
		p, _ := url.Parse(root)
		if u.Host == p.Host && strings.HasPrefix(u.Path, p.Path+"/") {
			parts := strings.Split(strings.TrimPrefix(u.Path, p.Path+"/"), "/")
			if len(parts) != 3 || !labelPattern.MatchString(parts[0]) || strings.Contains(parts[0], "..") || parts[1] != "Android" {
				return false
			}
			name := parts[2]
			return (strings.HasPrefix(name, "catalog_") && ((strings.HasSuffix(name, ".hash") && hex40.MatchString(strings.TrimSuffix(strings.TrimPrefix(name, "catalog_"), ".hash"))) || (strings.HasSuffix(name, ".bin") && hex40.MatchString(strings.TrimSuffix(strings.TrimPrefix(name, "catalog_"), ".bin"))))) || (strings.HasSuffix(name, ".bundle") && hex32.MatchString(strings.TrimSuffix(name, ".bundle")))
		}
	}
	return false
}
func (c *remoteClient) get(ctx context.Context, version, name string, cap int64) ([]byte, int64, string, error) {
	var last error
	for _, root := range cdnRoots {
		address := root + "/" + version + "/Android/" + name
		req, err := http.NewRequestWithContext(ctx, "GET", address, nil)
		if err != nil {
			return nil, 0, "", err
		}
		req.Header.Set("Cache-Control", "no-cache")
		req.Header.Set("Accept-Encoding", "identity")
		response, err := c.client.Do(req)
		if err != nil {
			last = err
			continue
		}
		if response.StatusCode != 200 || response.ContentLength > cap {
			response.Body.Close()
			last = fmt.Errorf("master-cdn-http:%d", response.StatusCode)
			continue
		}
		b, err := limited(response.Body, cap)
		response.Body.Close()
		if err != nil {
			last = err
			continue
		}
		stamp := int64(0)
		if value, err := http.ParseTime(response.Header.Get("Last-Modified")); err == nil {
			stamp = value.UnixMilli()
		}
		return b, stamp, address, nil
	}
	if last == nil {
		last = fmt.Errorf("master-cdn-unavailable")
	}
	return nil, 0, "", last
}

type candidate struct{ id, version, path string }

func (c *remoteClient) selectCatalog(ctx context.Context, r *Request) (CatalogRevision, []byte, []CatalogTable, error) {
	var revision CatalogRevision
	var data []byte
	var tables []CatalogTable
	candidates := []candidate{{r.BuiltinCatalogID, r.BuiltinVersion, ""}}
	seen := map[string]bool{r.BuiltinCatalogID: true}
	for _, input := range r.Catalogs {
		if !hex40.MatchString(input.ID) || !filepath.IsAbs(input.Path) || !filepath.IsAbs(input.HashPath) {
			return revision, nil, nil, fmt.Errorf("master-cached-catalog-identity")
		}
		b, err := plainFile(input.Path, 64<<20)
		if err != nil {
			return revision, nil, nil, err
		}
		hash, err := plainFile(input.HashPath, 128)
		if err != nil {
			return revision, nil, nil, err
		}
		if strings.TrimSpace(string(hash)) != md5hex(b) {
			return revision, nil, nil, fmt.Errorf("master-cached-catalog-hash")
		}
		rows, err := ParseCatalog(b)
		if err != nil {
			return revision, nil, nil, err
		}
		version, err := CatalogVersion(rows)
		if err != nil {
			return revision, nil, nil, err
		}
		if seen[input.ID] {
			continue
		}
		seen[input.ID] = true
		candidates = append(candidates, candidate{input.ID, version, input.Path})
	}
	var unavailable []string
	for _, input := range candidates {
		hash, stamp, address, err := c.get(ctx, input.version, "catalog_"+input.id+".hash", 128)
		if err != nil {
			unavailable = append(unavailable, input.id)
			continue
		}
		md5 := strings.TrimSpace(string(hash))
		if !hex32.MatchString(md5) {
			return revision, nil, nil, fmt.Errorf("master-published-catalog-hash")
		}
		b, err := plainFile(filepath.Join(r.Cache, "catalog-"+md5+".bin"), 64<<20)
		if err != nil || md5hex(b) != md5 {
			b = nil
		}
		if b == nil && input.path != "" {
			cached, err := plainFile(input.path, 64<<20)
			if err == nil && md5hex(cached) == md5 {
				b = cached
			}
		}
		if b == nil {
			b, _, _, err = c.get(ctx, input.version, "catalog_"+input.id+".bin", 64<<20)
			if err != nil {
				return revision, nil, nil, err
			}
		}
		if md5hex(b) != md5 {
			return revision, nil, nil, fmt.Errorf("master-published-catalog-content")
		}
		rows, err := ParseCatalog(b)
		if err != nil {
			return revision, nil, nil, err
		}
		version, err := CatalogVersion(rows)
		if err != nil {
			return revision, nil, nil, err
		}
		if revision.ID != "" && (stamp == 0 || revision.PublishedAt == 0) {
			return revision, nil, nil, fmt.Errorf("master-catalog-revision-ambiguous")
		}
		if revision.ID != "" && stamp == revision.PublishedAt && md5 != revision.MD5 {
			return revision, nil, nil, fmt.Errorf("master-catalog-revision-tie")
		}
		if revision.ID == "" || stamp > revision.PublishedAt {
			revision = CatalogRevision{input.id, version, md5, SHA(b), stamp, address}
			data = b
			tables = rows
		}
		if err = atomicBytes(filepath.Join(r.Cache, "catalog-"+md5+".bin"), b); err != nil {
			return revision, nil, nil, err
		}
	}
	if revision.ID == "" {
		return revision, nil, nil, fmt.Errorf("master-catalog-unverified")
	}
	// An observed official hot-update catalog must be verifiable online. Silently
	// using the APK's older built-in data would misreport a successful latest sync.
	for _, id := range unavailable {
		if id != r.BuiltinCatalogID {
			return revision, nil, nil, fmt.Errorf("master-official-catalog-unavailable:%s", id)
		}
	}
	return revision, data, tables, nil
}
func progress(r *Request, state, message string, completed, total int) error {
	return atomicJSON(r.Progress, map[string]any{"schemaVersion": 1, "operationId": r.OperationID, "state": state, "message": message, "completed": completed, "total": total, "updatedAt": time.Now().UnixMilli()})
}

func cachedBundle(ctx context.Context, c *remoteClient, r *Request, p *programInput, b Bundle) ([]byte, error) {
	path := filepath.Join(r.Cache, b.Hash+".bundle")
	raw, err := plainFile(path, 64<<20)
	if err == nil && int64(len(raw)) == b.Size {
		if _, err = BundleTextAssets(raw, b.CRC); err == nil {
			return raw, nil
		}
	}
	if b.Local {
		member := "assets/assetpack/aa/Android/" + b.Hash + ".bundle"
		matches := 0
		for _, archive := range p.apks {
			for _, file := range archive.File {
				if file.Name != member && file.Name != "assets/aa/Android/"+b.Hash+".bundle" {
					continue
				}
				matches++
				input, err := file.Open()
				if err != nil {
					return nil, err
				}
				raw, err = limited(input, 64<<20)
				input.Close()
				if err != nil {
					return nil, err
				}
			}
		}
		if matches != 1 {
			return nil, fmt.Errorf("master-apk-local-bundle-missing-or-duplicate")
		}
	} else {
		raw, _, _, err = c.get(ctx, b.Version, b.Hash+".bundle", 64<<20)
		if err != nil {
			return nil, err
		}
	}
	if int64(len(raw)) != b.Size {
		return nil, fmt.Errorf("master-bundle-published-size")
	}
	if _, err = BundleTextAssets(raw, b.CRC); err != nil {
		return nil, err
	}
	if err = atomicBytes(path, raw); err != nil {
		return nil, err
	}
	return raw, nil
}

var temporaryName = regexp.MustCompile(`^\.master-part-[0-9]{1,20}$`)

func cleanCandidate(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		base := strings.TrimSuffix(strings.TrimSuffix(name, ".json"), ".bin")
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || (!temporaryName.MatchString(name) && (!tablePattern.MatchString(base) || (name != base+".json" && name != base+".bin"))) {
			return fmt.Errorf("master-candidate-existing-entry")
		}
		if err = os.Remove(filepath.Join(dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func Fetch(requestPath, resultPath string) (result *Result, err error) {
	r, err := requestFile(requestPath)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(resultPath) || filepath.Dir(resultPath) != filepath.Dir(r.Progress) {
		return nil, fmt.Errorf("master-result-path")
	}
	release, err := LockDirectory(r.Cache)
	if err != nil {
		return nil, err
	}
	defer release()
	if err = os.Remove(resultPath); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	defer func() {
		if err != nil {
			_ = progress(r, "failed", err.Error(), 0, 0)
		}
	}()
	if err = progress(r, "schema", "正在从官服实际程序提取 master 字段定义", 0, 0); err != nil {
		return nil, err
	}
	p, err := readProgram(r)
	if err != nil {
		return nil, err
	}
	defer p.close()
	c := newRemote(r)
	defer c.client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	if err = progress(r, "catalog", "正在在线核对官服公开资源 catalog 的最新修订", 0, 0); err != nil {
		return nil, err
	}
	revision, _, tables, err := c.selectCatalog(ctx, r)
	if err != nil {
		return nil, err
	}
	if err = cleanCandidate(r.Output); err != nil {
		return nil, err
	}
	type bundleJob struct {
		bundle Bundle
		names  []string
	}
	jobsByHash := map[string]*bundleJob{}
	for _, table := range tables {
		job, has := jobsByHash[table.Bundle.Hash]
		if !has {
			job = &bundleJob{bundle: table.Bundle}
			jobsByHash[table.Bundle.Hash] = job
		} else if job.bundle != table.Bundle {
			return nil, fmt.Errorf("master-catalog-conflicting-bundle")
		}
		job.names = append(job.names, table.Name)
	}
	jobs := make(chan *bundleJob, len(jobsByHash))
	for _, job := range jobsByHash {
		jobs <- job
	}
	close(jobs)
	type processed struct {
		files []MasterFile
		err   error
	}
	completed := make(chan processed, len(jobsByHash))
	var workers sync.WaitGroup
	for i := 0; i < 4; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for job := range jobs {
				if ctx.Err() != nil {
					completed <- processed{err: ctx.Err()}
					continue
				}
				raw, err := cachedBundle(ctx, c, r, p, job.bundle)
				if err != nil {
					completed <- processed{err: err}
					cancel()
					continue
				}
				assets, err := BundleTextAssets(raw, job.bundle.CRC)
				if err != nil {
					completed <- processed{err: err}
					cancel()
					continue
				}
				files := []MasterFile{}
				for _, name := range job.names {
					encrypted, has := assets[name]
					if !has {
						err = fmt.Errorf("master-catalog-textasset-missing:%s", name)
						break
					}
					decoded, decodeErr := DecodeTable(encrypted, name, p.schema)
					if decodeErr != nil {
						err = fmt.Errorf("%s:%w", name, decodeErr)
						break
					}
					fileName := name + decoded.Extension
					data := decoded.Bytes
					if decoded.Extension == ".json" {
						data = append(data, '\n')
					}
					if err = atomicBytes(filepath.Join(r.Output, fileName), data); err != nil {
						break
					}
					files = append(files, MasterFile{fileName, int64(len(data)), SHA(data), decoded.Rows, decoded.Format})
				}
				if err != nil {
					cancel()
				}
				completed <- processed{files, err}
			}
		}()
	}
	go func() { workers.Wait(); close(completed) }()
	result = &Result{SchemaVersion: 1, Kind: "seraph-android-master-sync", OperationID: r.OperationID, Catalog: revision, IL2CPPSHA256: r.IL2CPPSHA256, MetadataSHA256: r.MetadataSHA256, LegacyRetainedTables: []string{}, Files: []MasterFile{}}
	var firstError error
	totalBytes := int64(0)
	for item := range completed {
		if item.err != nil {
			if firstError == nil {
				firstError = item.err
			}
			continue
		}
		result.Files = append(result.Files, item.files...)
		for _, file := range item.files {
			totalBytes += file.Bytes
		}
		if totalBytes > 512<<20 && firstError == nil {
			firstError = fmt.Errorf("master-decoded-total-size")
			cancel()
		}
		if e := progress(r, "decoding", fmt.Sprintf("正在同步官服 master %s：%d / %d 表已验证", revision.Version, len(result.Files), len(tables)), len(result.Files), len(tables)); e != nil && firstError == nil {
			firstError = e
			cancel()
		}
	}
	if firstError != nil {
		return nil, firstError
	}
	if len(result.Files) != len(tables) {
		return nil, fmt.Errorf("master-catalog-coverage-incomplete")
	}
	sort.Slice(result.Files, func(i, j int) bool { return result.Files[i].Name < result.Files[j].Name })
	seen := map[string]bool{}
	masterList, fileList := strings.Builder{}, strings.Builder{}
	for _, file := range result.Files {
		if seen[file.Name] {
			return nil, fmt.Errorf("master-output-duplicate")
		}
		seen[file.Name] = true
		line := file.Name + ":" + file.SHA256 + "\n"
		fileList.WriteString(line)
		result.TotalRows += file.Rows
		if strings.HasSuffix(file.Name, ".json") {
			result.JSONTableCount++
			masterList.WriteString(line)
		} else {
			result.LegacyRetainedTables = append(result.LegacyRetainedTables, strings.TrimSuffix(file.Name, ".bin"))
		}
	}
	result.TableCount = len(tables)
	result.MasterSHA256 = SHA([]byte(masterList.String()))
	result.FileListSHA256 = SHA([]byte(fileList.String()))
	result.CheckedAt = time.Now().UnixMilli()
	if err = setMasterTypes(result, p.schema); err != nil {
		return nil, err
	}
	if err = ValidateCandidate(r.Output, result); err != nil {
		return nil, err
	}
	if err = progress(r, "rechecking", "全部 master 表已验证，正在复核 CDN 在同步期间是否发生更新", len(tables), len(tables)); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", revision.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cache-Control", "no-cache")
	response, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	hash, readErr := limited(response.Body, 128)
	response.Body.Close()
	if readErr != nil {
		return nil, readErr
	}
	if response.StatusCode != 200 || strings.TrimSpace(string(hash)) != revision.MD5 {
		return nil, fmt.Errorf("master-catalog-changed-during-sync")
	}
	result.Complete = true
	result.CheckedAt = time.Now().UnixMilli()
	encoded, err := json.Marshal(result)
	if err != nil || len(encoded) > 4<<20 {
		return nil, fmt.Errorf("master-result-size")
	}
	if err = atomicJSON(resultPath, result); err != nil {
		return nil, err
	}
	if err = progress(r, "verified", fmt.Sprintf("官服 master %s 已验证：%d 表，等待私服切换和启动", revision.Version, len(tables)), len(tables), len(tables)); err != nil {
		return nil, err
	}
	return result, nil
}
func ValidateCandidate(dir string, result *Result) error {
	if result.SchemaVersion != 1 || result.Kind != "seraph-android-master-sync" || result.TableCount != len(result.Files) || result.TableCount < 1 || !hex64.MatchString(result.MasterSHA256) || !hex64.MatchString(result.FileListSHA256) || !hex40.MatchString(result.Catalog.ID) || !hex32.MatchString(result.Catalog.MD5) {
		return fmt.Errorf("master-result-identity")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	if err := validateMasterTypes(result); err != nil {
		return err
	}
	hasTypes := false
	for _, entry := range entries {
		if entry.Name() == masterTypesFile {
			hasTypes = true
		}
	}
	expectedCount := len(result.Files)
	if hasTypes {
		expectedCount++
	}
	if len(entries) != expectedCount {
		return fmt.Errorf("master-candidate-file-coverage")
	}
	expected := map[string]bool{}
	if hasTypes {
		raw, err := plainFile(filepath.Join(dir, masterTypesFile), maxMasterTypesBytes)
		if err != nil || result.MasterTypesJSON == "" || SHA(raw) != result.MasterTypesSHA256 || string(raw) != result.MasterTypesJSON {
			return fmt.Errorf("master-candidate-type-evidence-changed")
		}
		expected[masterTypesFile] = true
	}
	masterList, fileList := strings.Builder{}, strings.Builder{}
	jsonCount, totalRows := 0, 0
	legacy := []string{}
	for i, file := range result.Files {
		if i > 0 && result.Files[i-1].Name >= file.Name {
			return fmt.Errorf("master-result-file-order")
		}
		name := strings.TrimSuffix(strings.TrimSuffix(file.Name, ".json"), ".bin")
		if expected[file.Name] || !tablePattern.MatchString(name) || (file.Name != name+".json" && file.Name != name+".bin") || !hex64.MatchString(file.SHA256) || file.Bytes < 1 || file.Bytes > maxPayload || file.Rows < 0 {
			return fmt.Errorf("master-result-file")
		}
		expected[file.Name] = true
		b, err := plainFile(filepath.Join(dir, file.Name), maxPayload)
		if err != nil {
			return err
		}
		if int64(len(b)) != file.Bytes || SHA(b) != file.SHA256 {
			return fmt.Errorf("master-candidate-file-changed")
		}
		if strings.HasSuffix(file.Name, ".json") {
			if file.Format != "memorypack" && file.Format != "flatbuffers-empty" {
				return fmt.Errorf("master-result-json-format")
			}
			var doc struct {
				Items []json.RawMessage `json:"items"`
			}
			if err = json.Unmarshal(b, &doc); err != nil {
				return err
			}
			if doc.Items == nil || len(doc.Items) != file.Rows {
				return fmt.Errorf("master-candidate-json-items")
			}
			for _, row := range doc.Items {
				if len(row) == 0 || row[0] != '{' {
					return fmt.Errorf("master-candidate-json-row")
				}
			}
			jsonCount++
			masterList.WriteString(file.Name + ":" + file.SHA256 + "\n")
		} else {
			if file.Format != "flatbuffers-retained" {
				return fmt.Errorf("master-result-legacy-format")
			}
			legacy = append(legacy, name)
			rows, err := LegacyCount(b)
			if err != nil || rows != file.Rows {
				return fmt.Errorf("master-candidate-legacy")
			}
		}
		fileList.WriteString(file.Name + ":" + file.SHA256 + "\n")
		totalRows += file.Rows
	}
	for _, entry := range entries {
		if !expected[entry.Name()] {
			return fmt.Errorf("master-candidate-extra-file")
		}
	}
	if jsonCount != result.JSONTableCount || totalRows != result.TotalRows || SHA([]byte(masterList.String())) != result.MasterSHA256 || SHA([]byte(fileList.String())) != result.FileListSHA256 {
		return fmt.Errorf("master-candidate-summary")
	}
	if len(legacy) != len(result.LegacyRetainedTables) {
		return fmt.Errorf("master-candidate-legacy-summary")
	}
	for i := range legacy {
		if legacy[i] != result.LegacyRetainedTables[i] {
			return fmt.Errorf("master-candidate-legacy-summary")
		}
	}
	return nil
}
