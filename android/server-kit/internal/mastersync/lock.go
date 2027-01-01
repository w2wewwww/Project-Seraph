package mastersync

import (
	"fmt"
	"os"
	"path/filepath"
)

// LockDirectory prevents a surviving decoder child and a resumed operation
// from publishing to the same candidate or cache at the same time.
func LockDirectory(dir string) (func(), error) {
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("master-lock-path")
	}
	if err := privateDirectory(dir); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, ".master-sync.lock")
	before, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if err == nil && !before.Mode().IsRegular() {
		return nil, fmt.Errorf("master-lock-file")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	opened, statErr := f.Stat()
	current, pathErr := os.Lstat(path)
	if statErr != nil || pathErr != nil || !opened.Mode().IsRegular() || !os.SameFile(opened, current) || (before != nil && !os.SameFile(before, opened)) {
		f.Close()
		return nil, fmt.Errorf("master-lock-changed")
	}
	if err = f.Chmod(0600); err == nil {
		err = tryFileLock(f)
	}
	if err != nil {
		f.Close()
		return nil, fmt.Errorf("master-operation-busy:%w", err)
	}
	return func() { unlockFile(f); f.Close() }, nil
}
