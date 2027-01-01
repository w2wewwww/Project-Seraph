// Package buildinfo exposes the identity supplied by the backend build.
package buildinfo

import (
	"net/http"
	"runtime"
)

// Version and SourceFingerprint are set by the build's linker flags.
var Version = "dev"
var SourceFingerprint = "unrecorded"

type Identity struct {
	Version           string `json:"version"`
	SourceFingerprint string `json:"sourceFingerprint"`
	GOOS              string `json:"goos"`
	GOARCH            string `json:"goarch"`
	GoVersion         string `json:"goVersion"`
}

func Current() Identity {
	return Identity{Version, SourceFingerprint, runtime.GOOS, runtime.GOARCH, runtime.Version()}
}

// SetHeaders retains the existing health response body and status contract.
func SetHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Lilypad-Version", Version)
	w.Header().Set("X-Lilypad-Source", SourceFingerprint)
}
