//go:build !unix

package core

import "os/exec"

func isolate(cmd *exec.Cmd) {}
