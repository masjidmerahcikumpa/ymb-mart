package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func extractPrintableESCPOSLines(raw []byte) []string {
	var lines []string
	var cur bytes.Buffer
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		if b == 0x1B {
			// ESC @ (2 bytes), ESC a n (3 bytes), ESC E n (3 bytes)
			if i+1 < len(raw) && raw[i+1] == 0x40 {
				i += 1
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
