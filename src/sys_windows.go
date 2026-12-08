//go:build windows

package main

import (
	"os/exec"
	"syscall"
)

// DETACHED_PROCESS | CREATE_NEW_PROCESS_GROUP, so the watcher outlives the terminal.
// CREATE_BREAKAWAY_FROM_JOB also lets it outlive the job object of the app that started it,
// where that job allows it; otherwise start() retries without it.
func detach(c *exec.Cmd, breakaway bool) {
	flags := uint32(0x00000008 | 0x00000200)
	if breakaway {
		flags |= 0x01000000
	}
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
}

func openCmd(url string, _ bool) *exec.Cmd {
	return exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
}
