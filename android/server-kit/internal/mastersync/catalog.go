package mastersync

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

var labelPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)
var tablePattern = regexp.MustCompile(`^Master[A-Za-z0-9_]+$`)
var hex32 = regexp.MustCompile(`^[a-f0-9]{32}$`)
var hex40 = regexp.MustCompile(`^[a-f0-9]{40}$`)
var hex64 = regexp.MustCompile(`^[a-f0-9]{64}$`)

const nullOffset uint32 = 0xffffffff
const bundleType = "UnityEngine.ResourceManagement.ResourceProviders.IAssetBundleResource"
const bundleProvider = "UnityEngine.ResourceManagement.ResourceProviders.AssetBundleProvider"
const bundleOptions = "UnityEngine.ResourceManagement.ResourceProviders.AssetBundleRequestOptions"

var cdnRoots = []string{"https://heaven-burns-red-assets.akamaized.net/prod/assets", "https://heaven-burns-red-assets-ap.akamaized.net/prod/assets", "https://heaven-burns-red-assets-kr.akamaized.net/prod/assets"}

type Bundle struct {
	Hash    string `json:"hash"`
	Version string `json:"version"`
	Size    int64  `json:"bytes"`
	CRC     uint32 `json:"crc32"`
	Local   bool   `json:"local"`
}
type CatalogTable struct {
	Name   string `json:"name"`
	Bundle Bundle `json:"bundle"`
}
type stringKey struct {
	id  uint32
	sep string
}
type catalogReader struct {
	b          []byte
	strings    map[stringKey]string
	operations int
}

