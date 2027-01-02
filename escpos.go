package main

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	escposCols           = 32
	escposLogoMaxWidth   = 216
	escposLogoMaxHeight  = 104
	escposLogoThreshold  = 140.0
	escposMaxTextSegSize = 768
	escposLogoDrainDelay = 750 * time.Millisecond
	escposTextDrainDelay = 350 * time.Millisecond
)

// Standard ESC/POS RJ11 cash drawer kick pulses for both Pin 2 (m=0) and Pin 5 (m=1):
// 100ms ON (0x32 * 2ms), 500ms OFF (0xFA * 2ms).
var escposCashDrawerKick = []byte{
	0x1B, 0x70, 0x00, 0x32, 0xFA,
	0x1B, 0x70, 0x01, 0x32, 0xFA,
}

func BuildCashDrawerKickESCPOS() []byte {
	out := make([]byte, 0, 2+len(escposCashDrawerKick))
	out = append(out, 0x1B, 0x40)
	out = append(out, escposCashDrawerKick...)
	return out
}

type ESCPOSPrintSegment struct {
	Data       []byte
	DrainDelay time.Duration
}

type ESCPOSItem struct {
	Name     string
	Qty      int
	Price    int
	Discount int
	Subtotal int
}

type ESCPOSReceiptData struct {
	StoreName     string
	StoreSubtitle string
	StoreAddress  string
	StorePhone    string
	LogoData      string
	TxID          string
	CreatedAt     string
	Cashier       string
	CustomerName  string
	MemberName    string
	MemberTier    string
	Status        string
	Items         []ESCPOSItem
	Subtotal      int
	Discount      int
	Infaq         int
	Tax           int
	GrandTotal    int
	PaymentMethod string
	AmountPaid     int
	ChangeAmount   int
	Footer         string
	OpenCashDrawer bool
}

func formatRupiahESC(n int) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := fmt.Sprintf("%d", n)
	var out bytes.Buffer
	l := len(s)
	for i := 0; i < l; i++ {
		if i > 0 && (l-i)%3 == 0 {
			out.WriteByte('.')
		}
		out.WriteByte(s[i])
	}
	if neg {
		return "-Rp " + out.String()
	}
	return "Rp " + out.String()
}

