package mastersync

import (
	"bytes"
	"compress/gzip"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode/utf16"

	"github.com/andybalholm/brotli"
)

// Public MasterBin format keys, equivalent to tools/masterdecode/vendor/masterbin.py.
// These are game-format constants, not player credentials or signing identities.
var outerPassword, innerPassword = masterPasswords()

func masterPasswords() ([]byte, []byte) {
	a, _ := hex.DecodeString("1db9829e8bf62404adc6f8dafb6b7c58e82243441a3cc38de782ea7392cf16eb")
	b, _ := hex.DecodeString("442dbe43dff33fc45faa42e4d734bad2b2a58e8134580c7524da7a66b7339de2")
	key := make([]byte, 32)
	for i := range key {
		key[i] = a[i] ^ b[31-i] ^ 0x66
	}
	outer := sha256.Sum256(key)
	key, _ = hex.DecodeString("9ad424d05af242ac42a962ec978223ad447241b940c7123fe556b3948dbe5731")
	inner := sha256.Sum256(key)
	return outer[:], inner[:]
}
func aesLayer(b, password []byte) ([]byte, error) {
	if len(b) < 48 || len(b)%16 != 0 || len(b) > maxPayload {
		return nil, fmt.Errorf("master-aes-boundary")
	}
	key, err := pbkdf2.Key(sha1.New, string(password), b[16:32], 10, 48)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key[:32])
	if err != nil {
		return nil, err
	}
	encrypted := append(append([]byte(nil), b[:16]...), b[32:]...)
	plain := make([]byte, len(encrypted))
	cipher.NewCBCDecrypter(block, key[32:]).CryptBlocks(plain, encrypted)
	padding := int(plain[len(plain)-1])
	if padding < 1 || padding > 16 || len(plain) < 16+padding {
		return nil, fmt.Errorf("master-aes-padding")
	}
	for _, v := range plain[len(plain)-padding:] {
		if int(v) != padding {
			return nil, fmt.Errorf("master-aes-padding")
		}
	}
	return plain[16 : len(plain)-padding], nil
}
func outerPayload(raw []byte) ([]byte, error) {
	b, err := aesLayer(raw, outerPassword)
	if err != nil {
		return nil, err
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	return limited(gz, maxPayload)
}

type memoryReader struct {
	*reader
	schema            *Schema
	enums             map[string]bool
	operations, items int
}

func (m *memoryReader) size() int {
	tag := int8(m.u8())
	var n int
	switch tag {
	case -126:
		n = int(m.i32())
	case -124:
		n = int(int16(m.u16()))
	case -122:
		n = int(int8(m.u8()))
	default:
		n = int(tag)
	}
	if n < 0 || n > maxPayload {
		m.fail("memorypack-member-size")
	}
	return n
}
func (m *memoryReader) defaultValue(ty string) any {
	if ty == "bool" {
		return false
	}
	if m.enums[ty] {
		return 0
	}
	switch ty {
	case "long", "ulong", "int", "uint", "short", "ushort", "byte", "sbyte", "float", "double", "char":
		return 0
	}
	return nil
}
func (m *memoryReader) value(ty string, depth int) any {
	m.operations++
	if depth > 64 || m.operations > 8000000 {
		m.fail("memorypack-complexity")
		return nil
	}
	if strings.HasSuffix(ty, "[]") {
		n := int(m.i32())
		if n == -1 {
			return nil
		}
		if n < 0 || n > 1000000 || m.items+n > 2000000 {
			m.fail("memorypack-array-limit")
			return nil
		}
		m.items += n
		values := make([]any, n)
		for i := range values {
			if m.err != nil {
				break
			}
			values[i] = m.value(strings.TrimSuffix(ty, "[]"), depth+1)
		}
		return values
	}
	switch ty {
	case "string":
		n := int(m.i32())
		if n == -1 {
			return nil
		}
		if n == 0 {
			return ""
		}
		if n < -1 {
			n = ^n
			expected := int(m.i32())
			if n > 16<<20 || expected < 0 || expected > 16<<20 {
				m.fail("memorypack-string-limit")
				return nil
			}
			s := m.text(n)
			if len(utf16.Encode([]rune(s))) != expected {
				m.fail("memorypack-string-length")
			}
			return s
		}
		if n > 8<<20 {
			m.fail("memorypack-string-limit")
			return nil
		}
		return m.utf16(n)
	case "bool":
		n := m.u8()
		if n > 1 {
			m.fail("memorypack-boolean")
		}
		return n == 1
	case "sbyte":
		return int8(m.u8())
	case "byte":
		return m.u8()
	case "short":
		return int16(m.u16())
	case "ushort", "char":
		return m.u16()
	case "int":
		return m.i32()
	case "uint":
		return m.u32()
	case "long":
		return int64(m.u64())
	case "ulong":
		return m.u64()
	case "float":
		v := math.Float32frombits(m.u32())
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			m.fail("memorypack-number")
		}
		return v
	case "double":
		v := math.Float64frombits(m.u64())
		if math.IsNaN(v) || math.IsInf(v, 0) {
			m.fail("memorypack-number")
		}
		return v
	default:
		if m.enums[ty] {
			return m.i32()
		}
		if _, has := m.schema.Classes[ty]; has {
			return m.object(ty, depth+1)
		}
		m.fail("memorypack-unknown-field-type")
		return nil
	}
}
func (m *memoryReader) object(name string, depth int) any {
	spec, ok := m.schema.Classes[name]
	if !ok {
		m.fail("memorypack-schema-missing")
		return nil
	}
	count := int(m.u8())
	if count == 255 {
		return nil
	}
	if count > len(spec.Fields) && spec.Gen != "VersionTolerant" {
		m.fail("memorypack-field-count")
		return nil
	}
	out := map[string]any{}
	if spec.Gen == "Object" {
		for _, f := range spec.Fields[:count] {
			out[f[0]] = m.value(f[1], depth+1)
		}
		return out
	}
	if spec.Gen != "VersionTolerant" {
		m.fail("memorypack-layout")
		return nil
	}
	sizes := make([]int, count)
	for i := range sizes {
		sizes[i] = m.size()
	}
	for i, size := range sizes {
		if m.err != nil {
			break
		}
		if size == 0 {
			if i < len(spec.Fields) {
				f := spec.Fields[i]
				out[f[0]] = m.defaultValue(f[1])
			}
			continue
		}
		if size > len(m.b)-m.p {
			m.fail("memorypack-member-boundary")
			break
		}
		end := m.p + size
		if i < len(spec.Fields) {
			f := spec.Fields[i]
			out[f[0]] = m.value(f[1], depth+1)
		}
		if m.p > end {
			field := "<unknown>"
			if i < len(spec.Fields) {
				field = spec.Fields[i][0] + ":" + spec.Fields[i][1]
			}
			start := end - size
			payload := m.b[start:m.p]
			if len(payload) > 32 {
				payload = payload[:32]
			}
			m.fail(fmt.Sprintf("memorypack-member-consumption:%s.%s:size=%d:consumed=%d:payload=%x", name, field, size, m.p-start, payload))
			break
		}
		// Version tolerant members may carry bytes introduced by a newer
		// serializer. Keep the declared member boundary before reading the
		// next member, while still rejecting reads past that boundary.
		m.p = end
	}
	return out
}
func DecodeMemoryPack(b []byte, name string, s *Schema) ([]byte, int, error) {
	m := &memoryReader{reader: read(b), schema: s, enums: map[string]bool{}}
	for _, e := range s.Enums {
		m.enums[e] = true
	}
	value := m.object(name, 0)
	if m.err != nil {
		return nil, 0, m.err
	}
	if m.p != len(b) {
		return nil, 0, fmt.Errorf("master-memorypack-trailing")
	}
	doc, ok := value.(map[string]any)
	if !ok {
		return nil, 0, fmt.Errorf("master-memorypack-root")
	}
	items, ok := doc["items"].([]any)
	if !ok {
		return nil, 0, fmt.Errorf("master-memorypack-items")
	}
	for _, row := range items {
		if _, ok := row.(map[string]any); !ok {
			return nil, 0, fmt.Errorf("master-memorypack-null-row")
		}
	}
	encoded, err := json.Marshal(doc)
	return encoded, len(items), err
}
func LegacyCount(b []byte) (int, error) {
	get32 := func(p int) (uint32, bool) {
		if p < 0 || p > len(b)-4 {
			return 0, false
		}
		return binary.LittleEndian.Uint32(b[p:]), true
	}
	get16 := func(p int) (uint16, bool) {
		if p < 0 || p > len(b)-2 {
			return 0, false
		}
		return binary.LittleEndian.Uint16(b[p:]), true
	}
	root, ok := get32(0)
	if !ok || root > uint32(len(b)) {
		return 0, fmt.Errorf("master-flatbuffers-root")
	}
	back, ok := get32(int(root))
	if !ok {
		return 0, fmt.Errorf("master-flatbuffers-vtable")
	}
	vtable := int(root) - int(int32(back))
	sz, ok := get16(vtable)
	objSize, ok2 := get16(vtable + 2)
	member, ok3 := get16(vtable + 4)
	if !ok || !ok2 || !ok3 || sz != 6 || objSize < 8 || member < 4 || int(member)+4 > int(objSize) || int(root)+int(objSize) > len(b) {
		return 0, fmt.Errorf("master-flatbuffers-layout")
	}
	pointer := int(root) + int(member)
	delta, ok := get32(pointer)
	if !ok || uint64(pointer)+uint64(delta) > uint64(len(b)) {
		return 0, fmt.Errorf("master-flatbuffers-vector")
	}
	vec := pointer + int(delta)
	count, ok := get32(vec)
	if !ok || count > 1000000 || uint64(vec)+4+uint64(count)*4 > uint64(len(b)) {
		return 0, fmt.Errorf("master-flatbuffers-count")
	}
	for i := 0; i < int(count); i++ {
		p := vec + 4 + i*4
		offset, _ := get32(p)
		row := uint64(p) + uint64(offset)
		if row+4 > uint64(len(b)) {
			return 0, fmt.Errorf("master-flatbuffers-row")
		}
		back, _ := get32(int(row))
		vt := int(row) - int(int32(back))
		vsz, ok := get16(vt)
		osz, ok2 := get16(vt + 2)
		if !ok || !ok2 || vsz < 4 || vsz%2 != 0 || osz < 4 || vt+int(vsz) > len(b) || int(row)+int(osz) > len(b) {
			return 0, fmt.Errorf("master-flatbuffers-row-layout")
		}
	}
	return int(count), nil
}

type DecodedTable struct {
	Bytes     []byte
	Rows      int
	Format    string
	Extension string
}

func DecodeTable(raw []byte, name string, s *Schema) (DecodedTable, error) {
	var out DecodedTable
	outer, err := outerPayload(raw)
	if err != nil {
		return out, err
	}
	if _, has := s.Classes[name+"List"]; !has {
		rows, err := LegacyCount(outer)
		if err != nil {
			return out, err
		}
		if rows == 0 {
			return DecodedTable{[]byte(`{"items":[]}`), 0, "flatbuffers-empty", ".json"}, nil
		}
		return DecodedTable{outer, rows, "flatbuffers-retained", ".bin"}, nil
	}
	inner, err := aesLayer(outer, innerPassword)
	if err != nil {
		return out, err
	}
	b, err := limited(brotli.NewReader(bytes.NewReader(inner)), maxPayload)
	if err != nil {
		return out, err
	}
	encoded, rows, err := DecodeMemoryPack(b, name+"List", s)
	if err != nil {
		return out, err
	}
	return DecodedTable{encoded, rows, "memorypack", ".json"}, nil
}
