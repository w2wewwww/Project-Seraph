package master

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"lilypad/internal/hashing"
)

// MasterTypesFile is runtime evidence emitted by the matching master decoder.
// It is not a game table and never contributes to the raw JSON fingerprint.
const MasterTypesFile = ".save-sync-master-types"
const MasterDataAlgorithm = "lilypad-master-data/1"
const masterTypesFormat = "lilypad-master-types/1"
const maxMasterTypesBytes = 2 << 20

// Compatibility describes the immutable game-data snapshot loaded at startup.
// Raw file identity remains available separately through Fingerprint.
type Compatibility struct {
	Algorithm   string `json:"algorithm"`
	Mode        string `json:"mode"`
	DataSHA256  string `json:"dataSha256"`
	TypesSHA256 string `json:"typesSha256"`
	TableCount  int    `json:"tableCount"`
	ProofStatus string `json:"proofStatus"`
	Error       string `json:"error,omitempty"`
}

type masterClass struct {
	Gen    string      `json:"gen"`
	Fields [][2]string `json:"fields"`
}

type masterSchema struct {
	Classes map[string]masterClass `json:"classes"`
	Enums   []string               `json:"enums"`
}

type masterTypes struct {
	Format       string            `json:"format"`
	SourceKind   string            `json:"sourceKind"`
	SourceSHA256 string            `json:"sourceSha256"`
	Files        map[string]string `json:"files"`
	Schema       masterSchema      `json:"schema"`
}

var masterDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var masterTypeNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
var masterGameNamePattern = regexp.MustCompile(`^Master[A-Za-z0-9_]+\.json$`)