func sanitizeASCII(s string) string {
	replacer := strings.NewReplacer(
		"\u2018", "'",
		"\u2019", "'",
		"\u201c", "\"",
		"\u201d", "\"",
		"\u2013", "-",
		"\u2014", "-",
		"\u2022", "-",
		"\u00a0", " ",
		"\r", "",
	)
	s = replacer.Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || (r >= 0x20 && r <= 0x7E) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func wrapText(s string, width int) []string {
	if width <= 0 {
		width = escposCols
	}
	s = sanitizeASCII(s)
	rawLines := strings.Split(s, "\n")
	var result []string
	for _, raw := range rawLines {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		words := strings.Fields(raw)
		if len(words) == 0 {
			continue
		}
		line := ""
		for _, w := range words {
			// Hard-split any single word longer than width
			for len(w) > width {
				if line != "" {
					result = append(result, line)
					line = ""
				}
				result = append(result, w[:width])
				w = w[width:]
			}
			if line == "" {
				line = w
			} else if len(line)+1+len(w) <= width {
				line += " " + w
			} else {
				result = append(result, line)
				line = w
			}
		}
		if line != "" {
			result = append(result, line)
		}
	}
	return result
}

func formatTwoCol(left, right string, width int) string {
	if width <= 0 {
		width = escposCols
	}
	left = sanitizeASCII(left)
	right = sanitizeASCII(right)
	if len(left)+1+len(right) <= width {
		return left + strings.Repeat(" ", width-len(left)-len(right)) + right + "\n"
	}
	var out strings.Builder
	for _, wl := range wrapText(left, width) {
		out.WriteString(wl)
		out.WriteByte('\n')
	}
	if len(right) < width {
		out.WriteString(strings.Repeat(" ", width-len(right)))
	}
	out.WriteString(right)
	out.WriteByte('\n')
	return out.String()
}

func formatWIBReceiptTime(raw string) string {
	norm := normalizeSyncTimestamp(raw)
	if len(norm) >= 16 {
		// Expected normalized format: YYYY-MM-DD HH:MM[:SS]
		yy := norm[2:4]
		mm := norm[5:7]
		dd := norm[8:10]
		hh := norm[11:13]
		mi := norm[14:16]
		return fmt.Sprintf("%s/%s/%s %s:%s WIB", dd, mm, yy, hh, mi)
	}
	return sanitizeASCII(norm)
}

func loadLogoImage(logoSetting string) (image.Image, error) {
	logoSetting = strings.TrimSpace(logoSetting)
	if logoSetting == "none" {
		return nil, nil
	}

	if strings.HasPrefix(logoSetting, "data:image/") {
		idx := strings.Index(logoSetting, ",")
		if idx == -1 {
			return nil, fmt.Errorf("format data URL logo tidak valid")
		}
		raw, err := base64.StdEncoding.DecodeString(logoSetting[idx+1:])
		if err != nil {
			return nil, fmt.Errorf("gagal decode base64 logo: %w", err)
		}
		img, _, err := image.Decode(bytes.NewReader(raw))
		return img, err
	}

	// Default thermal logo from embedded distFS, then disk fallback
	var data []byte
	var err error
	data, err = distFS.ReadFile("frontend_dist/logo-bmart-thermal.png")
	if err != nil || len(data) == 0 {
		dir := getDataDir()
		candidates := []string{
			filepath.Join(dir, "frontend_dist", "logo-bmart-thermal.png"),
			filepath.Join(dir, "frontend", "logo-bmart-thermal.png"),
			filepath.Join("frontend_dist", "logo-bmart-thermal.png"),
			filepath.Join("frontend", "logo-bmart-thermal.png"),
		}
		for _, p := range candidates {
			if d, e := os.ReadFile(p); e == nil && len(d) > 0 {
				data = d
				err = nil
				break
			}
		}
	}
	if err != nil || len(data) == 0 {
		return nil, fmt.Errorf("logo default thermal tidak ditemukan")
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	return img, err
}

func pixelLum(img image.Image, x, y int) float64 {
	r, g, b, a := img.At(x, y).RGBA()
	// Composite over pure white background (RGBA values are 16-bit premultiplied 0..65535)
	alpha := float64(a) / 65535.0
	rf := float64(r)/65535.0 + (1.0 - alpha)
	gf := float64(g)/65535.0 + (1.0 - alpha)
	bf := float64(b)/65535.0 + (1.0 - alpha)
	return (0.299*rf + 0.587*gf + 0.114*bf) * 255.0
}

func encodeImageESCPOS(img image.Image, maxWidthPx int) []byte {
	if img == nil {
		return nil
	}
	if maxWidthPx <= 0 {
		maxWidthPx = escposLogoMaxWidth
	}
	const maxHeightPx = escposLogoMaxHeight

	bounds := img.Bounds()
	if bounds.Dx() <= 0 || bounds.Dy() <= 0 {
		return nil
	}

	// Find tight bounding box of dark pixels to eliminate blank margin bytes
	minX, minY := bounds.Max.X, bounds.Max.Y
	maxX, maxY := bounds.Min.X-1, bounds.Min.Y-1
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			if pixelLum(img, x, y) < escposLogoThreshold {
				if x < minX {
					minX = x
				}
				if x > maxX {
					maxX = x
				}
				if y < minY {
					minY = y
				}
				if y > maxY {
					maxY = y
				}
			}
		}
	}
	if maxX < minX || maxY < minY {
		return nil
	}

	srcW := maxX - minX + 1
	srcH := maxY - minY + 1

	dstW := srcW
	dstH := srcH
	if dstW > maxWidthPx {
		dstH = (dstH * maxWidthPx) / dstW
		dstW = maxWidthPx
	}
	if dstH > maxHeightPx {
		dstW = (dstW * maxHeightPx) / dstH
		dstH = maxHeightPx
	}
	if dstW < 1 {
		dstW = 1
	}
	if dstH < 1 {
		dstH = 1
	}

	xBytes := (dstW + 7) / 8
	bitmap := make([]byte, xBytes*dstH)
	exactCopy := dstW == srcW && dstH == srcH

	for y := 0; y < dstH; y++ {
		for x := 0; x < dstW; x++ {
			var lum float64
			if exactCopy {
				lum = pixelLum(img, minX+x, minY+y)
			} else {
				sx0 := minX + (x*srcW)/dstW
				sx1 := minX + ((x+1)*srcW)/dstW
				sy0 := minY + (y*srcH)/dstH
				sy1 := minY + ((y+1)*srcH)/dstH
				if sx1 <= sx0 {
					sx1 = sx0 + 1
				}
				if sy1 <= sy0 {
					sy1 = sy0 + 1
				}
				if sx1 > maxX+1 {
					sx1 = maxX + 1
				}
				if sy1 > maxY+1 {
					sy1 = maxY + 1
				}
				var sum float64
				var cnt int
				for sy := sy0; sy < sy1; sy++ {
					for sx := sx0; sx < sx1; sx++ {
						sum += pixelLum(img, sx, sy)
						cnt++
					}
				}
				if cnt > 0 {
					lum = sum / float64(cnt)
				} else {
					lum = 255.0
				}
			}
			if lum < escposLogoThreshold {
				byteIdx := y*xBytes + (x / 8)
				bit := uint(7 - (x % 8))
				bitmap[byteIdx] |= 1 << bit
			}
		}
	}

	var buf bytes.Buffer
	// GS v 0 m xL xH yL yH d1...dk (normal density 203 dpi raster bit image)
	buf.Write([]byte{
		0x1D, 0x76, 0x30, 0x00,
		byte(xBytes & 0xFF), byte((xBytes >> 8) & 0xFF),
		byte(dstH & 0xFF), byte((dstH >> 8) & 0xFF),
	})
	buf.Write(bitmap)
	return buf.Bytes()
}

