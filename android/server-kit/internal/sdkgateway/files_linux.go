//go:build linux || android

package sdkgateway

import (
	"errors"
	"os"
	"syscall"
)

const noFollowFlag = syscall.O_NOFOLLOW

func validatePrivateMode(info os.FileInfo) error {
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !privateStateMetadataAllowed(uint64(stat.Uid), uint64(os.Geteuid()), info.Mode().Perm()) {
		return errors.New("SDK private state must be owner-only")
	}
	return nil
}

func lockExclusive(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
func unlockFile(file *os.File) error { return syscall.Flock(int(file.Fd()), syscall.LOCK_UN) }

func syncRegistryDirectory(root *os.Root, name string) error {
	dir, err := root.Open(name)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
