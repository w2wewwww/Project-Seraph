package mastersync

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
)

// IL2CPP 29/31 metadata structures and attribute encoding follow Il2CppDumper
// (MIT, Perfare). Registration addresses and table schemas come from this input.
type Class struct {
	Gen    string      `json:"gen"`
	Fields [][2]string `json:"fields"`
}
type Schema struct {
	Classes map[string]Class `json:"classes"`
	Enums   []string         `json:"enums"`
}
type metaType struct {
	name, namespace                             string
	byval, element, fields, methods, properties int
	fieldCount, methodCount, propertyCount      int
	flags, bits, token                          uint32
}
type nativeType struct {
	data uint64
	bits uint32
}
type metadata struct {
	b        []byte
	parts    [31][]byte
	defs     []metaType
	images   [][]byte
	types    []nativeType
	imageFor []int
	attrs    []map[uint32][]byte
}
type elfImage struct {
	b     []byte
	loads []*elf.Prog
	file  *elf.File
}

func (e *elfImage) offset(address uint64, n int) (int, error) {
	for _, p := range e.loads {
		if address >= p.Vaddr && address-p.Vaddr <= p.Filesz && uint64(n) <= p.Filesz-(address-p.Vaddr) {
			off := p.Off + address - p.Vaddr
			if off+uint64(n) <= uint64(len(e.b)) {
				return int(off), nil
			}
		}
	}
	return 0, fmt.Errorf("master-native-pointer-boundary")
}
func (e *elfImage) ptr(address uint64) (uint64, error) {
	off, err := e.offset(address, 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(e.b[off:]), nil
}
func openImage(b []byte) (*elfImage, error) {
	f, err := elf.NewFile(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if f.Class != elf.ELFCLASS64 || f.Machine != elf.EM_AARCH64 || f.Data != elf.ELFDATA2LSB {
		return nil, fmt.Errorf("master-native-arm64-required")
	}
	e := &elfImage{b: append([]byte(nil), b...), file: f}
	for _, p := range f.Progs {
		if p.Type == elf.PT_LOAD {
			e.loads = append(e.loads, p)
		}
	}
	for _, s := range f.Sections {
		if s.Type != elf.SHT_RELA {
			continue
		}
		rel, err := s.Data()
		if err != nil {
			return nil, err
		}
		if len(rel)%24 != 0 {
			return nil, fmt.Errorf("master-native-relocations")
		}
		for i := 0; i < len(rel); i += 24 {
			addr := binary.LittleEndian.Uint64(rel[i:])
			kind := uint32(binary.LittleEndian.Uint64(rel[i+8:]))
			if kind != 1027 {
				continue
			}
			off, err := e.offset(addr, 8)
			if err != nil {
				return nil, err
			}
			binary.LittleEndian.PutUint64(e.b[off:], binary.LittleEndian.Uint64(rel[i+16:]))
		}
	}
	return e, nil
}
func metadataFrom(b []byte) (*metadata, error) {
	if len(b) < 256 || binary.LittleEndian.Uint32(b) != 0xfab11baf {
		return nil, fmt.Errorf("master-metadata-magic")
	}
	version := binary.LittleEndian.Uint32(b[4:])
	if version != 29 && version != 31 {
		return nil, fmt.Errorf("master-metadata-format-unsupported:%d", version)
	}
	m := &metadata{b: b}
	for i := range m.parts {
		off := binary.LittleEndian.Uint32(b[8+i*8:])
		size := binary.LittleEndian.Uint32(b[12+i*8:])
		if uint64(off)+uint64(size) > uint64(len(b)) {
			return nil, fmt.Errorf("master-metadata-section-boundary")
		}
		m.parts[i] = b[off : off+size]
	}
	if len(m.parts[19])%88 != 0 || len(m.parts[20])%40 != 0 || len(m.parts[11])%12 != 0 || len(m.parts[25])%8 != 0 {
		return nil, fmt.Errorf("master-metadata-record-layout")
	}
	for p := 0; p < len(m.parts[19]); p += 88 {
		r := read(m.parts[19][p : p+88])
		name, ns := r.u32(), r.u32()
		d := metaType{name: m.str(name), namespace: m.str(ns), byval: int(r.i32())}
		r.i32()
		r.i32()
		d.element = int(r.i32())
		r.i32()
		d.flags = r.u32()
		d.fields = int(r.i32())
		d.methods = int(r.i32())
		r.i32()
		d.properties = int(r.i32())
		r.take(16)
		d.methodCount = int(r.u16())
		d.propertyCount = int(r.u16())
		d.fieldCount = int(r.u16())
		r.take(10)
		d.bits = r.u32()
		d.token = r.u32()
		if r.err != nil || d.name == "" {
			return nil, fmt.Errorf("master-metadata-type-record")
		}
		m.defs = append(m.defs, d)
	}
	if len(m.defs) == 0 || len(m.defs) > 250000 {
		return nil, fmt.Errorf("master-metadata-type-count")
	}
	m.imageFor = make([]int, len(m.defs))
	for i := range m.imageFor {
		m.imageFor[i] = -1
	}
	for p := 0; p < len(m.parts[20]); p += 40 {
		image := m.parts[20][p : p+40]
		start := int(int32(binary.LittleEndian.Uint32(image[8:])))
		count := int(binary.LittleEndian.Uint32(image[12:]))
		aStart := int(int32(binary.LittleEndian.Uint32(image[32:])))
		aCount := int(binary.LittleEndian.Uint32(image[36:]))
		if start < 0 || count < 0 || start > len(m.defs)-count || aStart < 0 || aCount < 0 || aStart > len(m.parts[25])/8-aCount {
			return nil, fmt.Errorf("master-metadata-image-boundary")
		}
		index := len(m.images)
		m.images = append(m.images, image)
		for i := start; i < start+count; i++ {
			if m.imageFor[i] != -1 {
				return nil, fmt.Errorf("master-metadata-image-overlap")
			}
			m.imageFor[i] = index
		}
		attributes := map[uint32][]byte{}
		for i := aStart; i < aStart+aCount; i++ {
			row := m.parts[25][i*8:]
			token := binary.LittleEndian.Uint32(row)
			off := int(binary.LittleEndian.Uint32(row[4:]))
			end := len(m.parts[24])
			if i+1 < len(m.parts[25])/8 {
				end = int(binary.LittleEndian.Uint32(m.parts[25][(i+1)*8+4:]))
			}
			if off < 0 || end < off || end > len(m.parts[24]) {
				return nil, fmt.Errorf("master-attribute-range")
			}
			attributes[token] = m.parts[24][off:end]
		}
		m.attrs = append(m.attrs, attributes)
	}
	return m, nil
}
func (m *metadata) str(index uint32) string {
	s := m.parts[2]
	if uint64(index) >= uint64(len(s)) {
		return ""
	}
	end := bytes.IndexByte(s[index:], 0)
	if end < 0 || end > 16384 {
		return ""
	}
	return string(s[index : int(index)+end])
}
func (m *metadata) registration(e *elfImage) error {
	needle := make([]byte, 8)
	binary.LittleEndian.PutUint64(needle, uint64(len(m.defs)))
	found := 0
	for pos := 0; pos < len(e.b); {
		at := bytes.Index(e.b[pos:], needle)
		if at < 0 {
			break
		}
		p := pos + at
		pos = p + 8
		if p < 80 || p+24 > len(e.b) || binary.LittleEndian.Uint64(e.b[p+16:]) != uint64(len(m.defs)) {
			continue
		}
		base := p - 80
		count := binary.LittleEndian.Uint64(e.b[base+48:])
		ptr := binary.LittleEndian.Uint64(e.b[base+56:])
		if count < uint64(len(m.defs)) || count > 2000000 {
			continue
		}
		off, err := e.offset(ptr, int(count)*8)
		if err != nil {
			continue
		}
		types := make([]nativeType, count)
		valid := true
		for i := range types {
			address := binary.LittleEndian.Uint64(e.b[off+i*8:])
			p, err := e.offset(address, 12)
			if err != nil {
				valid = false
				break
			}
			types[i] = nativeType{binary.LittleEndian.Uint64(e.b[p:]), binary.LittleEndian.Uint32(e.b[p+8:])}
		}
		if valid {
			for i, d := range m.defs {
				if d.byval < 0 || d.byval >= len(types) {
					valid = false
					break
				}
				t := types[d.byval]
				kind := (t.bits >> 16) & 255
				primitive := d.namespace == "System" && ((kind >= 1 && kind <= 14) || kind == 0x16 || kind == 0x18 || kind == 0x19 || kind == 0x1c)
				if (kind != 0x11 && kind != 0x12 && !primitive) || t.data != uint64(i) {
					valid = false
					break
				}
			}
		}
		if valid {
			m.types = types
			found++
		}
	}
	if found != 1 {
		return fmt.Errorf("master-native-registration-ambiguous:%d", found)
	}
	return nil
}
func (m *metadata) typeName(e *elfImage, t nativeType, depth int) (string, error) {
	if depth > 32 {
		return "", fmt.Errorf("master-schema-type-depth")
	}
	kind := (t.bits >> 16) & 255
	primitives := map[uint32]string{2: "bool", 3: "char", 4: "sbyte", 5: "byte", 6: "short", 7: "ushort", 8: "int", 9: "uint", 10: "long", 11: "ulong", 12: "float", 13: "double", 14: "string"}
	if s, ok := primitives[kind]; ok {
		return s, nil
	}
	if kind == 0x11 || kind == 0x12 {
		if t.data >= uint64(len(m.defs)) {
			return "", fmt.Errorf("master-schema-class-index")
		}
		d := m.defs[t.data]
		if d.namespace != "FlatbufferNative" {
			return "", fmt.Errorf("master-schema-external-field:%s", d.namespace)
		}
		return d.name, nil
	}
	if kind == 0x1d {
		off, err := e.offset(t.data, 12)
		if err != nil {
			return "", err
		}
		next := nativeType{binary.LittleEndian.Uint64(e.b[off:]), binary.LittleEndian.Uint32(e.b[off+8:])}
		s, err := m.typeName(e, next, depth+1)
		return s + "[]", err
	}
	return "", fmt.Errorf("master-schema-type-unsupported:%x", kind)
}
func (m *metadata) attributeType(r *reader) byte {
	kind := r.u8()
	if kind == 0x55 {
		idx := int(r.compressedInt())
		if idx < 0 || idx >= len(m.types) {
			r.fail("attribute-enum-index")
			return 0
		}
		t := m.types[idx]
		if t.data >= uint64(len(m.defs)) {
			r.fail("attribute-enum-class")
			return 0
		}
		d := m.defs[t.data]
		if d.bits&2 == 0 || d.element < 0 || d.element >= len(m.types) {
			r.fail("attribute-enum-underlying")
			return 0
		}
		kind = byte(m.types[d.element].bits >> 16)
	}
	return kind
}
func (m *metadata) constant(r *reader, kind byte, depth int) any {
	if depth > 16 {
		r.fail("attribute-depth")
		return nil
	}
	switch kind {
	case 2, 4, 5:
		return int64(r.u8())
	case 3, 6, 7:
		return int64(r.u16())
	case 8:
		return int64(r.compressedInt())
	case 9:
		return int64(r.compressed())
	case 10, 11:
		return r.u64()
	case 12:
		return r.u32()
	case 13:
		return r.u64()
	case 14:
		n := int(r.compressedInt())
		if n == -1 {
			return nil
		}
		if n < 0 || n > 16384 {
			r.fail("attribute-string-size")
			return nil
		}
		return r.text(n)
	case 0xff:
		return r.compressedInt()
	case 0x1d:
		n := int(r.compressedInt())
		if n == -1 {
			return nil
		}
		if n < 0 || n > 4096 {
			r.fail("attribute-array-size")
			return nil
		}
		k := m.attributeType(r)
		different := r.u8()
		if different > 1 {
			r.fail("attribute-array-layout")
		}
		for i := 0; i < n && r.err == nil; i++ {
			next := k
			if different == 1 {
				next = m.attributeType(r)
			}
			m.constant(r, next, depth+1)
		}
		return nil
	default:
		r.fail("attribute-value-type")
		return nil
	}
}
func (m *metadata) attributes(d metaType, token uint32, version uint32) (map[string]any, error) {
	image := m.imageFor[d.byvalDefinition(m)]
	if image < 0 {
		return nil, fmt.Errorf("master-schema-image-missing")
	}
	b, ok := m.attrs[image][token]
	result := map[string]any{}
	if !ok {
		return result, nil
	}
	r := read(b)
	count := int(r.compressed())
	if count > 128 {
		return nil, fmt.Errorf("master-attribute-count")
	}
	ctors := make([]int, count)
	for i := range ctors {
		ctors[i] = int(r.i32())
	}
	stride := 32
	if version == 31 {
		stride = 36
	}
	for _, ctor := range ctors {
		if ctor < 0 || ctor >= len(m.parts[5])/stride {
			return nil, fmt.Errorf("master-attribute-constructor")
		}
		method := m.parts[5][ctor*stride:]
		decl := int(int32(binary.LittleEndian.Uint32(method[4:])))
		if decl < 0 || decl >= len(m.defs) {
			return nil, fmt.Errorf("master-attribute-constructor-class")
		}
		name := m.defs[decl].name
		a, f, p := int(r.compressed()), int(r.compressed()), int(r.compressed())
		if a > 128 || f > 128 || p > 128 {
			return nil, fmt.Errorf("master-attribute-member-count")
		}
		var first any
		for i := 0; i < a && r.err == nil; i++ {
			value := m.constant(r, m.attributeType(r), 0)
			if i == 0 {
				first = value
			}
		}
		for i := 0; i < f+p && r.err == nil; i++ {
			m.constant(r, m.attributeType(r), 0)
			idx := r.compressedInt()
			if idx < 0 {
				r.compressed()
			}
		}
		if name == "MemoryPackableAttribute" || name == "JsonPropertyAttribute" || name == "MemoryPackOrderAttribute" {
			if _, exists := result[name]; exists {
				return nil, fmt.Errorf("master-schema-duplicate-attribute")
			}
			result[name] = first
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	if r.p != len(b) {
		return nil, fmt.Errorf("master-attribute-trailing-bytes")
	}
	return result, nil
}
func (d metaType) byvalDefinition(m *metadata) int { return int(m.types[d.byval].data) }
func SchemaFromProgram(native, meta []byte) (*Schema, error) {
	m, err := metadataFrom(meta)
	if err != nil {
		return nil, err
	}
	e, err := openImage(native)
	if err != nil {
		return nil, err
	}
	if err = m.registration(e); err != nil {
		return nil, err
	}
	version := binary.LittleEndian.Uint32(meta[4:])
	s := &Schema{Classes: map[string]Class{}, Enums: []string{}}
	for _, d := range m.defs {
		if d.namespace != "FlatbufferNative" {
			continue
		}
		if d.bits&2 != 0 {
			idx := d.element
			if idx < 0 || idx >= len(m.types) || byte(m.types[idx].bits>>16) != 8 {
				return nil, fmt.Errorf("master-schema-enum-format")
			}
			s.Enums = append(s.Enums, d.name)
			continue
		}
		attrs, err := m.attributes(d, d.token, version)
		if err != nil {
			return nil, err
		}
		gen, has := attrs["MemoryPackableAttribute"]
		if !has {
			continue
		}
		mode, ok := gen.(int64)
		if !ok || (mode != 0 && mode != 1) {
			return nil, fmt.Errorf("master-schema-generation-unsupported")
		}
		class := Class{Gen: "Object", Fields: [][2]string{}}
		if mode == 1 {
			class.Gen = "VersionTolerant"
		}
		if d.fieldCount > 254 || d.fields < 0 || d.fields > len(m.parts[11])/12-d.fieldCount {
			return nil, fmt.Errorf("master-schema-field-boundary")
		}
		seen := map[string]bool{}
		type schemaField struct {
			name     string
			type_    string
			order    int
			hasOrder bool
		}
		ordered := make([]schemaField, 0, d.fieldCount)
		for i := d.fields; i < d.fields+d.fieldCount; i++ {
			f := m.parts[11][i*12:]
			idx := int(int32(binary.LittleEndian.Uint32(f[4:])))
			if idx < 0 || idx >= len(m.types) {
				return nil, fmt.Errorf("master-schema-field-index")
			}
			t := m.types[idx]
			flags := t.bits & 65535
			if flags&7 != 6 || flags&0x20 == 0 || flags&0x10 != 0 {
				continue
			}
			name := m.str(binary.LittleEndian.Uint32(f))
			if name == "" {
				return nil, fmt.Errorf("master-schema-field-name")
			}
			fa, err := m.attributes(d, binary.LittleEndian.Uint32(f[8:]), version)
			if err != nil {
				return nil, err
			}
			jsonName := strings.ToLower(name[:1]) + name[1:]
			if value, has := fa["JsonPropertyAttribute"]; has {
				var ok bool
				jsonName, ok = value.(string)
				if !ok || jsonName == "" {
					return nil, fmt.Errorf("master-schema-json-property")
				}
			}
			if seen[jsonName] {
				return nil, fmt.Errorf("master-schema-duplicate-field")
			}
			seen[jsonName] = true
			ty, err := m.typeName(e, t, 0)
			if err != nil {
				return nil, err
			}
			field := schemaField{name: jsonName, type_: ty, order: len(ordered)}
			if value, has := fa["MemoryPackOrderAttribute"]; has {
				order, ok := value.(int64)
				if !ok || order < 0 || order > 254 {
					return nil, fmt.Errorf("master-schema-field-order")
				}
				field.order, field.hasOrder = int(order), true
			}
			ordered = append(ordered, field)
		}
		hasOrder := false
		for _, field := range ordered {
			if field.hasOrder {
				hasOrder = true
				break
			}
		}
		if hasOrder {
			seenOrder := map[int]bool{}
			for _, field := range ordered {
				if !field.hasOrder || seenOrder[field.order] {
					return nil, fmt.Errorf("master-schema-field-order")
				}
				seenOrder[field.order] = true
			}
			sort.SliceStable(ordered, func(i, j int) bool { return ordered[i].order < ordered[j].order })
		}
		for _, field := range ordered {
			class.Fields = append(class.Fields, [2]string{field.name, field.type_})
		}
		if _, has := s.Classes[d.name]; has {
			return nil, fmt.Errorf("master-schema-duplicate-class")
		}
		s.Classes[d.name] = class
	}
	if len(s.Classes) == 0 {
		return nil, fmt.Errorf("master-schema-empty")
	}
	return s, nil
}
