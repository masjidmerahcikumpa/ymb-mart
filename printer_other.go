//go:build !windows

package main

import "fmt"

func isDirectPrinterSupported() bool {
	return false
}

func ListWindowsPrinters() ([]string, string, error) {
	return []string{}, "", nil
}

func WriteRawToWindowsPrinter(printerName, docName string, data []byte) error {
	return fmt.Errorf("direct ESC/POS printing hanya tersedia di Windows desktop (.exe)")
}
