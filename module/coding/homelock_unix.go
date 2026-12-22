//go:build unix

package coding

import (
	"errors"
	"os"
	"syscall"
)

// lockHome takes an exclusive advisory lock (flock) on path, made if
// absent and never written: f is the open file that holds it. held says
// another open file holds it (another node, or another module in this
// process); f nil with no error says the filesystem takes no such lock.
// The kernel drops the lock when the last descriptor of f closes, the
// process's death among the ways.
func lockHome(path string) (f *os.File, held bool, err error) {
	f, err = os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		switch {
		case errors.Is(err, syscall.EWOULDBLOCK):
			return nil, true, nil
		case errors.Is(err, syscall.ENOTSUP), errors.Is(err, syscall.EOPNOTSUPP), errors.Is(err, syscall.ENOLCK):
			return nil, false, nil
		}
		return nil, false, err
	}
	return f, false, nil
}

func unlockHome(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}