func (c *catalogReader) span(off uint32, n uint32) ([]byte, error) {
	c.operations++
	if c.operations > 8000000 || off > 0x3fffffff || uint64(off)+uint64(n) > uint64(len(c.b)) {
		return nil, fmt.Errorf("master-catalog-boundary")
	}
	return c.b[off : off+n], nil
}
func (c *catalogReader) words(off uint32, n int) ([]uint32, error) {
	b, err := c.span(off, uint32(n*4))
	if err != nil {
		return nil, err
	}
	v := make([]uint32, n)
	for i := range v {
		v[i] = binary.LittleEndian.Uint32(b[i*4:])
	}
	return v, nil
}
func (c *catalogReader) array(off uint32, stride int) ([]uint32, error) {
	if off == nullOffset {
		return nil, nil
	}
	if off < 4 || stride <= 0 {
		return nil, fmt.Errorf("master-catalog-array-offset")
	}
	v, err := c.words(off-4, 1)
	if err != nil {
		return nil, err
	}
	if v[0]%uint32(stride*4) != 0 || v[0]/uint32(stride*4) > 250000 {
		return nil, fmt.Errorf("master-catalog-array-size")
	}
	return c.words(off, int(v[0]/4))
}
func (c *catalogReader) plain(id uint32) (string, error) {
	if id == nullOffset {
		return "", nil
	}
	if id&0x40000000 != 0 {
		return "", fmt.Errorf("master-catalog-string-flags")
	}
	off := id & 0x3fffffff
	if off < 4 {
		return "", fmt.Errorf("master-catalog-string-offset")
	}
	size, err := c.words(off-4, 1)
	if err != nil {
		return "", err
	}
	if size[0] > 16384 {
		return "", fmt.Errorf("master-catalog-string-size")
	}
	b, err := c.span(off, size[0])
	if err != nil {
		return "", err
	}
	var s string
	if id&0x80000000 != 0 {
		if len(b)%2 != 0 {
			return "", fmt.Errorf("master-catalog-utf16")
		}
		u := make([]uint16, len(b)/2)
		for i := range u {
			u[i] = binary.LittleEndian.Uint16(b[i*2:])
		}
		s = string(utf16.Decode(u))
	} else {
		if !utf8.Valid(b) {
			return "", fmt.Errorf("master-catalog-encoding")
		}
		s = string(b)
	}
	if strings.ContainsRune(s, 0) {
		return "", fmt.Errorf("master-catalog-string-nul")
	}
	return s, nil
}
func (c *catalogReader) text(id uint32, sep string) (string, error) {
	key := stringKey{id, sep}
	if s, ok := c.strings[key]; ok {
		return s, nil
	}
	var s string
	var err error
	if id != nullOffset && id&0x40000000 != 0 {
		if sep == "" || id&0x80000000 != 0 {
			return "", fmt.Errorf("master-catalog-dynamic-flags")
		}
		seen := map[uint32]bool{}
		parts := []string{}
		for id != nullOffset {
			off := id & 0x3fffffff
			if seen[off] || len(seen) >= 128 {
				return "", fmt.Errorf("master-catalog-dynamic-cycle")
			}
			seen[off] = true
			v, e := c.words(off, 2)
			if e != nil {
				return "", e
			}
			part, e := c.plain(v[0])
			if e != nil {
				return "", e
			}
			parts = append(parts, part)
			id = v[1]
		}
		for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
			parts[i], parts[j] = parts[j], parts[i]
		}
		s = strings.Join(parts, sep)
	} else {
		s, err = c.plain(id)
	}
	if err != nil {
		return "", err
	}
	if len(s) > 32768 {
		return "", fmt.Errorf("master-catalog-dynamic-size")
	}
	c.strings[key] = s
	return s, nil
}
func (c *catalogReader) declared(off uint32) (string, error) {
	v, err := c.words(off, 2)
	if err != nil {
		return "", err
	}
	return c.text(v[1], ".")
}
func (c *catalogReader) key(off uint32) (string, error) {
	v, err := c.words(off, 2)
	if err != nil {
		return "", err
	}
	kind, err := c.declared(v[0])
	if err != nil {
		return "", err
	}
	if kind != "System.String" {
		return "", nil
	}
	b, err := c.span(v[1], 8)
	if err != nil {
		return "", err
	}
	sep := binary.LittleEndian.Uint16(b[4:])
	if sep != 0 && sep != 47 && sep != 92 && sep != 46 && sep != 45 && sep != 95 && sep != 44 {
		return "", fmt.Errorf("master-catalog-key-separator")
	}
	separator := ""
	if sep != 0 {
		separator = string(rune(sep))
	}
	return c.text(binary.LittleEndian.Uint32(b), separator)
}
func bundleURL(raw string) (Bundle, error) {
	var b Bundle
	if strings.HasPrefix(raw, "{UnityEngine.AddressableAssets.Addressables.RuntimePath}/Android/") {
		hash := strings.TrimSuffix(strings.TrimPrefix(raw, "{UnityEngine.AddressableAssets.Addressables.RuntimePath}/Android/"), ".bundle")
		if !hex32.MatchString(hash) || !strings.HasSuffix(raw, ".bundle") {
			return b, fmt.Errorf("master-local-bundle-path")
		}
		b.Hash = hash
		b.Local = true
		return b, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return b, fmt.Errorf("master-bundle-url")
	}
	path := strings.TrimPrefix(u.Path, "/")
	if u.Host != "assets" {
		approved := false
		for _, root := range cdnRoots {
			p, _ := url.Parse(root)
			if u.Host == p.Host && strings.HasPrefix(u.Path, p.Path+"/") {
				path = strings.TrimPrefix(u.Path, p.Path+"/")
				approved = true
				break
			}
		}
		if !approved {
			return b, fmt.Errorf("master-bundle-origin")
		}
	}
	parts := strings.Split(path, "/")
	if len(parts) != 3 || !labelPattern.MatchString(parts[0]) || strings.Contains(parts[0], "..") || parts[1] != "Android" || !strings.HasSuffix(parts[2], ".bundle") {
		return b, fmt.Errorf("master-bundle-path")
	}
	b.Hash = strings.TrimSuffix(parts[2], ".bundle")
	if !hex32.MatchString(b.Hash) {
		return b, fmt.Errorf("master-bundle-hash")
	}
	b.Version = parts[0]
	return b, nil
}
func ParseCatalog(data []byte) ([]CatalogTable, error) {
	if len(data) < 32 || len(data) > 64<<20 || binary.LittleEndian.Uint32(data) != 0x0de38942 || binary.LittleEndian.Uint32(data[4:]) != 2 {
		return nil, fmt.Errorf("master-catalog-format-unsupported")
	}
	c := &catalogReader{b: data, strings: map[stringKey]string{}}
	keys, err := c.array(binary.LittleEndian.Uint32(data[8:]), 2)
	if err != nil {
		return nil, err
	}
	if len(keys) == 0 {
		return nil, fmt.Errorf("master-catalog-empty")
	}
	tables := map[string]CatalogTable{}
	for i := 0; i < len(keys); i += 2 {
		name, err := c.key(keys[i])
		if err != nil {
			return nil, err
		}
		if !tablePattern.MatchString(name) {
			continue
		}
		if _, has := tables[name]; has {
			return nil, fmt.Errorf("master-catalog-duplicate-table")
		}
		roots, err := c.array(keys[i+1], 1)
		if err != nil {
			return nil, err
		}
		if len(roots) != 1 {
			return nil, fmt.Errorf("master-catalog-table-location-ambiguous:%s", name)
		}
		loc, err := c.words(roots[0], 7)
		if err != nil {
			return nil, err
		}
		primary, err := c.text(loc[0], "/")
		if err != nil || primary != name {
			return nil, fmt.Errorf("master-catalog-primary-key")
		}
		internal, err := c.text(loc[1], "/")
		if err != nil || internal != "Assets/Excel/MasterBin/"+name+".bytes" {
			return nil, fmt.Errorf("master-catalog-master-path")
		}
		kind, err := c.declared(loc[6])
		if err != nil || kind != "UnityEngine.TextAsset" {
			return nil, fmt.Errorf("master-catalog-master-type")
		}
		deps, err := c.array(loc[3], 1)
		if err != nil {
			return nil, err
		}
		pending := append([]uint32(nil), deps...)
		seen := map[uint32]bool{}
		bundles := []Bundle{}
		for len(pending) > 0 {
			if len(seen) > 4096 {
				return nil, fmt.Errorf("master-catalog-dependency-limit")
			}
			off := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			if seen[off] {
				return nil, fmt.Errorf("master-catalog-master-dependency-cycle-or-duplicate")
			}
			seen[off] = true
			d, err := c.words(off, 7)
			if err != nil {
				return nil, err
			}
			kind, err := c.declared(d[6])
			if err != nil {
				return nil, err
			}
			children, err := c.array(d[3], 1)
			if err != nil {
				return nil, err
			}
			pending = append(pending, children...)
			if kind != bundleType {
				continue
			}
			provider, err := c.text(d[2], ".")
			if err != nil || provider != bundleProvider {
				return nil, fmt.Errorf("master-catalog-bundle-provider")
			}
			raw, err := c.text(d[1], "/")
			if err != nil {
				return nil, err
			}
			bundle, err := bundleURL(raw)
			if err != nil {
				return nil, err
			}
			extra, err := c.words(d[5], 2)
			if err != nil {
				return nil, err
			}
			extraKind, err := c.declared(extra[0])
			if err != nil || extraKind != bundleOptions {
				return nil, fmt.Errorf("master-catalog-bundle-options")
			}
			options, err := c.words(extra[1], 5)
			if err != nil {
				return nil, err
			}
			hash, err := c.span(options[0], 16)
			if err != nil {
				return nil, err
			}
			if hex.EncodeToString(hash) != bundle.Hash {
				return nil, fmt.Errorf("master-catalog-bundle-hash-mismatch")
			}
			bundle.CRC = options[2]
			bundle.Size = int64(options[3])
			if bundle.Size <= 0 || bundle.Size > 64<<20 {
				return nil, fmt.Errorf("master-catalog-bundle-size")
			}
			bundles = append(bundles, bundle)
		}
		if len(bundles) != 1 {
			return nil, fmt.Errorf("master-catalog-owner-bundle-ambiguous:%s", name)
		}
		tables[name] = CatalogTable{name, bundles[0]}
	}
	if len(tables) == 0 || len(tables) > 4096 {
		return nil, fmt.Errorf("master-catalog-master-count")
	}
	names := make([]string, 0, len(tables))
	for name := range tables {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]CatalogTable, 0, len(names))
	for _, name := range names {
		out = append(out, tables[name])
	}
	return out, nil
}
func CatalogVersion(tables []CatalogTable) (string, error) {
	version := ""
	for _, t := range tables {
		if t.Bundle.Local {
			continue
		}
		if version != "" && version != t.Bundle.Version {
			return "", fmt.Errorf("master-catalog-mixed-resource-label")
		}
		version = t.Bundle.Version
	}
	if !labelPattern.MatchString(version) || strings.Contains(version, "..") {
		return "", fmt.Errorf("master-catalog-resource-label")
	}
	return version, nil
}
