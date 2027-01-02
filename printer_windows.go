//go:build windows

package main

import (
	"fmt"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

var (
	winspool              = syscall.NewLazyDLL("winspool.drv")
	procOpenPrinterW      = winspool.NewProc("OpenPrinterW")
	procClosePrinter      = winspool.NewProc("ClosePrinter")
	procStartDocPrinterW  = winspool.NewProc("StartDocPrinterW")
	procEndDocPrinter     = winspool.NewProc("EndDocPrinter")
	procStartPagePrinter  = winspool.NewProc("StartPagePrinter")
	procEndPagePrinter    = winspool.NewProc("EndPagePrinter")
	procWritePrinter      = winspool.NewProc("WritePrinter")
	procEnumPrintersW     = winspool.NewProc("EnumPrintersW")
	procGetDefaultPrinter = winspool.NewProc("GetDefaultPrinterW")
)

const (
	printerEnumLocal       = 0x00000002
	printerEnumConnections = 0x00000004
	rawChunkSize           = 1024
)

type printerInfo4 struct {
	pPrinterName *uint16
	pServerName  *uint16
	attributes   uint32
}

type docInfo1 struct {
	pDocName    *uint16
	pOutputFile *uint16
	pDatatype   *uint16
}

func isDirectPrinterSupported() bool {
	return true
}

func ListWindowsPrinters() ([]string, string, error) {
	defaultPrinter := ""
	var defLen uint32
	procGetDefaultPrinter.Call(0, uintptr(unsafe.Pointer(&defLen)))
	if defLen > 0 {
		buf := make([]uint16, defLen)
		ret, _, _ := procGetDefaultPrinter.Call(
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&defLen)),
		)
		if ret != 0 {
			defaultPrinter = strings.TrimSpace(syscall.UTF16ToString(buf))
		}
	}

	flags := uintptr(printerEnumLocal | printerEnumConnections)
	var needed, returned uint32
	procEnumPrintersW.Call(flags, 0, 4, 0, 0, uintptr(unsafe.Pointer(&needed)), uintptr(unsafe.Pointer(&returned)))
	if needed == 0 {
		return []string{}, defaultPrinter, nil
	}

	buf := make([]byte, needed)
	ret, _, callErr := procEnumPrintersW.Call(
		flags,
		0,
		4,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(needed),
		uintptr(unsafe.Pointer(&needed)),
		uintptr(unsafe.Pointer(&returned)),
	)
	if ret == 0 {
		return []string{}, defaultPrinter, fmt.Errorf("EnumPrintersW gagal: %w", callErr)
	}

	entrySize := unsafe.Sizeof(printerInfo4{})
	printers := make([]string, 0, returned)
	for i := uint32(0); i < returned; i++ {
		ptr := unsafe.Pointer(uintptr(unsafe.Pointer(&buf[0])) + uintptr(i)*entrySize)
		info := (*printerInfo4)(ptr)
		if info.pPrinterName != nil {
			name := strings.TrimSpace(utf16PtrToString(info.pPrinterName))
			if name != "" {
				printers = append(printers, name)
			}
		}
	}
	return printers, defaultPrinter, nil
}

func utf16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	var end uint
	for {
		c := *(*uint16)(unsafe.Pointer(uintptr(unsafe.Pointer(p)) + uintptr(end)*2))
		if c == 0 {
			break
		}
		end++
		if end > 4096 {
			break
		}
	}
	slice := unsafe.Slice(p, end)
	return syscall.UTF16ToString(slice)
}

func WriteRawToWindowsPrinter(printerName, docName string, data []byte) error {
	printerName = strings.TrimSpace(printerName)
	if printerName == "" {
		return fmt.Errorf("nama printer thermal kosong")
	}
	if len(data) == 0 {
		return fmt.Errorf("data cetak kosong")
	}

	pPrinterName, err := syscall.UTF16PtrFromString(printerName)
	if err != nil {
		return fmt.Errorf("nama printer tidak valid: %w", err)
	}

	var hPrinter uintptr
	ret, _, callErr := procOpenPrinterW.Call(
		uintptr(unsafe.Pointer(pPrinterName)),
		uintptr(unsafe.Pointer(&hPrinter)),
		0,
	)
	if ret == 0 || hPrinter == 0 {
		return fmt.Errorf("gagal membuka printer %q: %w", printerName, callErr)
	}
	defer procClosePrinter.Call(hPrinter)

	if strings.TrimSpace(docName) == "" {
		docName = "BMart Receipt"
	}
	pDocName, err := syscall.UTF16PtrFromString(docName)
	if err != nil {
		return err
	}
	pDatatype, err := syscall.UTF16PtrFromString("RAW")
	if err != nil {
		return err
	}

	di := docInfo1{
		pDocName:    pDocName,
		pOutputFile: nil,
		pDatatype:   pDatatype,
	}

	docID, _, callErr := procStartDocPrinterW.Call(hPrinter, 1, uintptr(unsafe.Pointer(&di)))
	if docID == 0 {
		return fmt.Errorf("StartDocPrinterW gagal pada %q: %w", printerName, callErr)
	}
	defer procEndDocPrinter.Call(hPrinter)

	pageRet, _, callErr := procStartPagePrinter.Call(hPrinter)
	if pageRet == 0 {
		return fmt.Errorf("StartPagePrinter gagal pada %q: %w", printerName, callErr)
	}
	defer procEndPagePrinter.Call(hPrinter)

	// Send RAW ESC/POS in paced 1024-byte chunks to prevent USB001 buffer overrun on 58mm printers
	for offset := 0; offset < len(data); offset += rawChunkSize {
		end := offset + rawChunkSize
		if end > len(data) {
			end = len(data)
		}
		chunk := data[offset:end]
		var written uint32
		wRet, _, wErr := procWritePrinter.Call(
			hPrinter,
			uintptr(unsafe.Pointer(&chunk[0])),
			uintptr(len(chunk)),
			uintptr(unsafe.Pointer(&written)),
		)
		if wRet == 0 {
			return fmt.Errorf("WritePrinter gagal (offset %d/%d): %w", offset, len(data), wErr)
		}
		if end < len(data) {
			time.Sleep(15 * time.Millisecond)
		}
	}

	return nil
}
