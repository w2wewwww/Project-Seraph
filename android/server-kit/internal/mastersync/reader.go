// Package mastersync decodes only public, catalog-selected Master data.
// It does not load native client code or access account/save databases.
package mastersync

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"unicode/utf16"
	"unicode/utf8"
)

const maxPayload = 128 << 20

type reader struct {
	b     []byte
	p     int
	order binary.ByteOrder
	err   error
}

func read(b []byte) *reader { return &reader{b: b, order: binary.LittleEndian} }
func (r *reader) fail(code string) {
	if r.err == nil {
		r.err = fmt.Errorf("master-%s", code)
	}
}
func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b)-r.p {
		r.fail("read-boundary")
		return nil
	}
	b := r.b[r.p : r.p+n]
	r.p += n
	return b
}
func (r *reader) u8() byte {
	b := r.take(1)
	if b == nil {
		return 0
	}
	return b[0]
}
func (r *reader) u16() uint16 {
	b := r.take(2)
	if b == nil {
		return 0
	}
	return r.order.Uint16(b)
}
func (r *reader) u32() uint32 {
	b := r.take(4)
	if b == nil {
		return 0
	}
	return r.order.Uint32(b)
}
func (r *reader) i32() int32 { return int32(r.u32()) }
func (r *reader) u64() uint64 {
	b := r.take(8)
	if b == nil {
		return 0
	}
	return r.order.Uint64(b)
}
func (r *reader) align(n int) { r.take((-r.p) & (n - 1)) }
func (r *reader) zeroString(limit int) string {
	start := r.p
	for i := 0; i <= limit; i++ {
		if r.err != nil {
			break
		}
		v := r.u8()
		if r.err != nil {
			break
		}
		if v == 0 {
			return string(r.b[start : r.p-1])
		}
	}
	r.fail("unterminated-string")
	return ""
}
func (r *reader) compressed() uint32 {
	b := r.u8()
	switch {
	case b < 0x80:
		return uint32(b)
	case b < 0xc0:
		return uint32(b&0x3f)<<8 | uint32(r.u8())
	case b < 0xe0:
		return uint32(b&0x1f)<<24 | uint32(r.u8())<<16 | uint32(r.u8())<<8 | uint32(r.u8())
	case b == 0xf0:
		return r.u32()
	case b == 0xfe:
		return 0xfffffffe
	case b == 0xff:
		return 0xffffffff
	default:
		r.fail("compressed-integer")
		return 0
	}
}
func (r *reader) compressedInt() int32 {
	u := r.compressed()
	if u == 0xffffffff {
		return -2147483648
	}
	return int32(u>>1) ^ -int32(u&1)
}
func (r *reader) text(n int) string {
	b := r.take(n)
	if !utf8.Valid(b) {
		r.fail("utf8")
	}
	return string(b)
}
func (r *reader) utf16(n int) string {
	b := r.take(n * 2)
	if r.err != nil {
		return ""
	}
	u := make([]uint16, n)
	for i := range u {
		u[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	for i := 0; i < n; i++ {
		if u[i] >= 0xd800 && u[i] <= 0xdbff {
			if i+1 >= n || u[i+1] < 0xdc00 || u[i+1] > 0xdfff {
				r.fail("utf16")
				break
			}
			i++
		} else if u[i] >= 0xdc00 && u[i] <= 0xdfff {
			r.fail("utf16")
			break
		}
	}
	return string(utf16.Decode(u))
}
func limited(source io.Reader, cap int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(source, cap+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > cap {
		return nil, fmt.Errorf("master-size-limit")
	}
	return b, nil
}
func plainFile(path string, cap int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > cap {
		return nil, fmt.Errorf("master-input-boundary")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := limited(f, cap)
	if err != nil {
		return nil, err
	}
	after, err := f.Stat()
	if err != nil {
		return nil, err
	}
	current, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, after) || !os.SameFile(info, current) || info.Size() != after.Size() || int64(len(b)) != info.Size() || info.ModTime() != after.ModTime() {
		return nil, fmt.Errorf("master-input-changed")
	}
	return b, nil
}
func atomicJSON(path string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return atomicBytes(path, append(b, '\n'))
}
func atomicBytes(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".master-part-")
	if err != nil {
		return err
	}
	name := f.Name()
	defer os.Remove(name)
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(b)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	// Windows has no directory fsync; phone publication always uses it.
	if err = d.Sync(); err != nil && os.PathSeparator != '\\' {
		return err
	}
	return nil
}
