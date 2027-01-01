package bridge

import (
	"errors"
	"strings"
)

var ErrPathDenied = errors.New("resource path is outside the immutable payload allowlist")

// ValidatePath admits payload names only. It never accepts a caller-supplied
// source root, catalog, __info, save file, directory, or filesystem path.
func ValidatePath(kind Kind, relative string) error {
	if len(relative) == 0 || len(relative) > MaxPathLen {
		return ErrPathDenied
	}
	switch kind {
	case UnityBundle:
		parts := strings.Split(relative, "/")
		if len(parts) != 3 || !isHex32(parts[0], false) || !isHex32(parts[1], false) || parts[2] != "__data" {
			return ErrPathDenied
		}
	case Sound:
		if !isHex32(relative, true) {
			return ErrPathDenied
		}
	default:
		return ErrPathDenied
	}
	return nil
}

func isHex32(value string, uppercase bool) bool {
	if len(value) != 32 {
		return false
	}
	for i := range value {
		b := value[i]
		if b >= '0' && b <= '9' {
			continue
		}
		if uppercase && b >= 'A' && b <= 'F' || !uppercase && b >= 'a' && b <= 'f' {
			continue
		}
		return false
	}
	return true
}

func HasPayloadSignature(kind Kind, header []byte) bool {
	switch kind {
	case UnityBundle:
		return len(header) >= 8 && string(header[:8]) == "UnityFS\x00"
	case Sound:
		return len(header) >= 4 && (string(header[:4]) == "@UTF" || string(header[:4]) == "AFS2")
	default:
		return false
	}
}
