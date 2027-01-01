package mastersync

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"hash/crc32"

	"github.com/ulikunitz/xz/lzma"
)

// UnityFS, raw LZ4 and serialized TextAsset layouts are based on UnityPy's
// MIT-licensed format definitions. No Unity provider or native code is invoked.
func lz4Block(b []byte, expected int) ([]byte, error) {
	r := read(b)
	out := make([]byte, 0, expected)
	length := func(n int) int {
		if n == 15 {
			for r.err == nil {
				v := int(r.u8())
				n += v
				if n > expected {
					r.fail("lz4-size")
					break
				}
				if v != 255 {
					break
				}
			}
		}
		return n
	}
	terminal := false
	for r.p < len(b) && r.err == nil {
		token := r.u8()
		n := length(int(token >> 4))
		if n > expected-len(out) {
			return nil, fmt.Errorf("master-lz4-literal-size")
		}
		out = append(out, r.take(n)...)
		if r.p == len(b) {
			terminal = true
			break
		}
		offset := int(r.u16())
		if offset == 0 || offset > len(out) {
			return nil, fmt.Errorf("master-lz4-offset")
		}
		n = length(int(token&15)) + 4
		if n > expected-len(out) {
			return nil, fmt.Errorf("master-lz4-match-size")
		}
		for i := 0; i < n; i++ {
			out = append(out, out[len(out)-offset])
		}
	}
	if r.err != nil {
		return nil, r.err
	}
	if !terminal || len(out) != expected {
		return nil, fmt.Errorf("master-lz4-stream-size")
	}
	return out, nil
}
func decompress(b []byte, expected, codec, cap int) ([]byte, error) {
	if expected < 0 || expected > cap || len(b) == 0 || len(b) > 64<<20 {
		return nil, fmt.Errorf("master-codec-boundary")
	}
	switch codec {
	case 0:
		if len(b) != expected {
			return nil, fmt.Errorf("master-uncompressed-size")
		}
		return b, nil
	case 2, 3:
		return lz4Block(b, expected)
	case 1:
		if len(b) < 6 || b[0] >= 225 || binary.LittleEndian.Uint32(b[1:]) > 32<<20 {
			return nil, fmt.Errorf("master-lzma-properties")
		}
		header := make([]byte, 13)
		copy(header, b[:5])
		binary.LittleEndian.PutUint64(header[5:], uint64(expected))
		input := bytes.NewReader(append(header, b[5:]...))
		decoder, err := lzma.NewReader(input)
		if err != nil {
			return nil, err
		}
		out, err := limited(decoder, int64(expected))
		if err != nil {
			return nil, err
		}
		if len(out) != expected {
			return nil, fmt.Errorf("master-lzma-size")
		}
		return out, nil
	default:
		return nil, fmt.Errorf("master-bundle-codec-unsupported")
	}
}

type bundleNode struct {
	offset, size uint64
	flags        uint32
}

