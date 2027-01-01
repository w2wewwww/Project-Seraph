package web

import _ "embed"

// Panel is the existing local administration UI, embedded for a single-binary
// Android deployment. Its relative API paths are supplied by adminbridge.
//
//go:embed server-admin.html
var Panel []byte

// SavePanel embeds the phone-local save editor. It shares the administration
// origin and uses authenticated save-editor routes supplied by adminbridge.
//
//go:embed save-admin.html
var SavePanel []byte
