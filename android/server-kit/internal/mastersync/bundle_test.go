package mastersync

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"testing"
)

func put(b *bytes.Buffer, order binary.ByteOrder, v any) { _ = binary.Write(b, order, v) }
func aligned(b *bytes.Buffer) {
	for b.Len()%4 != 0 {
		b.WriteByte(0)
	}
}
func syntheticSerialized(tree bool) []byte {
	var object, meta bytes.Buffer
	name := []byte("MasterSynthetic")
	script := []byte{1, 2, 3}
	put(&object, binary.LittleEndian, int32(len(name)))
	object.Write(name)
	aligned(&object)
	put(&object, binary.LittleEndian, int32(len(script)))
	object.Write(script)
	aligned(&object)
	meta.WriteString("0.0.0\x00")
	put(&meta, binary.LittleEndian, int32(13))
	if tree {
		meta.WriteByte(1)
	} else {
		meta.WriteByte(0)
	}
	put(&meta, binary.LittleEndian, int32(1))
	put(&meta, binary.LittleEndian, int32(49))
	meta.WriteByte(0)
	put(&meta, binary.LittleEndian, uint16(0xffff))
	meta.Write(make([]byte, 16))
	if tree {
		put(&meta, binary.LittleEndian, int32(-1))
		put(&meta, binary.LittleEndian, int32(0))
	}
	put(&meta, binary.LittleEndian, int32(1))
	for (20+meta.Len())%4 != 0 {
		meta.WriteByte(0)
	}
	put(&meta, binary.LittleEndian, uint64(1))
	put(&meta, binary.LittleEndian, uint32(0))
	put(&meta, binary.LittleEndian, uint32(object.Len()))
	put(&meta, binary.LittleEndian, int32(0))
	header := make([]byte, 20)
	binary.BigEndian.PutUint32(header, uint32(meta.Len()))
	binary.BigEndian.PutUint32(header[4:], uint32(20+meta.Len()+object.Len()))
	binary.BigEndian.PutUint32(header[8:], 17)
	binary.BigEndian.PutUint32(header[12:], uint32(20+meta.Len()))
	return append(append(header, meta.Bytes()...), object.Bytes()...)
}
func syntheticBundle(payload []byte) []byte {
	var info, header bytes.Buffer
	info.Write(make([]byte, 16))
	put(&info, binary.BigEndian, int32(1))
	put(&info, binary.BigEndian, uint32(len(payload)))
	put(&info, binary.BigEndian, uint32(len(payload)))
	put(&info, binary.BigEndian, uint16(0))
	put(&info, binary.BigEndian, int32(1))
	put(&info, binary.BigEndian, uint64(0))
	put(&info, binary.BigEndian, uint64(len(payload)))
	put(&info, binary.BigEndian, uint32(4))
	info.WriteString("synthetic\x00")
	header.WriteString("UnityFS\x00")
	put(&header, binary.BigEndian, uint32(6))
	header.WriteString("0.0.0\x00")
	header.WriteString("0.0.0\x00")
	sizeAt := header.Len()
	put(&header, binary.BigEndian, uint64(0))
	put(&header, binary.BigEndian, uint32(info.Len()))
	put(&header, binary.BigEndian, uint32(info.Len()))
	put(&header, binary.BigEndian, uint32(0x40))
	b := append(append(header.Bytes(), info.Bytes()...), payload...)
	binary.BigEndian.PutUint64(b[sizeAt:], uint64(len(b)))
	return b
}
func TestUnityBundleTextAssetCRCAndCoverage(t *testing.T) {
	payload := syntheticSerialized(false)
	bundle := syntheticBundle(payload)
	crc := crc32.ChecksumIEEE(payload)
	assets, err := BundleTextAssets(bundle, crc)
	if err != nil || !bytes.Equal(assets["MasterSynthetic"], []byte{1, 2, 3}) {
		t.Fatalf("decode %v %v", assets, err)
	}
	if _, err = BundleTextAssets(bundle, crc^1); err == nil {
		t.Fatal("accepted incorrect catalog CRC")
	}
	for n := 0; n < len(bundle); n++ {
		if _, err = BundleTextAssets(bundle[:n], crc); err == nil {
			t.Fatalf("accepted truncated bundle %d", n)
		}
	}
	if _, err = BundleTextAssets(append(bundle, 0), crc); err == nil {
		t.Fatal("accepted trailing data")
	}
	if _, err = serializedTexts(syntheticSerialized(true)); err == nil {
		t.Fatal("accepted negative type-tree count")
	}
}
func TestLZ4RejectsInvalidOffsetAndSize(t *testing.T) {
	decoded, err := lz4Block([]byte{0x30, 'a', 'b', 'c'}, 3)
	if err != nil || string(decoded) != "abc" {
		t.Fatalf("literal %q %v", decoded, err)
	}
	for _, b := range [][]byte{{0, 0, 0}, {0, 1, 0}, {0x30, 'a', 'b'}, {0xf0, 255}, {0x10, 'a', 1, 0}} {
		if _, err = lz4Block(b, 3); err == nil {
			t.Fatalf("accepted malformed LZ4 %v", b)
		}
	}
}
