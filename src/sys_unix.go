//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func detach(c *exec.Cmd, _ bool) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func openCmd(url string, darwin bool) *exec.Cmd {
	if darwin {
		return exec.Command("open", url)
	}
	return exec.Command("xdg-open", url)
}
