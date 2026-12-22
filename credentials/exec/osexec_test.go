package exec_test

import osexec "os/exec"

func osExec(name string, args ...string) *osexec.Cmd { return osexec.Command(name, args...) }
