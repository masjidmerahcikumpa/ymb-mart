package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func extractPrintableESCPOSLines(raw []byte) []string {
	var lines []string
	var cur bytes.Buffer
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b == 0x1B {
			// ESC @ (2 bytes), ESC p m t1 t2 (5 bytes), ESC a n / ESC E n (3 bytes)
			if i+1 < len(raw) && raw[i+1] == 0x40 {
				i += 1
				continue
			}
			if i+1 < len(raw) && raw[i+1] == 0x70 {
				i += 4
				continue
			}
			i += 2
			continue
		}
		if b == 0x1D {
			if i+1 < len(raw) && raw[i+1] == 0x76 && i+7 < len(raw) {
				// GS v 0 m xL xH yL yH <raster data>
				xL := int(raw[i+4])
				xH := int(raw[i+5])
				yL := int(raw[i+6])
				yH := int(raw[i+7])
				xBytes := xL + xH*256
				h := yL + yH*256
				i += 7 + xBytes*h
				continue
			}
			if i+1 < len(raw) && raw[i+1] == 0x56 {
				// GS V B n (4 bytes)
				i += 3
				continue
			}
			// GS ! n (3 bytes)
			i += 2
			continue
		}
		if b == '\n' {
			lines = append(lines, cur.String())
			cur.Reset()
			continue
		}
		if b >= 0x20 && b <= 0x7E {
			cur.WriteByte(b)
		}
	}
	if cur.Len() > 0 {
		lines = append(lines, cur.String())
	}
	return lines
}

func TestFormatWIBReceiptTime_NoDoubleOffset(t *testing.T) {
	got := formatWIBReceiptTime("2027-01-02T14:25:00Z")
	want := "02/01/27 14:25 WIB"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
	got2 := formatWIBReceiptTime("2027-01-02 14:25:59")
	if got2 != want {
		t.Fatalf("expected %q, got %q", want, got2)
	}
}

func TestBuildReceiptESCPOS_LayoutLogoAndWidth(t *testing.T) {
	raw := BuildReceiptESCPOS(ESCPOSReceiptData{
		StoreName:     "B.mart",
		StoreSubtitle: "Masjid Jami' Baiturrahman",
		StoreAddress:  "JALAN TOLE ISKANDAR KM. 03 MEKARJAYA SUKMAJAYA DEPOK",
		StorePhone:    "087862573069",
		LogoData:      "/logo-bmart-thermal.png",
		TxID:          "TXea1c66cb72bf0b58",
		CreatedAt:     "2027-01-02T14:25:00Z",
		Cashier:       "dimas",
		Items: []ESCPOSItem{
			{Name: "Haku Pac 100ml Monaka Matcha", Qty: 1, Price: 5000, Subtotal: 5000},
		},
		Subtotal:      5000,
		GrandTotal:    5000,
		PaymentMethod: "CASH",
		AmountPaid:    20000,
		ChangeAmount:  15000,
		Footer:        "Terima kasih atas kunjungan Anda.\nBarakallahu fiikum.",
	})

	if len(raw) < 16 {
		t.Fatalf("unexpected short ESC/POS payload: %d bytes", len(raw))
	}
	// ESC @ init prefix
	if raw[0] != 0x1B || raw[1] != 0x40 {
		t.Fatalf("expected ESC @ prefix, got %x %x", raw[0], raw[1])
	}
	// GS V B 3 cut suffix
	cut := []byte{0x1D, 0x56, 0x42, 0x03}
	if !bytes.HasSuffix(raw, cut) {
		t.Fatalf("expected GS V B 3 cut suffix, got %x", raw[len(raw)-4:])
	}
	// GS v 0 raster bitmap header for default thermal logo
	gsV0 := []byte{0x1D, 0x76, 0x30, 0x00}
	idx := bytes.Index(raw, gsV0)
	if idx == -1 || idx+8 >= len(raw) {
		t.Fatalf("expected GS v 0 bitmap header for default thermal logo")
	}
	xBytes := int(raw[idx+4]) + int(raw[idx+5])*256
	height := int(raw[idx+6]) + int(raw[idx+7])*256
	if xBytes <= 0 || xBytes > 48 || height <= 0 || height > 120 {
		t.Fatalf("invalid bitmap dimensions: xBytes=%d height=%d", xBytes, height)
	}

	lines := extractPrintableESCPOSLines(raw)
	for i, ln := range lines {
		if len(ln) > escposCols {
			t.Fatalf("line %d exceeds %d cols (%d): %q", i, escposCols, len(ln), ln)
		}
	}

	fullText := strings.Join(lines, "\n")
	for _, wantSub := range []string{
		"B.MART",
		"02/01/27 14:25 WIB",
		"Rp 5.000",
		"Rp 20.000",
		"Rp 15.000",
		"TOTAL",
	} {
		if !strings.Contains(fullText, wantSub) {
			t.Fatalf("expected receipt text to contain %q, got:\n%s", wantSub, fullText)
		}
	}
	if strings.Contains(fullText, "21:25") {
		t.Fatalf("unexpected +7h shifted timestamp 21:25 in receipt:\n%s", fullText)
	}

	// Verify right-aligned price flushes to column 32
	foundFlushPrice := false
	for _, ln := range lines {
		if strings.HasPrefix(ln, "TOTAL") && strings.HasSuffix(ln, "Rp 5.000") && len(ln) == escposCols {
			foundFlushPrice = true
			break
		}
	}
	if !foundFlushPrice {
		t.Fatalf("expected TOTAL line to be flush-right to %d cols:\n%s", escposCols, fullText)
	}
}

