//go:build !windows

package main

import "fmt"

func launchUpdatedExecutable(exePath string) error {
	return fmt.Errorf("auto-restart desktop hanya didukung di Windows")
}