func BundleTextAssets(data []byte, expectedCRC uint32) (map[string][]byte, error) {
	if len(data) < 48 || len(data) > 64<<20 {
		return nil, fmt.Errorf("master-bundle-size")
	}
	r := read(data)
	r.order = binary.BigEndian
	if r.zeroString(16) != "UnityFS" {
		return nil, fmt.Errorf("master-unityfs-magic")
	}
	version := r.u32()
	if version < 6 || version > 8 {
		return nil, fmt.Errorf("master-unityfs-format")
	}
	r.zeroString(64)
	r.zeroString(64)
	size := r.u64()
	compressed, uncompressed, flags := int(r.u32()), int(r.u32()), r.u32()
	if r.err != nil {
		return nil, r.err
	}
	if size != uint64(len(data)) || flags&^uint32(0x3ff) != 0 || flags&0x40 == 0 || compressed <= 0 || compressed > 4<<20 || uncompressed < 24 || uncompressed > 4<<20 {
		return nil, fmt.Errorf("master-unityfs-header")
	}
	if version >= 7 {
		r.align(16)
	}
	headerEnd := r.p
	infoAt := headerEnd
	if flags&0x80 != 0 {
		infoAt = len(data) - compressed
	}
	if infoAt < headerEnd || infoAt > len(data)-compressed {
		return nil, fmt.Errorf("master-bundle-info-offset")
	}
	info, err := decompress(data[infoAt:infoAt+compressed], uncompressed, int(flags&63), 4<<20)
	if err != nil {
		return nil, err
	}
	meta := read(info)
	meta.order = binary.BigEndian
	meta.take(16)
	count := int(meta.i32())
	if count <= 0 || count > 4096 {
		return nil, fmt.Errorf("master-bundle-block-count")
	}
	type block struct{ u, c, codec int }
	blocks := make([]block, count)
	total, compressedTotal := 0, 0
	for i := range blocks {
		u, c, fl := int(meta.u32()), int(meta.u32()), meta.u16()
		if u <= 0 || u > 8<<20 || c <= 0 || c > 8<<20 || fl&^uint16(0x7f) != 0 {
			return nil, fmt.Errorf("master-bundle-block-boundary")
		}
		total += u
		compressedTotal += c
		if total > 256<<20 || compressedTotal > len(data) {
			return nil, fmt.Errorf("master-bundle-total-size")
		}
		blocks[i] = block{u, c, int(fl & 63)}
	}
	nodesCount := int(meta.i32())
	if nodesCount < 1 || nodesCount > 4096 {
		return nil, fmt.Errorf("master-bundle-directory-count")
	}
	nodes := make([]bundleNode, nodesCount)
	for i := range nodes {
		off, n, fl := meta.u64(), meta.u64(), meta.u32()
		meta.zeroString(512)
		if off > uint64(total) || n > uint64(total)-off {
			return nil, fmt.Errorf("master-bundle-node-boundary")
		}
		nodes[i] = bundleNode{off, n, fl}
	}
	if meta.err != nil {
		return nil, meta.err
	}
	if meta.p != len(info) {
		return nil, fmt.Errorf("master-bundle-info-trailing")
	}
	r.p = headerEnd
	if flags&0x80 == 0 {
		r.p = infoAt + compressed
	}
	if flags&0x200 != 0 {
		r.align(16)
	}
	payloadEnd := len(data)
	if flags&0x80 != 0 {
		payloadEnd = infoAt
	}
	if r.err != nil || compressedTotal != payloadEnd-r.p {
		return nil, fmt.Errorf("master-bundle-data-coverage")
	}
	decoded := make([]byte, 0, total)
	for _, block := range blocks {
		b := r.take(block.c)
		if r.err != nil {
			return nil, r.err
		}
		out, err := decompress(b, block.u, block.codec, 8<<20)
		if err != nil {
			return nil, err
		}
		decoded = append(decoded, out...)
	}
	if len(decoded) != total || r.p != payloadEnd || crc32.ChecksumIEEE(decoded) != expectedCRC {
		return nil, fmt.Errorf("master-bundle-crc-or-coverage")
	}
	result := map[string][]byte{}
	for _, node := range nodes {
		if node.flags&4 == 0 {
			continue
		}
		assets, err := serializedTexts(decoded[node.offset : node.offset+node.size])
		if err != nil {
			return nil, err
		}
		for name, b := range assets {
			if _, has := result[name]; has {
				return nil, fmt.Errorf("master-textasset-duplicate")
			}
			result[name] = b
		}
	}
	return result, nil
}
func serializedTexts(data []byte) (map[string][]byte, error) {
	if len(data) < 20 {
		return nil, fmt.Errorf("master-serialized-header")
	}
	header := read(data)
	header.order = binary.BigEndian
	metadataSize, size, version, offset := uint64(header.u32()), uint64(header.u32()), header.u32(), uint64(header.u32())
	endian := header.u8()
	header.take(3)
	if version < 17 || version > 22 || endian > 1 {
		return nil, fmt.Errorf("master-serialized-format-unsupported")
	}
	if version >= 22 {
		metadataSize = uint64(header.u32())
		size = header.u64()
		offset = header.u64()
		header.u64()
	}
	if header.err != nil || size != uint64(len(data)) || offset > size || metadataSize > offset || metadataSize > 32<<20 {
		return nil, fmt.Errorf("master-serialized-boundary")
	}
	r := read(data[:offset])
	r.p = header.p
	if endian != 0 {
		r.order = binary.BigEndian
	}
	r.zeroString(64)
	r.i32()
	tree := r.u8()
	if tree > 1 {
		return nil, fmt.Errorf("master-serialized-tree")
	}
	count := int(r.i32())
	if count <= 0 || count > 4096 {
		return nil, fmt.Errorf("master-serialized-type-count")
	}
	types := make([]int32, count)
	for i := range types {
		class := r.i32()
		types[i] = class
		r.u8()
		r.u16()
		if class == 114 {
			r.take(16)
		}
		r.take(16)
		if tree != 0 {
			nodes, stringsSize := int(r.i32()), int(r.i32())
			stride := 24
			if version >= 19 {
				stride = 32
			}
			if nodes < 0 || nodes > 250000 || stringsSize < 0 || stringsSize > 16<<20 {
				return nil, fmt.Errorf("master-serialized-type-tree-boundary")
			}
			r.take(nodes * stride)
			r.take(stringsSize)
			if version >= 21 {
				n := int(r.i32())
				if n < 0 || n > 250000 {
					return nil, fmt.Errorf("master-serialized-type-dependencies")
				}
				r.take(n * 4)
			}
		}
	}
	objects := int(r.i32())
	if objects < 1 || objects > 250000 {
		return nil, fmt.Errorf("master-serialized-object-count")
	}
	texts := map[string][]byte{}
	ids := map[uint64]bool{}
	for i := 0; i < objects; i++ {
		r.align(4)
		id := r.u64()
		if ids[id] {
			return nil, fmt.Errorf("master-serialized-object-id-duplicate")
		}
		ids[id] = true
		start := uint64(r.u32())
		if version >= 22 {
			r.p -= 4
			start = r.u64()
		}
		n := uint64(r.u32())
		typeID := int(r.i32())
		if r.err != nil {
			return nil, r.err
		}
		if typeID < 0 || typeID >= len(types) || start > size-offset || n > size-offset-start {
			return nil, fmt.Errorf("master-serialized-object-boundary")
		}
		if types[typeID] != 49 {
			continue
		}
		object := read(data[offset+start : offset+start+n])
		object.order = r.order
		nameLen := int(object.i32())
		if nameLen < 0 || nameLen > 1024 {
			return nil, fmt.Errorf("master-textasset-name-size")
		}
		name := object.text(nameLen)
		object.align(4)
		scriptLen := int(object.i32())
		if scriptLen < 0 || scriptLen > maxPayload {
			return nil, fmt.Errorf("master-textasset-script-size")
		}
		script := object.take(scriptLen)
		object.align(4)
		if object.err != nil {
			return nil, object.err
		}
		if object.p != len(object.b) {
			return nil, fmt.Errorf("master-textasset-layout-unsupported")
		}
		if !tablePattern.MatchString(name) {
			continue
		}
		if _, has := texts[name]; has {
			return nil, fmt.Errorf("master-textasset-name-duplicate")
		}
		texts[name] = script
	}
	if r.err != nil {
		return nil, r.err
	}
	return texts, nil
}
