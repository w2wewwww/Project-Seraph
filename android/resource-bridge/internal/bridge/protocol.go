package bridge

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	Version          = "0.1.0"
	RequestHeaderLen = 16
	ResponseLen      = 32
	MaxPathLen       = 96
	MaxRequestLen    = RequestHeaderLen + MaxPathLen
	OpenOperation    = 1
)

var wireMagic = [4]byte{'S', 'R', 'B', '1'}

type Kind uint16

const (
	UnityBundle Kind = 1
	Sound       Kind = 2
)

type Status uint16

const (
	OK Status = iota
	InvalidRequest
	Unauthorized
	UnsupportedKind
	NotFound
	InvalidResource
	IOError
	Busy
	Unavailable
)

func (s Status) String() string {
	names := [...]string{"ok", "invalid_request", "unauthorized", "unsupported_kind", "not_found", "invalid_resource", "io_error", "busy", "unavailable"}
	if int(s) >= len(names) {
		return "unknown_status"
	}
	return names[s]
}

type Request struct {
	Kind Kind
	ID   uint32
	Path string
}

type Response struct {
	Status     Status
	Kind       Kind
	ID         uint32
	Size       uint64
	ModifiedNS int64
}

func EncodeRequest(r Request) ([]byte, error) {
	if len(r.Path) == 0 || len(r.Path) > MaxPathLen {
		return nil, errors.New("path length is outside protocol bounds")
	}
	buf := make([]byte, RequestHeaderLen+len(r.Path))
	copy(buf, wireMagic[:])
	binary.LittleEndian.PutUint16(buf[4:6], OpenOperation)
	binary.LittleEndian.PutUint16(buf[6:8], uint16(r.Kind))
	binary.LittleEndian.PutUint16(buf[8:10], uint16(len(r.Path)))
	binary.LittleEndian.PutUint32(buf[12:16], r.ID)
	copy(buf[16:], r.Path)
	return buf, nil
}

func DecodeRequest(buf []byte) (Request, error) {
	var r Request
	if len(buf) < RequestHeaderLen || len(buf) > MaxRequestLen {
		return r, errors.New("invalid request size")
	}
	if string(buf[:4]) != string(wireMagic[:]) {
		return r, errors.New("invalid protocol magic")
	}
	r.Kind = Kind(binary.LittleEndian.Uint16(buf[6:8]))
	r.ID = binary.LittleEndian.Uint32(buf[12:16])
	if binary.LittleEndian.Uint16(buf[4:6]) != OpenOperation || binary.LittleEndian.Uint16(buf[10:12]) != 0 {
		return r, errors.New("unsupported operation or reserved flags")
	}
	pathLen := int(binary.LittleEndian.Uint16(buf[8:10]))
	if pathLen == 0 || pathLen > MaxPathLen || len(buf) != RequestHeaderLen+pathLen {
		return r, errors.New("invalid path framing")
	}
	r.Path = string(buf[16:])
	return r, nil
}

func EncodeResponse(r Response) []byte {
	buf := make([]byte, ResponseLen)
	copy(buf, wireMagic[:])
	binary.LittleEndian.PutUint16(buf[4:6], uint16(r.Status))
	binary.LittleEndian.PutUint16(buf[6:8], uint16(r.Kind))
	binary.LittleEndian.PutUint32(buf[8:12], r.ID)
	binary.LittleEndian.PutUint64(buf[16:24], r.Size)
	binary.LittleEndian.PutUint64(buf[24:32], uint64(r.ModifiedNS))
	return buf
}

func DecodeResponse(buf []byte) (Response, error) {
	var r Response
	if len(buf) != ResponseLen || string(buf[:4]) != string(wireMagic[:]) {
		return r, errors.New("invalid response framing")
	}
	r.Status = Status(binary.LittleEndian.Uint16(buf[4:6]))
	r.Kind = Kind(binary.LittleEndian.Uint16(buf[6:8]))
	r.ID = binary.LittleEndian.Uint32(buf[8:12])
	r.Size = binary.LittleEndian.Uint64(buf[16:24])
	r.ModifiedNS = int64(binary.LittleEndian.Uint64(buf[24:32]))
	if r.Status > Unavailable || binary.LittleEndian.Uint32(buf[12:16]) != 0 {
		return Response{}, errors.New("invalid response status or reserved flags")
	}
	if r.Status != OK && (r.Size != 0 || r.ModifiedNS != 0) {
		return Response{}, fmt.Errorf("error response carries resource metadata")
	}
	return r, nil
}
