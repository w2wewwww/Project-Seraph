package sdkgateway

import (
	"os"
	"testing"
)

func TestPrivateStateMetadataAllowed(t *testing.T) {
	for _, tc := range []struct {
		name                string
		owner, processOwner uint64
		permissions         os.FileMode
		allowed             bool
	}{
		{"same-app-file", 10574, 10574, 0600, true},
		{"root-existing-app-file", 10574, 0, 0600, true},
		{"root-existing-app-directory", 10574, 0, 0700, true},
		{"root-created-file", 0, 0, 0600, true},
		{"other-app-file", 10574, 10575, 0600, false},
		{"app-root-owned-file", 0, 10574, 0600, false},
		{"root-world-readable-file", 10574, 0, 0644, false},
		{"root-group-readable-file", 10574, 0, 0640, false},
		{"root-world-accessible-directory", 10574, 0, 0755, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := privateStateMetadataAllowed(tc.owner, tc.processOwner, tc.permissions); got != tc.allowed {
				t.Fatalf("allowed = %t, want %t", got, tc.allowed)
			}
		})
	}
}
