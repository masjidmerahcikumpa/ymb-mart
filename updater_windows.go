//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

func launchUpdatedExecutable(exePath string) error {
	exeDir := filepath.Dir(exePath)
	// Use ping as a stdin-free 1s delay so the previous process releases port 8070 cleanly.
	script := fmt.Sprintf(`ping 127.0.0.1 -n 2 > nul & start "Baiturrahman Mart POS" /D "%s" "%s"`, exeDir, exePath)
	cmd := exec.Command("cmd.exe", "/c", script)
	cmd.Dir = exeDir
	cmd.Env = append(os.Environ(), "NO_BROWSER=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | 0x08000000, // CREATE_NO_WINDOW for helper cmd
	}
	return cmd.Start()
}
