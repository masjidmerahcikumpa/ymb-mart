package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func setupPOSFlowTestDB(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	origDB := db

	mockDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open sqlite memory db: %v", err)
	}
	mockDB.SetMaxOpenConns(1)
	if _, err := mockDB.Exec("PRAGMA foreign_keys = ON;"); err != nil {
		t.Fatalf("failed to enable foreign keys: %v", err)
	}

	schema := `
		CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			password TEXT NOT NULL,
			display_name TEXT DEFAULT '',
			role TEXT DEFAULT 'kasir',
			active INTEGER DEFAULT 1
		);
		CREATE TABLE products (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sku TEXT UNIQUE NOT NULL,
			planogram TEXT DEFAULT '',
			name TEXT NOT NULL,
			price INTEGER DEFAULT 0,
			cost INTEGER DEFAULT 0,
			category TEXT DEFAULT 'Umum',
			stock INTEGER DEFAULT 0,
			reserved_stock INTEGER DEFAULT 0,
			unit TEXT DEFAULT 'pcs',
			barcode TEXT DEFAULT '',
			promo_price INTEGER DEFAULT 0,
			promo_active INTEGER DEFAULT 0,
			tax_rate REAL DEFAULT -1,
			min_stock INTEGER DEFAULT 0,
			active INTEGER DEFAULT 1,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE shifts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			shift_name TEXT NOT NULL,
			cashier TEXT NOT NULL,
			opened_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			closed_at TIMESTAMP DEFAULT NULL,
			opening_cash INTEGER DEFAULT 0,
			closing_cash INTEGER DEFAULT 0,
			expected_cash INTEGER DEFAULT 0,
			cash_sales INTEGER DEFAULT 0,
			cash_in INTEGER DEFAULT 0,
			cash_out INTEGER DEFAULT 0,
			cash_discrepancy INTEGER DEFAULT 0,
			total_sales INTEGER DEFAULT 0,
			total_tx INTEGER DEFAULT 0,
			status TEXT DEFAULT 'open',
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE cash_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			shift_id INTEGER,
			type TEXT NOT NULL,
			amount INTEGER DEFAULT 0,
			description TEXT DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE transactions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			tx_id TEXT UNIQUE NOT NULL,
			shift_id INTEGER,
			total INTEGER DEFAULT 0,
			discount INTEGER DEFAULT 0,
			tax INTEGER DEFAULT 0,
			grand_total INTEGER DEFAULT 0,
			payment TEXT DEFAULT 'CASH',
			amount_paid INTEGER DEFAULT 0,
			change_amount INTEGER DEFAULT 0,
			customer_name TEXT DEFAULT '',
			member_id TEXT DEFAULT NULL,
			cashier TEXT DEFAULT 'kasir',
			notes TEXT DEFAULT '',
			status TEXT DEFAULT 'completed',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE tx_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			tx_id TEXT NOT NULL,
			product_id INTEGER,
			name TEXT NOT NULL,
			qty INTEGER DEFAULT 1,
			price INTEGER DEFAULT 0,
			discount INTEGER DEFAULT 0,
			subtotal INTEGER DEFAULT 0,
			notes TEXT DEFAULT '',
			override_price INTEGER DEFAULT 0,
			override_manager TEXT DEFAULT '',
			override_reason TEXT DEFAULT ''
		);
		CREATE TABLE inventory_movements (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			product_id INTEGER NOT NULL,
			movement_type TEXT NOT NULL,
			quantity INTEGER NOT NULL,
			stock_before INTEGER NOT NULL,
			stock_after INTEGER NOT NULL,
			reference_type TEXT DEFAULT '',
			reference_id TEXT DEFAULT '',
			source TEXT NOT NULL DEFAULT 'manual',
			reason TEXT DEFAULT '',
			user TEXT DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending',
			FOREIGN KEY (product_id) REFERENCES products(id)
		);
		CREATE TABLE members (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			member_id TEXT UNIQUE NOT NULL,
			name TEXT NOT NULL,
			phone TEXT DEFAULT '',
			email TEXT DEFAULT '',
			points INTEGER DEFAULT 0,
			tier TEXT DEFAULT 'basic',
			active INTEGER DEFAULT 1,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE holds (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			hold_id TEXT UNIQUE NOT NULL,
			items_json TEXT NOT NULL,
			customer_name TEXT DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		);
		CREATE TABLE audit_log (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			action TEXT NOT NULL,
			entity TEXT DEFAULT '',
			entity_id TEXT DEFAULT '',
			user TEXT DEFAULT '',
			details TEXT DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE stock_opname_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			status TEXT DEFAULT 'open'
		);
		CREATE TABLE stock_opname_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id INTEGER NOT NULL,
			product_id INTEGER NOT NULL
		);
		CREATE TABLE idempotency_keys (
			key TEXT PRIMARY KEY,
			action TEXT NOT NULL,
			response_json TEXT NOT NULL,
			payload_hash TEXT NOT NULL DEFAULT '',
			status_code INTEGER DEFAULT 200,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			expires_at TIMESTAMP NOT NULL
		);
		CREATE TABLE online_orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_no TEXT UNIQUE NOT NULL,
			status TEXT DEFAULT 'pending_payment',
			payment_status TEXT DEFAULT 'unpaid',
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending'
		);
	`
	if _, err := mockDB.Exec(schema); err != nil {
		t.Fatalf("failed to create pos flow schema: %v", err)
	}

	db = mockDB
	cleanup := func() {
		mockDB.Close()
		db = origDB
	}
	return mockDB, cleanup
}

