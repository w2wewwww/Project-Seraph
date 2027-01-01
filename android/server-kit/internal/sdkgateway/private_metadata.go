package sdkgateway

import "os"

// The KernelSU host runs the gateway as root to keep its HTTP traffic outside
// Android's app-UID network freezer. The existing prepared instance and registry
// remain private; root may read their app-owned files without changing owners.
// Callers still enforce regular files/directories and confined instance paths.
func privateStateMetadataAllowed(owner, processOwner uint64, permissions os.FileMode) bool {
	return permissions.Perm()&0077 == 0 && (owner == processOwner || processOwner == 0)
}
