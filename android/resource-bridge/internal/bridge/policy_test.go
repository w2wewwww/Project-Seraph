package bridge

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
)

const unityPath = "ba687a6539ab3b57da129f293979ba2f/cdc9ad78f8f104a6ae0355ae437bdac2/__data"
const soundPath = "0A1868E455ABD406998534142D3DF625"

func TestPayloadAllowlist(t *testing.T) {
	for _, tt := range []struct {
		kind Kind
		path string
		want bool
	}{
		{UnityBundle, unityPath, true},
		{Sound, soundPath, true},
		{UnityBundle, strings.Replace(unityPath, "__data", "__info", 1), false},
		{UnityBundle, "../" + unityPath, false},
		{UnityBundle, "/" + unityPath, false},
		{UnityBundle, strings.ReplaceAll(unityPath, "/", "\\"), false},
		{UnityBundle, strings.Replace(unityPath, "ba687a", "BA687A", 1), false},
		{UnityBundle, strings.Replace(unityPath, "/", "//", 1), false},
		{UnityBundle, unityPath + "/../_bcdb0_", false},
		{Sound, "_bcdb0_", false},
		{Sound, strings.ToLower(soundPath), false},
		{Sound, "%2e%2e%2f" + soundPath, false},
		{Sound, soundPath + "\x00", false},
		{Sound, "Shared/" + soundPath, false},
		{Kind(3), soundPath, false},
	} {
		if got := ValidatePath(tt.kind, tt.path) == nil; got != tt.want {
			t.Errorf("kind=%d path=%q allowed=%v want=%v", tt.kind, tt.path, got, tt.want)
		}
	}
}

func TestPayloadSignatures(t *testing.T) {
	for _, tt := range []struct {
		kind Kind
		head string
		want bool
	}{
		{UnityBundle, "UnityFS\x00more", true},
		{UnityBundle, "SQLite format 3\x00", false},
		{UnityBundle, "UnityFS", false},
		{Sound, "@UTFdata", true},
		{Sound, "AFS2data", true},
		{Sound, "RIFFdata", false},
		{Kind(3), "@UTF", false},
	} {
		if got := HasPayloadSignature(tt.kind, []byte(tt.head)); got != tt.want {
			t.Errorf("kind=%d header=%q allowed=%v want=%v", tt.kind, tt.head, got, tt.want)
		}
	}
}

func TestWireBoundsAndReservedFields(t *testing.T) {
	r := Request{Kind: UnityBundle, ID: 0x10203040, Path: unityPath}
	valid, err := EncodeRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := DecodeRequest(valid); err != nil || got != r {
		t.Fatalf("roundtrip=%+v err=%v", got, err)
	}
	mutations := [][]byte{nil, valid[:15], append(bytes.Clone(valid), 0)}
	for _, offset := range []int{0, 4, 8, 10} {
		buf := bytes.Clone(valid)
		buf[offset] ^= 0xff
		mutations = append(mutations, buf)
	}
	for _, buf := range mutations {
		if _, err := DecodeRequest(buf); err == nil {
			t.Errorf("accepted malformed request %x", buf)
		}
	}
	if _, err := EncodeRequest(Request{Path: strings.Repeat("x", MaxPathLen+1)}); err == nil {
		t.Error("accepted oversized outgoing path")
	}

	response := Response{Status: OK, Kind: Sound, ID: r.ID, Size: 1234, ModifiedNS: 1795915667000000000}
	buf := EncodeResponse(response)
	if got, err := DecodeResponse(buf); err != nil || got != response {
		t.Fatalf("response roundtrip=%+v err=%v", got, err)
	}
	binary.LittleEndian.PutUint16(buf[4:6], uint16(Unauthorized))
	if _, err := DecodeResponse(buf); err == nil {
		t.Error("accepted error response with file metadata")
	}

	buf = EncodeResponse(Response{Status: NotFound, Kind: Sound, ID: r.ID})
	buf[12] = 1
	if _, err := DecodeResponse(buf); err == nil {
		t.Error("accepted reserved response flags")
	}
}
