# osutil (patched copy)

A copy of github.com/zimmski/osutil v1.7.1 (MIT, see LICENSE), reduced to the
Go sources the go-mutesting build needs (tests, CI files and test data dropped).

The one change: in `capture_linux.go`, the four `syscall.Dup2(a, b)` calls are
`syscall.Dup3(a, b, 0)`. `syscall.Dup2` does not exist on linux/arm64; `Dup3`
exists on every Linux architecture. The `tool` directive in go.mod is removed.