func makeSignedRequest(method, url string, body any, token string) *http.Request {
	var bodyReader *bytes.Reader
	if body != nil {
		raw, _ := json.Marshal(body)
		bodyReader = bytes.NewReader(raw)
	} else {
		bodyReader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, url, bodyReader)
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		if method != "GET" && method != "HEAD" && method != "OPTIONS" {
			req.Header.Set("X-CSRF-Token", generateCSRFToken(token))
		}
	}
	return req
}

func TestPOSFlow_ETransAndInfaqCheckout_AndVoidReversal(t *testing.T) {
	mockDB, cleanup := setupPOSFlowTestDB(t)
	defer cleanup()

	mockDB.Exec(`INSERT INTO users (username, password, display_name, role) VALUES ('admin', 'x', 'Admin Utama', 'admin'), ('kasir1', 'x', 'Kasir Pagi', 'kasir')`)
	mockDB.Exec(`INSERT INTO products (id, sku, name, price, cost, category, stock, active) VALUES (1, 'IND-001', 'Indomie Goreng', 3500, 2800, 'Makanan', 10, 1)`)
	mockDB.Exec(`INSERT INTO members (member_id, name, phone, points, active) VALUES ('MBR-001', 'Pak Ahmad', '08123456', 0, 1)`)
	mockDB.Exec(`INSERT INTO settings (key, value) VALUES ('etrans_admin_fee', '1500')`)
	res, err := mockDB.Exec(`INSERT INTO shifts (shift_name, cashier, opening_cash, status) VALUES ('Shift 1', 'kasir1', 500000, 'open')`)
	if err != nil {
		t.Fatal(err)
	}
	shiftID, _ := res.LastInsertId()

	kasirTok := "tok-posflow-kasir1"
	adminTok := "tok-posflow-admin"
	sessionsMu.Lock()
	sessions[kasirTok] = &session{role: "kasir", username: "kasir1", expiresAt: time.Now().Add(time.Hour)}
	sessions[adminTok] = &session{role: "admin", username: "admin", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer func() {
		deleteSession(kasirTok)
		deleteSession(adminTok)
	}()

	mux := setupRouter()

	// Checkout combining physical item (2 x 3500 = 7000) + virtual E-Trans (product_id=0, 11500) + Infaq (1000)
	payload := map[string]any{
		"items": []map[string]any{
			{"product_id": 1, "name": "Indomie Goreng", "qty": 2, "price": 3500, "discount": 0, "subtotal": 7000},
			{"product_id": 0, "name": "E-Trans Pulsa Telkomsel 10.000 (081234567890)", "qty": 1, "price": 11500, "discount": 0, "subtotal": 11500},
		},
		"total":         18500,
		"discount":      0,
		"tax":           0,
		"infaq":         1000,
		"grand_total":   19500,
		"payment":       "CASH",
		"amount_paid":   20000,
		"change_amount": 500,
		"customer_name": "Pak Ahmad",
		"member_id":     "MBR-001",
		"cashier":       "kasir1",
		"shift_id":      shiftID,
	}

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, makeSignedRequest("POST", "/api/checkout", payload, kasirTok))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected checkout 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var checkoutResp struct {
		TxID       string `json:"tx_id"`
		GrandTotal int    `json:"grand_total"`
		Infaq      int    `json:"infaq"`
		Change     int    `json:"change_amount"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &checkoutResp); err != nil {
		t.Fatal(err)
	}
	if checkoutResp.GrandTotal != 19500 || checkoutResp.Infaq != 1000 || checkoutResp.Change != 500 {
		t.Fatalf("unexpected checkout response totals: %+v", checkoutResp)
	}

	// Verify stock deducted cleanly (10 -> 8) and member points added (19500/1000 = 19)
	var stock, points, cashSales int
	mockDB.QueryRow("SELECT stock FROM products WHERE id=1").Scan(&stock)
	mockDB.QueryRow("SELECT points FROM members WHERE member_id='MBR-001'").Scan(&points)
	mockDB.QueryRow("SELECT cash_sales FROM shifts WHERE id=?", shiftID).Scan(&cashSales)
	if stock != 8 || points != 19 || cashSales != 19500 {
		t.Fatalf("unexpected DB state after checkout: stock=%d points=%d cashSales=%d", stock, points, cashSales)
	}

	// Verify E-Trans report counts only the E-Trans item (ignoring Infaq & physical item)
	rrETrans := httptest.NewRecorder()
	mux.ServeHTTP(rrETrans, makeSignedRequest("GET", "/api/reports/etrans", nil, adminTok))
	if rrETrans.Code != http.StatusOK {
		t.Fatalf("expected 200 on etrans report, got %d", rrETrans.Code)
	}
	var etReport ETransSummaryReport
	if err := json.Unmarshal(rrETrans.Body.Bytes(), &etReport); err != nil {
		t.Fatal(err)
	}
	if etReport.TotalTx != 1 || etReport.TotalGMV != 11500 || etReport.TotalAdminFee != 1500 || etReport.TotalNominal != 10000 {
		t.Fatalf("unexpected etrans report: %+v", etReport)
	}

	// Verify Void Transaction succeeds even with virtual product_id=0 items + FK enabled
	rrVoid := httptest.NewRecorder()
	mux.ServeHTTP(rrVoid, makeSignedRequest("POST", "/api/transactions/"+checkoutResp.TxID+"/void", nil, adminTok))
	if rrVoid.Code != http.StatusOK {
		t.Fatalf("expected void 200, got %d: %s", rrVoid.Code, rrVoid.Body.String())
	}

	mockDB.QueryRow("SELECT stock FROM products WHERE id=1").Scan(&stock)
	mockDB.QueryRow("SELECT points FROM members WHERE member_id='MBR-001'").Scan(&points)
	mockDB.QueryRow("SELECT cash_sales FROM shifts WHERE id=?", shiftID).Scan(&cashSales)
	if stock != 10 || points != 0 || cashSales != 0 {
		t.Fatalf("unexpected DB state after void: stock=%d points=%d cashSales=%d", stock, points, cashSales)
	}
}

func TestPOSFlow_CashierCashInDropAndLiveShiftSummary(t *testing.T) {
	mockDB, cleanup := setupPOSFlowTestDB(t)
	defer cleanup()

	mockDB.Exec(`INSERT INTO users (username, password, display_name, role) VALUES ('kasir1', 'x', 'Kasir 1', 'kasir'), ('kasir2', 'x', 'Kasir 2', 'kasir')`)
	res, _ := mockDB.Exec(`INSERT INTO shifts (shift_name, cashier, opening_cash, status) VALUES ('Shift 1', 'kasir1', 500000, 'open')`)
	shiftID, _ := res.LastInsertId()

	k1Tok := "tok-cash-k1"
	k2Tok := "tok-cash-k2"
	sessionsMu.Lock()
	sessions[k1Tok] = &session{role: "kasir", username: "kasir1", expiresAt: time.Now().Add(time.Hour)}
	sessions[k2Tok] = &session{role: "kasir", username: "kasir2", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer func() {
		deleteSession(k1Tok)
		deleteSession(k2Tok)
	}()

	mux := setupRouter()

	// 1. Cashier1 records Cash In & Cash Drop on own open shift (must return 200, not 401)
	rrIn := httptest.NewRecorder()
	mux.ServeHTTP(rrIn, makeSignedRequest("POST", "/api/cash/in", map[string]any{
		"shift_id": shiftID, "amount": 100000, "description": "Uang receh",
	}, k1Tok))
	if rrIn.Code != http.StatusOK {
		t.Fatalf("expected 200 for cashier cash in, got %d: %s", rrIn.Code, rrIn.Body.String())
	}

	rrDrop := httptest.NewRecorder()
	mux.ServeHTTP(rrDrop, makeSignedRequest("POST", "/api/cash/drop", map[string]any{
		"shift_id": shiftID, "amount": 50000, "description": "Setor awal",
	}, k1Tok))
	if rrDrop.Code != http.StatusOK {
		t.Fatalf("expected 200 for cashier cash drop, got %d: %s", rrDrop.Code, rrDrop.Body.String())
	}

	// 2. Cashier2 cannot mutate Cashier1's shift (must return 403)
	rrOther := httptest.NewRecorder()
	mux.ServeHTTP(rrOther, makeSignedRequest("POST", "/api/cash/in", map[string]any{
		"shift_id": shiftID, "amount": 10000, "description": "Unauthorized tamper",
	}, k2Tok))
	if rrOther.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for other cashier mutating shift, got %d", rrOther.Code)
	}

	// 3. GET /api/shifts/current must return live cash_in, cash_out, expected_cash
	rrCur := httptest.NewRecorder()
	mux.ServeHTTP(rrCur, makeSignedRequest("GET", "/api/shifts/current", nil, k1Tok))
	if rrCur.Code != http.StatusOK {
		t.Fatalf("expected 200 for current shift, got %d", rrCur.Code)
	}
	var cur Shift
	if err := json.Unmarshal(rrCur.Body.Bytes(), &cur); err != nil {
		t.Fatal(err)
	}
	if cur.CashIn != 100000 || cur.CashOut != 50000 || cur.ExpectedCash != 550000 {
		t.Fatalf("unexpected live shift summary: %+v", cur)
	}

	// 4. Closing shift with 550000 actual cash yields 0 discrepancy
	rrClose := httptest.NewRecorder()
	mux.ServeHTTP(rrClose, makeSignedRequest("POST", "/api/shifts/close", map[string]any{
		"actual_cash": 550000, "notes": "Pas",
	}, k1Tok))
	if rrClose.Code != http.StatusOK {
		t.Fatalf("expected 200 for shift close, got %d: %s", rrClose.Code, rrClose.Body.String())
	}
	var closeResp map[string]any
	_ = json.Unmarshal(rrClose.Body.Bytes(), &closeResp)
	if int(closeResp["expected"].(float64)) != 550000 || int(closeResp["discrepancy"].(float64)) != 0 {
		t.Fatalf("unexpected shift close result: %v", closeResp)
	}
}

func TestPOSFlow_HoldCartRoundTrip(t *testing.T) {
	_, cleanup := setupPOSFlowTestDB(t)
	defer cleanup()

	kasirTok := "tok-hold-kasir"
	sessionsMu.Lock()
	sessions[kasirTok] = &session{role: "kasir", username: "kasir1", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer deleteSession(kasirTok)

	mux := setupRouter()

	holdPayload := map[string]any{
		"customer_name": "Ibu Baju Biru",
		"items": []map[string]any{
			{"product": map[string]any{"id": 1, "name": "Indomie", "price": 3500}, "qty": 2, "price": 3500, "discount": 0, "subtotal": 7000},
		},
	}

	rrPost := httptest.NewRecorder()
	mux.ServeHTTP(rrPost, makeSignedRequest("POST", "/api/hold", holdPayload, kasirTok))
	if rrPost.Code != http.StatusOK {
		t.Fatalf("expected 200 saving hold, got %d: %s", rrPost.Code, rrPost.Body.String())
	}
	var postRes struct {
		ID int `json:"id"`
	}
	_ = json.Unmarshal(rrPost.Body.Bytes(), &postRes)

	rrGet := httptest.NewRecorder()
	mux.ServeHTTP(rrGet, makeSignedRequest("GET", "/api/hold", nil, kasirTok))
	if rrGet.Code != http.StatusOK {
		t.Fatalf("expected 200 listing holds, got %d", rrGet.Code)
	}
	var holds []struct {
		ID           int               `json:"id"`
		CustomerName string            `json:"customer_name"`
		Items        []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(rrGet.Body.Bytes(), &holds); err != nil {
		t.Fatal(err)
	}
	if len(holds) != 1 || len(holds[0].Items) != 1 || holds[0].CustomerName != "Ibu Baju Biru" {
		t.Fatalf("unexpected hold response structure: %s", rrGet.Body.String())
	}

	rrDel := httptest.NewRecorder()
	mux.ServeHTTP(rrDel, makeSignedRequest("DELETE", "/api/holds/"+jsonIntStr(postRes.ID), nil, kasirTok))
	if rrDel.Code != http.StatusOK {
		t.Fatalf("expected 200 deleting hold, got %d", rrDel.Code)
	}
}

func jsonIntStr(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
