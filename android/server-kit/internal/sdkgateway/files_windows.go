package sdkgateway

import (
	"os"
	"syscall"
	"unsafe"
)

const noFollowFlag = 0 // os.Root confines traversal; Lstat/Stat compare file identity.

// Windows mode bits do not represent ACLs. The operator owns the isolated test
// directory's ACL; never claim chmod proves owner-only access on this platform.
func validatePrivateMode(os.FileInfo) error { return nil }

var kernel32 = syscall.NewLazyDLL("kernel32.dll")
var lockFileEx = kernel32.NewProc("LockFileEx")
var unlockFileEx = kernel32.NewProc("UnlockFileEx")

func lockExclusive(file *os.File) error {
	var overlap syscall.Overlapped
	ok, _, err := lockFileEx.Call(file.Fd(), 3, 0, 1, 0, uintptr(unsafe.Pointer(&overlap)))
	if ok == 0 {
		return err
	}
	return nil
}

func unlockFile(file *os.File) error {
	var overlap syscall.Overlapped
	ok, _, err := unlockFileEx.Call(file.Fd(), 0, 1, 0, uintptr(unsafe.Pointer(&overlap)))
	if ok == 0 {
		return err
	}
	return nil
}

// File content is FlushFileBuffers'd before rename. Windows does not expose
// Unix directory fsync through os.File; power-loss guarantees remain NTFS's.
func syncRegistryDirectory(*os.Root, string) error { return nil }