func masterContentHash(value any) (string, error) {
	raw, err := hashing.CanonicalJSON(value)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

// strictMasterJSON preserves numbers and refuses ambiguous duplicate keys.
func strictMasterJSON(raw []byte) (any, error) {
	if !utf8.Valid(raw) {
		return nil, errors.New("master JSON is not UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	value, err := readMasterValue(dec, 0)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, errors.New("master JSON has trailing content")
	}
	return value, nil
}

func readMasterValue(dec *json.Decoder, depth int) (any, error) {
	if depth > 100 {
		return nil, errors.New("master JSON nesting exceeds compatibility boundary")
	}
	token, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch token {
	case json.Delim('{'):
		value := map[string]any{}
		for dec.More() {
			key, err := dec.Token()
			if err != nil {
				return nil, err
			}
			name, ok := key.(string)
			if !ok {
				return nil, errors.New("master JSON object key is invalid")
			}
			if _, exists := value[name]; exists {
				return nil, errors.New("master JSON has a duplicate object key")
			}
			value[name], err = readMasterValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim('}') {
			return nil, errors.New("master JSON object is incomplete")
		}
		return value, nil
	case json.Delim('['):
		value := []any{}
		for dec.More() {
			child, err := readMasterValue(dec, depth+1)
			if err != nil {
				return nil, err
			}
			value = append(value, child)
		}
		end, err := dec.Token()
		if err != nil || end != json.Delim(']') {
			return nil, errors.New("master JSON array is incomplete")
		}
		return value, nil
	default:
		if _, delimiter := token.(json.Delim); delimiter {
			return nil, errors.New("master JSON delimiter is invalid")
		}
		return token, nil
	}
}

func gameDocument(raw []byte) (map[string]any, error) {
	value, err := strictMasterJSON(raw)
	if err != nil {
		return nil, err
	}
	doc, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("master game table is not an object")
	}
	items, ok := doc["items"].([]any)
	if !ok {
		return nil, errors.New("master game table has no items array")
	}
	for _, row := range items {
		if _, ok := row.(map[string]any); !ok {
			return nil, errors.New("master game table row is not an object")
		}
	}
	return doc, nil
}

func readMasterTypes(path string) (*masterTypes, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxMasterTypesBytes {
		return nil, errors.New("master type evidence is not a bounded regular file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxMasterTypesBytes+1))
	if err != nil || len(raw) > maxMasterTypesBytes {
		return nil, errors.New("master type evidence exceeds size boundary")
	}
	value, err := strictMasterJSON(raw)
	if err != nil {
		return nil, err
	}
	// Fixed-size Go arrays alone would silently discard extra tuple members.
	root, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("master type evidence is not an object")
	}
	if schema, ok := root["schema"].(map[string]any); ok {
		if classes, ok := schema["classes"].(map[string]any); ok {
			for _, value := range classes {
				if class, ok := value.(map[string]any); ok {
					if fields, ok := class["fields"].([]any); ok {
						for _, value := range fields {
							pair, ok := value.([]any)
							if !ok || len(pair) != 2 {
								return nil, errors.New("master field evidence is not a two-member tuple")
							}
						}
					}
				}
			}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var proof masterTypes
	if err := dec.Decode(&proof); err != nil {
		return nil, err
	}
	if proof.Format != masterTypesFormat ||
		(proof.SourceKind != "dump-cs" && proof.SourceKind != "il2cpp-metadata") ||
		!masterDigestPattern.MatchString(proof.SourceSHA256) || len(proof.Schema.Classes) == 0 {
		return nil, errors.New("master type evidence identity is invalid")
	}
	return &proof, nil
}

func (d *Data) loadCompatibility(dir string) {
	c := Compatibility{Algorithm: MasterDataAlgorithm, Mode: "exact-json", ProofStatus: "missing"}
	defer func() {
		d.compatibility = c
		// Only fingerprints are retained; game lookups keep their existing rows.
		for _, file := range d.files {
			file.gameDocument = nil
		}
	}()
	names := []string{}
	for name, file := range d.files {
		if file.gameError != nil {
			c.Error = fmt.Sprintf("%s: %s", file.Name, file.gameError)
			return
		}
		if file.gameDocument != nil {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	c.TableCount = len(names)
	if len(names) == 0 {
		c.Error = "no game master tables are loaded"
		return
	}
	proof, err := readMasterTypes(filepath.Join(dir, MasterTypesFile))
	if err != nil && !os.IsNotExist(err) {
		c.ProofStatus, c.Error = "invalid", "master type evidence is invalid: "+err.Error()
		return
	}
	var normalizer *masterNormalizer
	if proof != nil {
		c.Mode, c.ProofStatus = "typed-json", "verified"
		if len(proof.Files) != len(names) {
			c.ProofStatus, c.Error = "invalid", "master type evidence game-table coverage differs"
			return
		}
		for _, name := range names {
			file := d.files[name]
			if !masterGameNamePattern.MatchString(file.Name) || proof.Files[file.Name] != file.sourceSHA256 {
				c.ProofStatus, c.Error = "invalid", "master type evidence does not bind loaded table "+file.Name
				return
			}
		}
		normalizer, err = newMasterNormalizer(proof.Schema)
		if err != nil {
			c.ProofStatus, c.Error = "invalid", err.Error()
			return
		}
	}
	// Feed the same canonical envelope one sorted table at a time. Keeping a
	// second full-master buffer until startup completes is unnecessary on phones.
	dataHash := sha256.New()
	algorithm, _ := json.Marshal(c.Algorithm)
	dataHash.Write([]byte(`{"algorithm":`))
	dataHash.Write(algorithm)
	dataHash.Write([]byte(`,"tables":{`))
	tableTypes := map[string]string{}
	for i, name := range names {
		value := any(d.files[name].gameDocument)
		if normalizer != nil {
			kind := name + "List"
			if _, known := normalizer.schema.Classes[kind]; !known {
				// Legacy tables without a row schema are safe only when wholly empty.
				doc := d.files[name].gameDocument
				if len(doc) != 1 || len(doc["items"].([]any)) != 0 {
					err = errors.New("nonempty master table has no declared row schema")
				} else {
					tableTypes[name] = "untyped-empty"
				}
			} else {
				err = normalizer.useType(kind, 0)
				if err == nil {
					value, err = normalizer.value(value, kind, 0)
				}
				tableTypes[name] = kind
			}
			if err != nil {
				c.ProofStatus, c.Error = "invalid", name+": "+err.Error()
				return
			}
		}
		raw, err := hashing.CanonicalJSONTree(value)
		if err != nil {
			c.Error = "master data cannot be normalized: " + err.Error()
			return
		}
		if i > 0 {
			dataHash.Write([]byte(","))
		}
		key, _ := json.Marshal(name)
		dataHash.Write(key)
		dataHash.Write([]byte(":"))
		dataHash.Write(raw)
		d.files[name].gameDocument = nil
	}
	dataHash.Write([]byte("}}"))
	c.TypesSHA256, err = masterContentHash(map[string]any{"format": masterTypesFormat, "mode": c.Mode})
	if normalizer != nil {
		c.TypesSHA256, err = masterContentHash(map[string]any{"format": masterTypesFormat, "mode": c.Mode,
			"tables": tableTypes, "classes": normalizer.usedClasses, "enums": normalizer.usedEnums})
	}
	if err == nil {
		c.DataSHA256 = hex.EncodeToString(dataHash.Sum(nil))
	}
	if err != nil {
		c.DataSHA256, c.TypesSHA256, c.Error = "", "", "master data cannot be normalized: "+err.Error()
	}
}

// Compatibility returns a value copy and never rereads files on disk.
func (d *Data) Compatibility() Compatibility {
	if d == nil {
		return Compatibility{Algorithm: MasterDataAlgorithm, Error: "master data is not loaded"}
	}
	return d.compatibility
}

type masterNormalizer struct {
	schema      masterSchema
	enums       map[string]bool
	fields      map[string]map[string]string
	usedClasses map[string]masterClass
	usedEnums   map[string]string
}

func newMasterNormalizer(schema masterSchema) (*masterNormalizer, error) {
	n := &masterNormalizer{schema: schema, enums: map[string]bool{}, fields: map[string]map[string]string{}, usedClasses: map[string]masterClass{}, usedEnums: map[string]string{}}
	for _, name := range schema.Enums {
		if !masterTypeNamePattern.MatchString(name) || n.enums[name] {
			return nil, errors.New("master enum evidence is invalid or duplicated")
		}
		n.enums[name] = true
	}
	for name, class := range schema.Classes {
		if !masterTypeNamePattern.MatchString(name) || n.enums[name] ||
			(class.Gen != "Object" && class.Gen != "VersionTolerant") || class.Fields == nil || len(class.Fields) > 254 {
			return nil, errors.New("master class evidence is invalid")
		}
		fields := make(map[string]string, len(class.Fields))
		for _, field := range class.Fields {
			if !masterTypeNamePattern.MatchString(field[0]) || field[1] == "" || fields[field[0]] != "" {
				return nil, errors.New("master field evidence is invalid or duplicated")
			}
			fields[field[0]] = field[1]
		}
		n.fields[name] = fields
	}
	return n, nil
}

func (n *masterNormalizer) useType(kind string, depth int) error {
	if depth > 100 {
		return errors.New("master schema nesting exceeds compatibility boundary")
	}
	if strings.HasSuffix(kind, "[]") {
		return n.useType(strings.TrimSuffix(kind, "[]"), depth+1)
	}
	if _, _, known := masterIntegerType(kind); known || kind == "float" || kind == "double" || kind == "string" || kind == "bool" {
		return nil
	}
	if n.enums[kind] {
		n.usedEnums[kind] = "int32"
		return nil
	}
	if _, seen := n.usedClasses[kind]; seen {
		return nil
	}
	class, known := n.schema.Classes[kind]
	if !known {
		return errors.New("master field type is not declared: " + kind)
	}
	n.usedClasses[kind] = class
	for _, field := range class.Fields {
		if err := n.useType(field[1], depth+1); err != nil {
			return err
		}
	}
	return nil
}

func masterIntegerType(kind string) (bits int, unsigned, known bool) {
	switch kind {
	case "sbyte":
		return 8, false, true
	case "byte":
		return 8, true, true
	case "short":
		return 16, false, true
	case "ushort", "char":
		return 16, true, true
	case "int":
		return 32, false, true
	case "uint":
		return 32, true, true
	case "long":
		return 64, false, true
	case "ulong":
		return 64, true, true
	default:
		return 0, false, false
	}
}

// value normalizes the private number-preserving tree in place. It has no shared
// references with business Rows and is discarded after the startup fingerprint.
func (n *masterNormalizer) value(value any, kind string, depth int) (any, error) {
	if depth > 100 {
		return nil, errors.New("typed master nesting exceeds compatibility boundary")
	}
	if strings.HasSuffix(kind, "[]") {
		if value == nil {
			return nil, nil
		}
		array, ok := value.([]any)
		if !ok {
			return nil, errors.New("declared master array has a different value type")
		}
		childKind := strings.TrimSuffix(kind, "[]")
		for i, child := range array {
			var err error
			array[i], err = n.value(child, childKind, depth+1)
			if err != nil {
				return nil, err
			}
		}
		return array, nil
	}
	if kind == "string" {
		if value == nil {
			return nil, nil
		}
		if _, ok := value.(string); ok {
			return value, nil
		}
		return nil, errors.New("declared master string has a different value type")
	}
	if kind == "bool" {
		if _, ok := value.(bool); ok {
			return value, nil
		}
		return nil, errors.New("declared master boolean has a different value type")
	}
	bits, unsigned, integer := masterIntegerType(kind)
	if n.enums[kind] {
		bits, unsigned, integer = 32, false, true
	}
	if integer || kind == "float" || kind == "double" {
		number, ok := value.(json.Number)
		if !ok {
			return nil, errors.New("declared master number has a different value type")
		}
		if integer {
			raw := string(number)
			// Most decoded integer fields already use integral decimal notation.
			// Avoid a JSON round trip and decoder allocation for every such value.
			if strings.ContainsAny(raw, ".eE") {
				canonical, err := hashing.CanonicalJSONTree(number)
				if err != nil {
					return nil, err
				}
				raw = string(canonical)
			}
			if raw == "-0" {
				raw = "0"
			}
			var err error
			if unsigned {
				_, err = strconv.ParseUint(raw, 10, bits)
			} else {
				_, err = strconv.ParseInt(raw, 10, bits)
			}
			if err != nil {
				return nil, errors.New("master integer exceeds its declared exact range")
			}
			return json.Number(raw), nil
		}
		precision := 64
		if kind == "float" {
			precision = 32
		}
		v, err := strconv.ParseFloat(string(number), precision)
		if err != nil || math.IsInf(v, 0) || math.IsNaN(v) {
			return nil, errors.New("master float is not finite in its declared precision")
		}
		if precision == 32 {
			return []any{"float32-bits", fmt.Sprintf("%08x", math.Float32bits(float32(v)))}, nil
		}
		return []any{"float64-bits", fmt.Sprintf("%016x", math.Float64bits(v))}, nil
	}
	fields, known := n.fields[kind]
	if !known {
		return nil, errors.New("master object type is not declared")
	}
	if value == nil {
		return nil, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("declared master object has a different value type")
	}
	for key, child := range object {
		fieldKind, exists := fields[key]
		if !exists {
			return nil, errors.New("master field is absent from type evidence: " + kind + "." + key)
		}
		var err error
		object[key], err = n.value(child, fieldKind, depth+1)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", kind, key, err)
		}
	}
	return object, nil
}
