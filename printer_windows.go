//go:build windows

package main

import (
	"fmt"
	"strings"
	"sync"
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
	procGetJobW           = winspool.NewProc("GetJobW")
	rawPrinterMu          sync.Mutex
)

const (
	printerEnumLocal       = 0x00000002
	printerEnumConnections = 0x00000004
	rawChunkSize           = 512

	jobStatusError    = 0x00000002
	jobStatusOffline  = 0x00000020
	jobStatusPrinted  = 0x00000080
	jobStatusDeleted  = 0x00000100
	jobStatusComplete = 0x00001000
)

type jobInfo1 struct {
	JobId        uint32
	pPrinterName *uint16
	pMachineName *uint16
	pUserName    *uint16
	pDocument    *uint16
	pDatatype    *uint16
	pStatus      *uint16
	Status       uint32
	Priority     uint32
	Position     uint32
	TotalPages   uint32
	PagesPrinted uint32
	Submitted    [8]uint16
}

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

func waitForSpoolJob(hPrinter uintptr, jobID uint32, maxWait time.Duration) {
	if jobID == 0 || maxWait <= 0 {
		return
	}
	const doneMask = jobStatusPrinted | jobStatusDeleted | jobStatusComplete | jobStatusError | jobStatusOffline
	deadline := time.Now().Add(maxWait)
	for time.Now().Before(deadline) {
		var needed uint32
		procGetJobW.Call(hPrinter, uintptr(jobID), 1, 0, 0, uintptr(unsafe.Pointer(&needed)))
		if needed == 0 {
			// Job already finished and left the spooler queue
			return
		}
		buf := make([]byte, needed)
		ret, _, _ := procGetJobW.Call(
			hPrinter,
			uintptr(jobID),
			1,
			uintptr(unsafe.Pointer(&buf[0])),
			uintptr(needed),
			uintptr(unsafe.Pointer(&needed)),
		)
		if ret == 0 {
			return
		}
		if len(buf) >= int(unsafe.Sizeof(jobInfo1{})) {
			info := (*jobInfo1)(unsafe.Pointer(&buf[0]))
			if info.Status&doneMask != 0 {
				return
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func writeSingleRawJob(hPrinter uintptr, printerName, docName string, data []byte) (uint32, error) {
	if strings.TrimSpace(docName) == "" {
		docName = "BMart Receipt"
	}
	pDocName, err := syscall.UTF16PtrFromString(docName)
	if err != nil {
		return 0, err
	}
	pDatatype, err := syscall.UTF16PtrFromString("RAW")
	if err != nil {
		return 0, err
	}

	di := docInfo1{
		pDocName:    pDocName,
		pOutputFile: nil,
		pDatatype:   pDatatype,
	}

	docID, _, callErr := procStartDocPrinterW.Call(hPrinter, 1, uintptr(unsafe.Pointer(&di)))
	if docID == 0 {
		return 0, fmt.Errorf("StartDocPrinterW gagal pada %q: %w", printerName, callErr)
	}
	defer procEndDocPrinter.Call(hPrinter)

	pageRet, _, callErr := procStartPagePrinter.Call(hPrinter)
	if pageRet == 0 {
		return 0, fmt.Errorf("StartPagePrinter gagal pada %q: %w", printerName, callErr)
	}
	defer procEndPagePrinter.Call(hPrinter)

	// Send RAW ESC/POS in 512-byte chunks and handle partial writes
	for offset := 0; offset < len(data); offset += rawChunkSize {
		end := offset + rawChunkSize
		if end > len(data) {
			end = len(data)
		}
		chunk := data[offset:end]
		for len(chunk) > 0 {
			var written uint32
			wRet, _, wErr := procWritePrinter.Call(
				hPrinter,
				uintptr(unsafe.Pointer(&chunk[0])),
				uintptr(len(chunk)),
				uintptr(unsafe.Pointer(&written)),
			)
			if wRet == 0 {
				return 0, fmt.Errorf("WritePrinter gagal (offset %d/%d): %w", offset, len(data), wErr)
			}
			if written == 0 {
				return 0, fmt.Errorf("WritePrinter menulis 0 byte (offset %d/%d)", offset, len(data))
			}
			if int(written) > len(chunk) {
				written = uint32(len(chunk))
			}
			chunk = chunk[written:]
		}
	}

	return uint32(docID), nil
}

func WriteRawSegmentsToWindowsPrinter(printerName, docName string, segments []ESCPOSPrintSegment) error {
	printerName = strings.TrimSpace(printerName)
	if printerName == "" {
		return fmt.Errorf("nama printer thermal kosong")
	}

	nonEmpty := make([]ESCPOSPrintSegment, 0, len(segments))
	for _, seg := range segments {
		if len(seg.Data) > 0 {
			nonEmpty = append(nonEmpty, seg)
		}
	}
	if len(nonEmpty) == 0 {
		return fmt.Errorf("data cetak kosong")
	}

	rawPrinterMu.Lock()
	defer rawPrinterMu.Unlock()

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

	baseDoc := strings.TrimSpace(docName)
	if baseDoc == "" {
		baseDoc = "BMart Receipt"
	}

	for i, seg := range nonEmpty {
		segDoc := baseDoc
		if len(nonEmpty) > 1 {
			segDoc = fmt.Sprintf("%s-%d", baseDoc, i+1)
		}
		jobID, err := writeSingleRawJob(hPrinter, printerName, segDoc, seg.Data)
		if err != nil {
			return err
		}
		if i < len(nonEmpty)-1 {
			waitForSpoolJob(hPrinter, jobID, 1200*time.Millisecond)
			if seg.DrainDelay > 0 {
				time.Sleep(seg.DrainDelay)
			}
		}
	}

	return nil
}

func WriteRawToWindowsPrinter(printerName, docName string, data []byte) error {
	return WriteRawSegmentsToWindowsPrinter(printerName, docName, []ESCPOSPrintSegment{{Data: data}})
}