func TestHandlersNormalizeWIBTimestamps(t *testing.T) {
	origDB := db
	mockDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	mockDB.SetMaxOpenConns(1)
	db = mockDB
	defer func() {
		db = origDB
		mockDB.Close()
	}()

	stmts := []string{
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT)`,
		`CREATE TABLE transactions (id INTEGER PRIMARY KEY AUTOINCREMENT, tx_id TEXT UNIQUE, shift_id INTEGER, total INTEGER DEFAULT 0, discount INTEGER DEFAULT 0, tax INTEGER DEFAULT 0, grand_total INTEGER DEFAULT 0, payment TEXT DEFAULT 'CASH', amount_paid INTEGER DEFAULT 0, change_amount INTEGER DEFAULT 0, customer_name TEXT DEFAULT '', member_id TEXT, cashier TEXT DEFAULT '', notes TEXT DEFAULT '', status TEXT DEFAULT 'completed', created_at TIMESTAMP)`,
		`CREATE TABLE tx_items (id INTEGER PRIMARY KEY AUTOINCREMENT, tx_id TEXT, product_id INTEGER DEFAULT 0, name TEXT, qty INTEGER DEFAULT 1, price INTEGER DEFAULT 0, discount INTEGER DEFAULT 0, subtotal INTEGER DEFAULT 0, notes TEXT DEFAULT '')`,
		`INSERT INTO settings (key, value) VALUES ('store_name', 'B.mart'), ('store_address', 'Jl. Tole Iskandar'), ('store_phone', '087862573069')`,
		`INSERT INTO transactions (tx_id, total, grand_total, payment, amount_paid, change_amount, cashier, status, created_at) VALUES ('TX-WIB-1', 5000, 5000, 'CASH', 10000, 5000, 'dimas', 'completed', '2027-01-02 14:25:00')`,
		`INSERT INTO tx_items (tx_id, name, qty, price, discount, subtotal) VALUES ('TX-WIB-1', 'Es Krim', 1, 5000, 0, 5000)`,
	}
	for _, s := range stmts {
		if _, err := mockDB.Exec(s); err != nil {
			t.Fatalf("exec %s: %v", s, err)
		}
	}

	// 1. handleGetTransactions must return normalized WIB timestamp without T/Z
	req := httptest.NewRequest(http.MethodGet, "/api/transactions", nil)
	rec := httptest.NewRecorder()
	handleGetTransactions(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from handleGetTransactions, got %d", rec.Code)
	}
	var txs []map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &txs); err != nil || len(txs) != 1 {
		t.Fatalf("unexpected tx response: err=%v body=%s", err, rec.Body.String())
	}
	if got := txs[0]["created_at"]; got != "2027-01-02 14:25:00" {
		t.Fatalf("expected normalized created_at '2027-01-02 14:25:00', got %v", got)
	}

	// 2. handleReceipt must return normalized WIB date, store_phone, and logo_url
	req = httptest.NewRequest(http.MethodGet, "/api/receipt/TX-WIB-1", nil)
	rec = httptest.NewRecorder()
	handleReceipt(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 from handleReceipt, got %d", rec.Code)
	}
	var receipt map[string]interface{}
	if err := json.Unmarshal(rec.Body.Bytes(), &receipt); err != nil {
		t.Fatalf("unmarshal receipt: %v", err)
	}
	if got := receipt["date"]; got != "2027-01-02 14:25:00" {
		t.Fatalf("expected normalized receipt date '2027-01-02 14:25:00', got %v", got)
	}
	if got := receipt["store_phone"]; got != "087862573069" {
		t.Fatalf("expected store_phone '087862573069', got %v", got)
	}
	if got := receipt["logo_url"]; got != "/logo-bmart-thermal.png" {
		t.Fatalf("expected logo_url '/logo-bmart-thermal.png', got %v", got)
	}
}

func TestBuildReceiptESCPOSSegments_PacingAndLongReceipt(t *testing.T) {
	// 1. Single-item receipt with default logo -> 2 segments
	segs := BuildReceiptESCPOSSegments(ESCPOSReceiptData{
		StoreName:     "B.mart",
		StoreSubtitle: "Masjid Jami' Baiturrahman",
		StoreAddress:  "JALAN TOLE ISKANDAR KM. 03 MEKARJAYA SUKMAJAYA DEPOK",
		StorePhone:    "087862573069",
		LogoData:      "/logo-bmart-thermal.png",
		TxID:          "TXea1c66cb72bf0b58",
		CreatedAt:     "2027-01-02T14:25:00Z",
		Cashier:       "dimas",
		Items: []ESCPOSItem{
			{Name: "Haku Pac 100ml Monaka Matcha", Qty: 1, Price: 5000, Subtotal: 5000},
		},
		Subtotal:      5000,
		GrandTotal:    5000,
		PaymentMethod: "CASH",
		AmountPaid:    20000,
		ChangeAmount:  15000,
		Footer:        "",
	})
	if len(segs) != 2 {
		t.Fatalf("expected 2 segments for single-item receipt with logo, got %d", len(segs))
	}
	gsV0 := []byte{0x1D, 0x76, 0x30, 0x00}
	cut := []byte{0x1D, 0x56, 0x42, 0x03}
	if !bytes.HasPrefix(segs[0].Data, []byte{0x1B, 0x40}) {
		t.Fatalf("expected seg[0] to start with ESC @")
	}
	if !bytes.Contains(segs[0].Data, gsV0) {
		t.Fatalf("expected seg[0] to contain GS v 0 raster header")
	}
	if len(segs[0].Data) > 2900 {
		t.Fatalf("expected seg[0] <= 2900 bytes, got %d", len(segs[0].Data))
	}
	if segs[0].DrainDelay < 500*time.Millisecond {
		t.Fatalf("expected seg[0] DrainDelay >= 500ms, got %v", segs[0].DrainDelay)
	}
	if len(segs[1].Data) > escposMaxTextSegSize {
		t.Fatalf("expected seg[1] <= %d bytes, got %d", escposMaxTextSegSize, len(segs[1].Data))
	}
	if segs[1].DrainDelay != 0 {
		t.Fatalf("expected final seg DrainDelay == 0, got %v", segs[1].DrainDelay)
	}
	if !bytes.HasSuffix(segs[1].Data, cut) {
		t.Fatalf("expected seg[1] to end with GS V B 3 cut suffix")
	}

	seg1Lines := extractPrintableESCPOSLines(segs[1].Data)
	seg1Text := strings.Join(seg1Lines, "\n")
	for _, want := range []string{
		"Telp: 087862573069",
		"No. Trx",
		"#TXea1c66cb72bf0b58",
		"1 x Rp 5.000",
		"TOTAL",
		"Terima kasih atas kunjungan Anda",
		"Barakallahu fiikum.",
	} {
		if !strings.Contains(seg1Text, want) {
			t.Fatalf("expected seg[1] text to contain %q, got:\n%s", want, seg1Text)
		}
	}
	if strings.Contains(seg1Text, "Anda!") {
		t.Fatalf("unexpected orphan 'Anda!' in default footer:\n%s", seg1Text)
	}

	// 2. 30-item receipt with default logo -> >2 segments, text segs <= 768 bytes
	var manyItems []ESCPOSItem
	subtotal := 0
	for i := 1; i <= 30; i++ {
		price := 1000 + i*100
		manyItems = append(manyItems, ESCPOSItem{
			Name:     fmt.Sprintf("Produk Uji Nomor %02d", i),
			Qty:      1,
			Price:    price,
			Subtotal: price,
		})
		subtotal += price
	}
	longSegs := BuildReceiptESCPOSSegments(ESCPOSReceiptData{
		StoreName:     "B.mart",
		StoreSubtitle: "Masjid Jami' Baiturrahman",
		StoreAddress:  "JALAN TOLE ISKANDAR KM. 03 MEKARJAYA SUKMAJAYA DEPOK",
		StorePhone:    "087862573069",
		LogoData:      "/logo-bmart-thermal.png",
		TxID:          "TX-LONG-30",
		CreatedAt:     "2027-01-02 14:25:00",
		Cashier:       "dimas",
		Items:         manyItems,
		Subtotal:      subtotal,
		GrandTotal:    subtotal,
		PaymentMethod: "CASH",
		AmountPaid:    subtotal,
		ChangeAmount:  0,
	})
	if len(longSegs) <= 2 {
		t.Fatalf("expected >2 segments for 30-item receipt, got %d", len(longSegs))
	}
	var concat bytes.Buffer
	for i, s := range longSegs {
		if i > 0 && len(s.Data) > escposMaxTextSegSize {
			t.Fatalf("text seg[%d] exceeds %d bytes: %d", i, escposMaxTextSegSize, len(s.Data))
		}
		if i < len(longSegs)-1 && s.DrainDelay <= 0 {
			t.Fatalf("intermediate seg[%d] must have DrainDelay > 0", i)
		}
		if i == len(longSegs)-1 && s.DrainDelay != 0 {
			t.Fatalf("final seg[%d] must have DrainDelay == 0, got %v", i, s.DrainDelay)
		}
		concat.Write(s.Data)
	}
	longLines := extractPrintableESCPOSLines(concat.Bytes())
	for i, ln := range longLines {
		if len(ln) > escposCols {
			t.Fatalf("long receipt line %d exceeds %d cols (%d): %q", i, escposCols, len(ln), ln)
		}
	}
	longText := strings.Join(longLines, "\n")
	for i := 1; i <= 30; i++ {
		want := fmt.Sprintf("Produk Uji Nomor %02d", i)
		if !strings.Contains(longText, want) {
			t.Fatalf("long receipt missing item %q", want)
		}
	}

	// 3. Receipt with LogoData: "none" -> seg[0] starts with ESC @ and has no GS v 0
	noLogoSegs := BuildReceiptESCPOSSegments(ESCPOSReceiptData{
		StoreName:     "B.mart",
		StorePhone:    "087862573069",
		LogoData:      "none",
		TxID:          "TX-NOLOGO",
		CreatedAt:     "2027-01-02 14:25:00",
		Cashier:       "dimas",
		Items:         []ESCPOSItem{{Name: "Vit 600ml", Qty: 1, Price: 1885, Subtotal: 1885}},
		Subtotal:      1885,
		GrandTotal:    1885,
		PaymentMethod: "CASH",
		AmountPaid:    5000,
		ChangeAmount:  3115,
	})
	if len(noLogoSegs) == 0 {
		t.Fatalf("expected at least 1 segment for no-logo receipt")
	}
	if !bytes.HasPrefix(noLogoSegs[0].Data, []byte{0x1B, 0x40}) {
		t.Fatalf("expected no-logo seg[0] to start with ESC @")
	}
	for i, s := range noLogoSegs {
		if bytes.Contains(s.Data, gsV0) {
			t.Fatalf("unexpected GS v 0 raster header in no-logo seg[%d]", i)
		}
	}
}

func TestBuildReceiptESCPOS_CashDrawerKick(t *testing.T) {
	cut := []byte{0x1D, 0x56, 0x42, 0x03}

	// 1. OpenCashDrawer: true -> kick bytes immediately before cut, no stray printable chars
	rawOpen := BuildReceiptESCPOS(ESCPOSReceiptData{
		StoreName:      "B.mart",
		LogoData:       "none",
		TxID:           "TX-DRAWER-1",
		CreatedAt:      "2027-01-02 14:25:00",
		Cashier:        "dimas",
		Items:          []ESCPOSItem{{Name: "Vit 600ml", Qty: 1, Price: 2000, Subtotal: 2000}},
		Subtotal:       2000,
		GrandTotal:     2000,
		PaymentMethod:  "CASH",
		AmountPaid:     5000,
		ChangeAmount:   3000,
		OpenCashDrawer: true,
	})
	wantTail := append(append([]byte{}, escposCashDrawerKick...), cut...)
	if !bytes.HasSuffix(rawOpen, wantTail) {
		t.Fatalf("expected ESC p kick immediately before GS V B 3 cut, got tail %x", rawOpen[len(rawOpen)-len(wantTail):])
	}
	for _, ln := range extractPrintableESCPOSLines(rawOpen) {
		if strings.Contains(ln, "p2") || strings.Contains(ln, "2\xfa") {
			t.Fatalf("stray drawer kick bytes leaked into printable line: %q", ln)
		}
	}

	// 2. OpenCashDrawer: false -> no ESC p sequence
	rawClosed := BuildReceiptESCPOS(ESCPOSReceiptData{
		StoreName:      "B.mart",
		LogoData:       "none",
		TxID:           "TX-DRAWER-0",
		CreatedAt:      "2027-01-02 14:25:00",
		Cashier:        "dimas",
		Items:          []ESCPOSItem{{Name: "Vit 600ml", Qty: 1, Price: 2000, Subtotal: 2000}},
		Subtotal:       2000,
		GrandTotal:     2000,
		PaymentMethod:  "QRIS",
		OpenCashDrawer: false,
	})
	if bytes.Contains(rawClosed, []byte{0x1B, 0x70}) {
		t.Fatalf("unexpected ESC p cash drawer kick when OpenCashDrawer=false")
	}

	// 3. Standalone kick helper
	wantKick := append([]byte{0x1B, 0x40}, escposCashDrawerKick...)
	if got := BuildCashDrawerKickESCPOS(); !bytes.Equal(got, wantKick) {
		t.Fatalf("unexpected BuildCashDrawerKickESCPOS(): got %x, want %x", got, wantKick)
	}
}
