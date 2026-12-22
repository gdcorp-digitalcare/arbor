//go:build unix

package sqlite

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// lockFile takes the node's lock beside the database (path + ".lock"):
// an exclusive advisory lock held as long as the store is open, with the
// holder's pid written in the file. The kernel drops it when the process
// dies, so a crashed node leaves nothing that says it runs. A lock someone
// else holds is not an error here (Open keeps its old rule: one process per
// file is the operator's to keep); it is what Running reports.
func lockFile(path string) *os.File {
	f, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return f
}

func unlockFile(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}

// Running reports whether a node holds the database at path open (its
// lock, path + ".lock", is held), and the pid it wrote there (0 when it
// wrote none). A file with no lock beside it is not running.
func Running(path string) (pid int, running bool) {
	f, err := os.Open(path + ".lock")
	if err != nil {
		return 0, false
	}
	defer f.Close()
	err = syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB)
	if err == nil {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return 0, false
	}
	if !errors.Is(err, syscall.EWOULDBLOCK) {
		return 0, false
	}
	raw, _ := os.ReadFile(path + ".lock")
	pid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
	return pid, true
}
