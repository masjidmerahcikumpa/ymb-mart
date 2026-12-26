//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func launchUpdatedExecutable(exePath string) error {
	exeDir := filepath.Dir(exePath)
	oldPath := exePath + ".old"
	script := fmt.Sprintf(
		`Start-Sleep -Milliseconds 1200; try { Start-Process -FilePath %s -WorkingDirectory %s -ErrorAction Stop | Out-Null } catch { if (Test-Path %s) { Move-Item -Force -Path %s -Destination %s; Start-Process -FilePath %s -WorkingDirectory %s | Out-Null } }`,
		psQuote(exePath), psQuote(exeDir),
		psQuote(oldPath), psQuote(oldPath), psQuote(exePath),
		psQuote(exePath), psQuote(exeDir),
	)
	cmd := exec.Command("powershell.exe", "-NoProfile", "-WindowStyle", "Hidden", "-Command", script)
	cmd.Dir = exeDir
	cmd.Env = append(os.Environ(), "NO_BROWSER=1")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | 0x08000000, // CREATE_NO_WINDOW
	}
	return cmd.Start()
}
