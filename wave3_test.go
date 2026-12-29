package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func setupWave3HTTPDB(t *testing.T) (*sql.DB, string, string, func()) {
	t.Helper()
	origDB := db
	origCloud := cloudDB

	d, err := sql.Open("sqlite", ":memory:?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	d.SetMaxOpenConns(1)

	stmts := []string{
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE active_sessions (token TEXT PRIMARY KEY, role TEXT NOT NULL, username TEXT NOT NULL, expires_at TIMESTAMP NOT NULL)`,
		`CREATE TABLE audit_log (id INTEGER PRIMARY KEY AUTOINCREMENT, action TEXT, entity TEXT, entity_id TEXT, user TEXT, details TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, password TEXT, display_name TEXT, role TEXT, active INTEGER DEFAULT 1, password_changed INTEGER DEFAULT 1, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE products (id INTEGER PRIMARY KEY AUTOINCREMENT, sku TEXT UNIQUE, planogram TEXT DEFAULT '', name TEXT, description TEXT DEFAULT '', price INTEGER DEFAULT 0, cost INTEGER DEFAULT 0, category TEXT DEFAULT 'Umum', stock INTEGER DEFAULT 0, reserved_stock INTEGER DEFAULT 0, min_stock INTEGER DEFAULT 0, unit TEXT DEFAULT 'pcs', barcode TEXT DEFAULT '', promo_price INTEGER DEFAULT 0, promo_active INTEGER DEFAULT 0, tax_rate REAL DEFAULT -1, image_url TEXT DEFAULT '', active INTEGER DEFAULT 1, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE members (id INTEGER PRIMARY KEY AUTOINCREMENT, member_id TEXT UNIQUE, name TEXT, phone TEXT, email TEXT DEFAULT '', points INTEGER DEFAULT 0, tier TEXT DEFAULT 'basic', active INTEGER DEFAULT 1, pin_hash TEXT DEFAULT '', created_at TEXT DEFAULT CURRENT_TIMESTAMP, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE shifts (id INTEGER PRIMARY KEY AUTOINCREMENT, shift_name TEXT, cashier TEXT, opened_at TEXT, closed_at TEXT, opening_cash INTEGER DEFAULT 0, closing_cash INTEGER DEFAULT 0, expected_cash INTEGER DEFAULT 0, cash_sales INTEGER DEFAULT 0, cash_in INTEGER DEFAULT 0, cash_out INTEGER DEFAULT 0, cash_discrepancy INTEGER DEFAULT 0, total_sales INTEGER DEFAULT 0, total_tx INTEGER DEFAULT 0, status TEXT DEFAULT 'open', sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE cash_log (id INTEGER PRIMARY KEY AUTOINCREMENT, shift_id INTEGER, type TEXT, amount INTEGER, description TEXT, created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE transactions (id INTEGER PRIMARY KEY AUTOINCREMENT, tx_id TEXT UNIQUE, shift_id INTEGER, total INTEGER, discount INTEGER, tax INTEGER, grand_total INTEGER, payment TEXT, amount_paid INTEGER, change_amount INTEGER, customer_name TEXT, member_id TEXT, cashier TEXT, notes TEXT, status TEXT DEFAULT 'completed', created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE tx_items (id INTEGER PRIMARY KEY AUTOINCREMENT, tx_id TEXT, product_id INTEGER, name TEXT, qty INTEGER, price INTEGER, discount INTEGER, subtotal INTEGER, notes TEXT, override_price INTEGER DEFAULT 0, override_manager TEXT DEFAULT '', override_reason TEXT DEFAULT '')`,
		`CREATE TABLE inventory_movements (id INTEGER PRIMARY KEY AUTOINCREMENT, product_id INTEGER, movement_type TEXT, quantity INTEGER, stock_before INTEGER, stock_after INTEGER, reference_type TEXT, reference_id TEXT, source TEXT, reason TEXT, user TEXT, created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE stock_opname_sessions (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT, opname_date TEXT, notes TEXT, created_by TEXT, status TEXT, closed_at TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE stock_opname_items (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id INTEGER, product_id INTEGER, system_qty INTEGER, physical_qty INTEGER, difference INTEGER, scanned_at TEXT, user TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE idempotency_keys (key TEXT PRIMARY KEY, response_json TEXT, status_code INTEGER, expires_at TEXT)`,
	}
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("exec schema %s: %v", s, err)
		}
	}

	db = d
	cloudDB = nil

	adminToken := "w3-admin-tok"
	sessionsMu.Lock()
	sessions[adminToken] = &session{
		role:      "admin",
		username:  "admin",
		expiresAt: time.Now().Add(time.Hour),
	}
	sessionsMu.Unlock()
	_, _ = d.Exec(`INSERT INTO active_sessions (token, role, username, expires_at) VALUES (?, 'admin', 'admin', ?)`,
		adminToken, time.Now().Add(time.Hour).Format("2006-01-02 15:04:05"))

	csrf := generateCSRFToken(adminToken)

	cleanup := func() {
		sessionsMu.Lock()
		delete(sessions, adminToken)
		sessionsMu.Unlock()
		d.Close()
		db = origDB
		cloudDB = origCloud
	}
	return d, adminToken, csrf, cleanup
}

func TestWave3_SyncMembersOrdersSettingsNoDoubleDeductAndFKReconcile(t *testing.T) {
	origDB := db
	origCloud := cloudDB
	defer func() {
		db = origDB
		cloudDB = origCloud
	}()

	cloud := initTwoWaySyncTestSchema(t)
	local := initTwoWaySyncTestSchema(t)
	defer cloud.Close()
	defer local.Close()

	// Enable FK enforcement on cloud to prove product ID reconciliation does not fail FK checks
	_, _ = cloud.Exec(`PRAGMA foreign_keys = ON`)

	cloudDB = cloud
	db = local

	// 1. Members push with created_at & pin_hash + pull back
	_, err := local.Exec(`INSERT INTO members (member_id, name, phone, email, points, tier, active, pin_hash, created_at, sync_status)
		VALUES ('YMB-W3-01', 'Budi', '08123456789', 'budi@test.id', 10, 'silver', 1, '$2a$10$hashvalue', '2026-12-20 10:00:00', 'pending')`)
	if err != nil {
		t.Fatalf("seed local member: %v", err)
	}

	// 2. Online order with GPS, push_token, items & customer_push_tokens
	_, err = local.Exec(`INSERT INTO online_orders (order_no, member_id, customer_name, customer_phone, fulfillment_type, address_text, delivery_lat, delivery_lng, status, items_subtotal, delivery_fee, discount_amount, infaq_amount, total_amount, payment_method, payment_reference, payment_status, shopper_notes, driver_name, driver_phone, eta_minutes, expires_at, push_token, created_at, updated_at, sync_status)
		VALUES ('ORD-W3-01', 'YMB-W3-01', 'Budi', '08123456789', 'delivery', 'Jl. Masjid', -6.39, 106.82, 'pending_payment', 10000, 5000, 0, 0, 15000, 'QRIS', '', 'unpaid', '', '', '', 20, '2026-12-30T00:00:00Z', 'ExponentPushToken[abc]', '2026-12-27 10:00:00', '2026-12-27 10:00:00', 'pending')`)
	if err != nil {
		t.Fatalf("seed local online order: %v", err)
	}
	_, _ = local.Exec(`INSERT INTO online_order_items (order_id, order_no, product_id, product_name, price, qty, subtotal, shopper_note) VALUES (1, 'ORD-W3-01', 1, 'Kopi', 5000, 2, 10000, '')`)
	_, _ = local.Exec(`INSERT INTO customer_push_tokens (customer_phone, push_token, device_name, updated_at) VALUES ('08123456789', 'ExponentPushToken[abc]', 'Android Test', '2026-12-27 10:00:00')`)

	// 3. Settings 2-way: local has pending edit; cloud has stale value
	_, _ = cloud.Exec(`INSERT INTO settings (key, value, sync_status) VALUES ('store_name', 'Old Cloud Name', 'synced')`)
	_, _ = local.Exec(`INSERT INTO settings (key, value, sync_status) VALUES ('store_name', 'YMB Mart Baru', 'pending')`)

	// 4. Product edited locally (pending) + sold offline (transaction pending) -> must NOT double-deduct stock on cloud!
	// Also test FK-safe ID reconciliation: cloud has SKU-RECON at ID=50, local has SKU-RECON at ID=1
	_, _ = cloud.Exec(`INSERT INTO products (id, sku, name, price, cost, stock, reserved_stock, active, sync_status) VALUES (50, 'SKU-RECON', 'Teh Botol', 5000, 3000, 10, 0, 1, 'synced')`)
	_, _ = local.Exec(`INSERT INTO products (id, sku, name, price, cost, stock, reserved_stock, active, sync_status) VALUES (1, 'SKU-RECON', 'Teh Botol', 5000, 3000, 8, 2, 1, 'pending')`)
	_, _ = local.Exec(`INSERT INTO shifts (id, shift_name, cashier, opened_at, opening_cash, cash_in, total_sales, total_tx, status, sync_status) VALUES (1, 'Pagi', 'kasirA', '2026-12-27 07:00:00', 100000, 25000, 10000, 1, 'open', 'pending')`)
	_, _ = local.Exec(`INSERT INTO cash_log (shift_id, type, amount, description, created_at, sync_status) VALUES (1, 'cash_in', 25000, 'Modal tambah', '2026-12-27 07:05:00', 'pending')`)
	_, _ = local.Exec(`INSERT INTO transactions (tx_id, shift_id, total, discount, tax, grand_total, payment, amount_paid, change_amount, customer_name, cashier, notes, status, created_at, sync_status) VALUES ('TX-W3-01', 1, 10000, 0, 0, 10000, 'CASH', 10000, 0, 'Umum', 'kasirA', '', 'completed', '2026-12-27 08:00:00', 'pending')`)
	_, _ = local.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes, override_price, override_manager, override_reason) VALUES ('TX-W3-01', 1, 'Teh Botol', 2, 4500, 0, 9000, '', 4500, 'admin', 'Kemasan penyok')`)

	// Push products first (returns pushedProductIDs)
	pushedPIDs, err := pushLocalProductsToCloud()
	if err != nil {
		t.Fatalf("pushLocalProductsToCloud: %v", err)
	}
	// Push transactions with pushedPIDs
	if err := pushLocalTransactionsToCloud(pushedPIDs); err != nil {
		t.Fatalf("pushLocalTransactionsToCloud (1): %v", err)
	}

	// Simulate status change & re-push -> online_order_items must NOT duplicate
	_, _ = local.Exec(`UPDATE online_orders SET status = 'awaiting_verification', sync_status = 'pending' WHERE order_no = 'ORD-W3-01'`)
	if err := pushLocalTransactionsToCloud(pushedPIDs); err != nil {
		t.Fatalf("pushLocalTransactionsToCloud (2): %v", err)
	}

	// Verify member synced with created_at and pin_hash
	var cPin, cCreated string
	if err := cloud.QueryRow(`SELECT pin_hash, created_at FROM members WHERE member_id = 'YMB-W3-01'`).Scan(&cPin, &cCreated); err != nil {
		t.Fatalf("query cloud member: %v", err)
	}
	if cPin != "$2a$10$hashvalue" || cCreated == "" {
		t.Fatalf("unexpected cloud member pin_hash=%q created_at=%q", cPin, cCreated)
	}

	// Verify online_order_items NOT duplicated + GPS & push_token synced
	var orderItemCount int
	_ = cloud.QueryRow(`SELECT COUNT(*) FROM online_order_items WHERE order_no = 'ORD-W3-01'`).Scan(&orderItemCount)
	if orderItemCount != 1 {
		t.Fatalf("expected 1 online_order_item on cloud (no duplication), got %d", orderItemCount)
	}
	var lat, lng float64
	var pToken string
	_ = cloud.QueryRow(`SELECT delivery_lat, delivery_lng, push_token FROM online_orders WHERE order_no = 'ORD-W3-01'`).Scan(&lat, &lng, &pToken)
	if lat != -6.39 || lng != 106.82 || pToken != "ExponentPushToken[abc]" {
		t.Fatalf("unexpected cloud online order geo/token: lat=%v lng=%v token=%q", lat, lng, pToken)
	}
	var tokenRows int
	_ = cloud.QueryRow(`SELECT COUNT(*) FROM customer_push_tokens WHERE push_token = 'ExponentPushToken[abc]'`).Scan(&tokenRows)
	if tokenRows != 1 {
		t.Fatalf("expected 1 customer_push_token on cloud, got %d", tokenRows)
	}

	// Verify settings pushed to cloud
	var cStoreName string
	_ = cloud.QueryRow(`SELECT value FROM settings WHERE key = 'store_name'`).Scan(&cStoreName)
	if cStoreName != "YMB Mart Baru" {
		t.Fatalf("expected cloud store_name='YMB Mart Baru', got %q", cStoreName)
	}

	// Verify zero double deduction & reserved_stock synced (stock=8, NOT 6!)
	var cStock, cReserved int
	_ = cloud.QueryRow(`SELECT stock, reserved_stock FROM products WHERE sku = 'SKU-RECON'`).Scan(&cStock, &cReserved)
	if cStock != 8 || cReserved != 2 {
		t.Fatalf("expected cloud stock=8 reserved=2 (no double deduction), got stock=%d reserved=%d", cStock, cReserved)
	}

	// Verify tx_items override audit columns synced
	var ovrPrice int
	var ovrMgr, ovrReason string
	if err := cloud.QueryRow(`SELECT override_price, override_manager, override_reason FROM tx_items WHERE tx_id = 'TX-W3-01'`).Scan(&ovrPrice, &ovrMgr, &ovrReason); err != nil {
		t.Fatalf("query cloud tx_item override: %v", err)
	}
	if ovrPrice != 4500 || ovrMgr != "admin" || ovrReason != "Kemasan penyok" {
		t.Fatalf("unexpected override audit cols: %d %q %q", ovrPrice, ovrMgr, ovrReason)
	}

	// Verify cloud shift_id matches remapped shift
	var cShiftID, cTxShiftID, cLogShiftID, cCashIn int
	_ = cloud.QueryRow(`SELECT id, cash_in FROM shifts WHERE cashier = 'kasirA'`).Scan(&cShiftID, &cCashIn)
	_ = cloud.QueryRow(`SELECT shift_id FROM transactions WHERE tx_id = 'TX-W3-01'`).Scan(&cTxShiftID)
	_ = cloud.QueryRow(`SELECT shift_id FROM cash_log WHERE description = 'Modal tambah'`).Scan(&cLogShiftID)
	if cCashIn != 25000 || cTxShiftID != cShiftID || cLogShiftID != cShiftID {
		t.Fatalf("shift remap mismatch: shift=%d txShift=%d logShift=%d cash_in=%d", cShiftID, cTxShiftID, cLogShiftID, cCashIn)
	}

	// Verify pull preserves locally pending settings edit
	_, _ = local.Exec(`UPDATE settings SET value = 'Local Pending Override', sync_status = 'pending' WHERE key = 'store_name'`)
	if err := pullMasterDataFromCloud(); err != nil {
		t.Fatalf("pullMasterDataFromCloud: %v", err)
	}
	var lStoreName string
	_ = local.QueryRow(`SELECT value FROM settings WHERE key = 'store_name'`).Scan(&lStoreName)
	if lStoreName != "Local Pending Override" {
		t.Fatalf("pull overwrote pending local setting: got %q", lStoreName)
	}
}

func TestWave3_CheckoutPPN_LineNominal_SalesTrendWIB_AddProductPromo(t *testing.T) {
	d, adminTok, csrf, cleanup := setupWave3HTTPDB(t)
	defer cleanup()

	// Seed PPN = 11%
	_, _ = d.Exec(`INSERT INTO settings (key, value, sync_status) VALUES ('ppn_rate', '11', 'synced')`)
	_, _ = d.Exec(`INSERT INTO shifts (shift_name, cashier, opened_at, opening_cash, status, sync_status) VALUES ('Pagi', 'admin', ?, 100000, 'open', 'pending')`, nowWIB().Format("2006-01-02 15:04:05"))

	// W3-03: AddProduct persists promo_price & promo_active
	addProdBody, _ := json.Marshal(map[string]any{
		"sku":          "PROMO-01",
		"name":         "Biskuit Promo",
		"price":        10000,
		"cost":         7000,
		"stock":        20,
		"category":     "Snack",
		"promo_price":  8000,
		"promo_active": 1,
	})
	req := httptest.NewRequest(http.MethodPost, "/api/products", bytes.NewReader(addProdBody))
	req.Header.Set("Authorization", adminTok)
	req.Header.Set("X-CSRF-Token", csrf)
	w := httptest.NewRecorder()
	handleAddProduct(w, req)
	if w.Code != 200 && w.Code != 201 {
		t.Fatalf("handleAddProduct failed %d: %s", w.Code, w.Body.String())
	}
	var prodID, promoPrice, promoActive int
	_ = d.QueryRow(`SELECT id, promo_price, promo_active FROM products WHERE sku = 'PROMO-01'`).Scan(&prodID, &promoPrice, &promoActive)
	if promoPrice != 8000 || promoActive != 1 {
		t.Fatalf("expected promo_price=8000 promo_active=1, got %d / %d", promoPrice, promoActive)
	}

	// W3-02: Checkout with qty=3 at promo Rp8.000 = 24.000, line_nominal discount=4.000 -> net=20.000, PPN 11% = 2.200, grand_total=22.200
	checkoutBody, _ := json.Marshal(map[string]any{
		"items": []map[string]any{
			{
				"product_id":    prodID,
				"name":          "Biskuit Promo",
				"qty":           3,
				"price":         8000,
				"discount":      4000,
				"discount_type": "line_nominal",
				"subtotal":      20000,
			},
		},
		"total":         24000,
		"discount":      0,
		"infaq":         0,
		"grand_total":   22200,
		"payment":       "CASH",
		"amount_paid":   25000,
		"change_amount": 2800,
		"cashier":       "admin",
		"shift_id":      1,
	})
	coReq := httptest.NewRequest(http.MethodPost, "/api/checkout", bytes.NewReader(checkoutBody))
	coReq.Header.Set("Authorization", adminTok)
	coReq.Header.Set("X-CSRF-Token", csrf)
	coW := httptest.NewRecorder()
	handleCheckout(coW, coReq)
	if coW.Code != 200 {
		t.Fatalf("handleCheckout failed %d: %s", coW.Code, coW.Body.String())
	}
	var tax, grandTotal int
	_ = d.QueryRow(`SELECT tax, grand_total FROM transactions LIMIT 1`).Scan(&tax, &grandTotal)
	if tax != 2200 || grandTotal != 22200 {
		t.Fatalf("expected tax=2200 grand_total=22200, got tax=%d grand_total=%d", tax, grandTotal)
	}

	// W3-02: handleSalesTrend uses WIB cutoff and returns today's sale
	trendReq := httptest.NewRequest(http.MethodGet, "/api/sales-trend", nil)
	trendW := httptest.NewRecorder()
	handleSalesTrend(trendW, trendReq)
	if trendW.Code != 200 {
		t.Fatalf("handleSalesTrend failed %d: %s", trendW.Code, trendW.Body.String())
	}
	var trend []map[string]any
	if err := json.Unmarshal(trendW.Body.Bytes(), &trend); err != nil {
		t.Fatalf("decode sales trend: %v", err)
	}
	if len(trend) == 0 {
		t.Fatalf("expected non-empty sales trend for today's WIB tx")
	}
}

func TestWave3_MemberEditDeleteAndCSRF(t *testing.T) {
	d, adminTok, csrf, cleanup := setupWave3HTTPDB(t)
	defer cleanup()

	_, _ = d.Exec(`INSERT INTO members (member_id, name, phone, email, tier, active, sync_status) VALUES ('YMB-100', 'Siti', '08111111111', 'siti@test.id', 'basic', 1, 'synced')`)

	// Build mux snippet matching server.go routing
	adminOnly := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			token := r.Header.Get("Authorization")
			role, ok := validateSession(token)
			if !ok {
				jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
				return
			}
			if role != "admin" {
				jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
				return
			}
			next(w, r)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/members/", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			adminOnly(requireCSRF(handleUpdateMember))(w, r)
		case http.MethodDelete:
			adminOnly(requireCSRF(handleDeleteMember))(w, r)
		default:
			handleGetMember(w, r)
		}
	})

	// Unauthorized PUT must be rejected (401/403)
	unauthReq := httptest.NewRequest(http.MethodPut, "/api/members/YMB-100", bytes.NewReader([]byte(`{"name":"X","phone":"08222"}`)))
	unauthW := httptest.NewRecorder()
	mux.ServeHTTP(unauthW, unauthReq)
	if unauthW.Code != 401 && unauthW.Code != 403 {
		t.Fatalf("expected 401/403 for unauth PUT member, got %d", unauthW.Code)
	}

	// Authorized PUT updates member & sets sync_status='pending'
	updBody := []byte(`{"name":"Siti Aminah","phone":"08122222222","email":"aminah@test.id","tier":"gold"}`)
	updReq := httptest.NewRequest(http.MethodPut, "/api/members/YMB-100", bytes.NewReader(updBody))
	updReq.Header.Set("Authorization", adminTok)
	updReq.Header.Set("X-CSRF-Token", csrf)
	updW := httptest.NewRecorder()
	mux.ServeHTTP(updW, updReq)
	if updW.Code != 200 {
		t.Fatalf("PUT member failed %d: %s", updW.Code, updW.Body.String())
	}
	var name, tier, syncSt string
	_ = d.QueryRow(`SELECT name, tier, sync_status FROM members WHERE member_id = 'YMB-100'`).Scan(&name, &tier, &syncSt)
	if name != "Siti Aminah" || tier != "gold" || syncSt != "pending" {
		t.Fatalf("unexpected member after update: name=%q tier=%q sync=%q", name, tier, syncSt)
	}

	// Authorized DELETE soft-deletes member (active=0, sync_status='pending')
	delReq := httptest.NewRequest(http.MethodDelete, "/api/members/YMB-100", nil)
	delReq.Header.Set("Authorization", adminTok)
	delReq.Header.Set("X-CSRF-Token", csrf)
	delW := httptest.NewRecorder()
	mux.ServeHTTP(delW, delReq)
	if delW.Code != 200 {
		t.Fatalf("DELETE member failed %d: %s", delW.Code, delW.Body.String())
	}
	var active int
	_ = d.QueryRow(`SELECT active, sync_status FROM members WHERE member_id = 'YMB-100'`).Scan(&active, &syncSt)
	if active != 0 || syncSt != "pending" {
		t.Fatalf("expected active=0 sync_status='pending', got active=%d sync=%q", active, syncSt)
	}
}

func TestWave3_UpdaterHardening(t *testing.T) {
	// 1. isAllowedUpdateHost restricts github.com to official repo path
	if !isAllowedUpdateHost("https://github.com/masjidmerahcikumpa/ymb-mart/releases/download/v2.3.0/ymb-mart.exe", defaultUpdateManifestURL) {
		t.Fatalf("expected official repo download URL to be allowed")
	}
	if isAllowedUpdateHost("https://github.com/evil-attacker/fake-repo/releases/download/v9.9.9/ymb-mart.exe", defaultUpdateManifestURL) {
		t.Fatalf("expected non-official GitHub repo URL to be rejected")
	}

	// 2. compareVersions handles pre-release suffix correctly
	if compareVersions("2.2.1-beta", "2.2.1") != -1 {
		t.Fatalf("expected 2.2.1-beta < 2.2.1")
	}
	if compareVersions("2.2.1", "2.2.1-beta") != 1 {
		t.Fatalf("expected 2.2.1 > 2.2.1-beta")
	}
	if compareVersions("2.2.1-alpha", "2.2.1-beta") != -1 {
		t.Fatalf("expected 2.2.1-alpha < 2.2.1-beta")
	}

	// 3. downloadAndVerifyBinary rejects manifest.Size <= 0
	tmpDest := filepath.Join(t.TempDir(), "test.exe")
	manifest := &ReleaseManifest{
		Version:     "2.3.0",
		DownloadURL: "https://github.com/masjidmerahcikumpa/ymb-mart/releases/download/v2.3.0/ymb-mart.exe",
		Size:        0,
		SHA256:      "0000000000000000000000000000000000000000000000000000000000000000",
	}
	if err := downloadAndVerifyBinary(context.Background(), manifest, tmpDest, manifest.SHA256, "amd64"); err == nil {
		t.Fatalf("expected error when manifest.Size <= 0")
	}
}