func BuildReceiptESCPOSSegments(d ESCPOSReceiptData) []ESCPOSPrintSegment {
	var segments []ESCPOSPrintSegment
	sep := strings.Repeat("-", escposCols) + "\n"
	hasLogoSeg := false

	// Optional standalone logo segment so POS-58 prints & drains raster FIFO before text
	if img, err := loadLogoImage(d.LogoData); err == nil && img != nil {
		if raster := encodeImageESCPOS(img, escposLogoMaxWidth); len(raster) > 0 {
			var logoBuf bytes.Buffer
			logoBuf.Write([]byte{0x1B, 0x40, 0x1B, 0x61, 0x01})
			logoBuf.Write(raster)
			logoBuf.WriteByte('\n')
			segments = append(segments, ESCPOSPrintSegment{
				Data:       logoBuf.Bytes(),
				DrainDelay: escposLogoDrainDelay,
			})
			hasLogoSeg = true
		}
	}

	var chunks [][]byte

	// Header chunk
	{
		var b bytes.Buffer
		if !hasLogoSeg {
			// ESC @ : Initialize printer
			b.Write([]byte{0x1B, 0x40})
		}
		// Center align header
		b.Write([]byte{0x1B, 0x61, 0x01})

		storeName := strings.TrimSpace(d.StoreName)
		if storeName == "" {
			storeName = "BMART"
		}
		// Bold ON + Double-height ON
		b.Write([]byte{0x1B, 0x45, 0x01, 0x1D, 0x21, 0x01})
		for _, line := range wrapText(strings.ToUpper(storeName), escposCols) {
			b.WriteString(line)
			b.WriteByte('\n')
		}
		// Normal size + Bold OFF
		b.Write([]byte{0x1D, 0x21, 0x00, 0x1B, 0x45, 0x00})

		if strings.TrimSpace(d.StoreSubtitle) != "" {
			for _, line := range wrapText(d.StoreSubtitle, escposCols) {
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
		if strings.TrimSpace(d.StoreAddress) != "" {
			for _, line := range wrapText(d.StoreAddress, escposCols) {
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
		if strings.TrimSpace(d.StorePhone) != "" {
			for _, line := range wrapText("Telp: "+d.StorePhone, escposCols) {
				b.WriteString(line)
				b.WriteByte('\n')
			}
		}
		chunks = append(chunks, b.Bytes())
	}

	// Metadata chunk (explicit ESC a 0 left align)
	{
		var b bytes.Buffer
		b.Write([]byte{0x1B, 0x61, 0x00})
		b.WriteString(sep)
		b.WriteString(formatTwoCol("No. Trx", "#"+d.TxID, escposCols))
		if strings.TrimSpace(d.CreatedAt) != "" {
			b.WriteString(formatTwoCol("Waktu", formatWIBReceiptTime(d.CreatedAt), escposCols))
		}
		if strings.TrimSpace(d.Cashier) != "" {
			b.WriteString(formatTwoCol("Kasir", d.Cashier, escposCols))
		}
		if strings.TrimSpace(d.CustomerName) != "" {
			b.WriteString(formatTwoCol("Pelanggan", d.CustomerName, escposCols))
		}
		if strings.TrimSpace(d.MemberName) != "" {
			lbl := "Member"
			if strings.TrimSpace(d.MemberTier) != "" {
				lbl = "Member (" + d.MemberTier + ")"
			}
			b.WriteString(formatTwoCol(lbl, d.MemberName, escposCols))
		}
		if strings.EqualFold(strings.TrimSpace(d.Status), "voided") {
			b.WriteString(formatTwoCol("Status", "VOIDED", escposCols))
		}
		chunks = append(chunks, b.Bytes())
	}

	// Items separator chunk
	{
		var b bytes.Buffer
		b.Write([]byte{0x1B, 0x61, 0x00})
		b.WriteString(sep)
		chunks = append(chunks, b.Bytes())
	}

	// Each item as its own atomic chunk with explicit left align
	for _, it := range d.Items {
		var b bytes.Buffer
		b.Write([]byte{0x1B, 0x61, 0x00, 0x1B, 0x45, 0x01})
		for _, nameLine := range wrapText(it.Name, escposCols) {
			b.WriteString(nameLine)
			b.WriteByte('\n')
		}
		b.Write([]byte{0x1B, 0x45, 0x00})
		leftQty := fmt.Sprintf("  %d x %s", it.Qty, formatRupiahESC(it.Price))
		if it.Discount > 0 {
			leftQty += fmt.Sprintf(" (-%s)", formatRupiahESC(it.Discount))
		}
		b.WriteString(formatTwoCol(leftQty, formatRupiahESC(it.Subtotal), escposCols))
		chunks = append(chunks, b.Bytes())
	}

	// Summary chunk
	{
		var b bytes.Buffer
		b.Write([]byte{0x1B, 0x61, 0x00, 0x1B, 0x45, 0x00})
		b.WriteString(sep)
		b.WriteString(formatTwoCol("Subtotal", formatRupiahESC(d.Subtotal), escposCols))
		if d.Discount > 0 {
			b.WriteString(formatTwoCol("Diskon", "-"+formatRupiahESC(d.Discount), escposCols))
		}
		if d.Infaq > 0 {
			b.WriteString(formatTwoCol("Infaq Masjid", "+"+formatRupiahESC(d.Infaq), escposCols))
		}
		if d.Tax > 0 {
			b.WriteString(formatTwoCol("PPN", "+"+formatRupiahESC(d.Tax), escposCols))
		}
		b.WriteString(sep)
		b.Write([]byte{0x1B, 0x45, 0x01})
		b.WriteString(formatTwoCol("TOTAL", formatRupiahESC(d.GrandTotal), escposCols))
		b.Write([]byte{0x1B, 0x45, 0x00})

		method := strings.ToUpper(strings.TrimSpace(d.PaymentMethod))
		if method == "" {
			method = "CASH"
		}
		b.WriteString(formatTwoCol("Bayar", method, escposCols))
		if method == "CASH" {
			b.WriteString(formatTwoCol("Tunai", formatRupiahESC(d.AmountPaid), escposCols))
			b.WriteString(formatTwoCol("Kembalian", formatRupiahESC(d.ChangeAmount), escposCols))
		}
		b.WriteString(sep)
		chunks = append(chunks, b.Bytes())
	}

	// Footer & Cut chunk
	{
		var b bytes.Buffer
		b.Write([]byte{0x1B, 0x61, 0x01})
		footer := strings.TrimSpace(d.Footer)
		if footer == "" {
			footer = "Terima kasih atas kunjungan Anda\nBarakallahu fiikum."
		}
		for _, line := range wrapText(footer, escposCols) {
			b.WriteString(line)
			b.WriteByte('\n')
		}
		// Feed 4 lines + optional cash drawer kick + partial cut (GS V B 3)
		b.WriteString("\n\n\n\n")
		if d.OpenCashDrawer {
			b.Write(escposCashDrawerKick)
		}
		b.Write([]byte{0x1D, 0x56, 0x42, 0x03})
		chunks = append(chunks, b.Bytes())
	}

	// Pack atomic text chunks into segments capped at escposMaxTextSegSize
	var cur bytes.Buffer
	for _, ch := range chunks {
		if cur.Len() > 0 && cur.Len()+len(ch) > escposMaxTextSegSize {
			data := make([]byte, cur.Len())
			copy(data, cur.Bytes())
			segments = append(segments, ESCPOSPrintSegment{
				Data:       data,
				DrainDelay: escposTextDrainDelay,
			})
			cur.Reset()
		}
		cur.Write(ch)
	}
	if cur.Len() > 0 {
		data := make([]byte, cur.Len())
		copy(data, cur.Bytes())
		segments = append(segments, ESCPOSPrintSegment{
			Data:       data,
			DrainDelay: 0,
		})
	}

	return segments
}

func BuildReceiptESCPOS(d ESCPOSReceiptData) []byte {
	var buf bytes.Buffer
	for _, seg := range BuildReceiptESCPOSSegments(d) {
		buf.Write(seg.Data)
	}
	return buf.Bytes()
}

func BuildTestReceiptESCPOSSegments(storeName, storeAddr, storePhone, logoData, printerName string) []ESCPOSPrintSegment {
	return BuildReceiptESCPOSSegments(ESCPOSReceiptData{
		StoreName:     storeName,
		StoreSubtitle: "Masjid Jami' Baiturrahman",
		StoreAddress:  storeAddr,
		StorePhone:    storePhone,
		LogoData:      logoData,
		TxID:          "TEST-ESCPOS",
		CreatedAt:     now(),
		Cashier:       "Admin Test",
		Items: []ESCPOSItem{
			{
				Name:     "Es Krim Monaka Matcha",
				Qty:      1,
				Price:    5000,
				Subtotal: 5000,
			},
		},
		Subtotal:      5000,
		GrandTotal:    5000,
		PaymentMethod:  "CASH",
		AmountPaid:     20000,
		ChangeAmount:   15000,
		Footer:         fmt.Sprintf("Direct ESC/POS 58mm OK!\nPrinter: %s", printerName),
		OpenCashDrawer: true,
	})
}

func BuildTestReceiptESCPOS(storeName, storeAddr, storePhone, logoData, printerName string) []byte {
	var buf bytes.Buffer
	for _, seg := range BuildTestReceiptESCPOSSegments(storeName, storeAddr, storePhone, logoData, printerName) {
		buf.Write(seg.Data)
	}
	return buf.Bytes()
}
