package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func setupWave2TestDB(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	origDB := db
	mockDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite memory db: %v", err)
	}
	mockDB.SetMaxOpenConns(1)

	schema := `
		CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE active_sessions (
			token TEXT PRIMARY KEY,
			role TEXT NOT NULL,
			username TEXT NOT NULL,
			expires_at TIMESTAMP NOT NULL
		);
		CREATE TABLE users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT UNIQUE NOT NULL,
			password TEXT NOT NULL,
			display_name TEXT DEFAULT '',
			role TEXT DEFAULT 'kasir',
			active INTEGER DEFAULT 1,
			password_changed INTEGER DEFAULT 1,
			sync_status TEXT DEFAULT 'synced'
		);
		CREATE TABLE products (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			sku TEXT UNIQUE NOT NULL,
			planogram TEXT DEFAULT '',
			name TEXT NOT NULL,
			description TEXT DEFAULT '',
			price INTEGER DEFAULT 0,
			cost INTEGER DEFAULT 0,
			category TEXT DEFAULT 'Umum',
			stock INTEGER DEFAULT 0,
			reserved_stock INTEGER DEFAULT 0,
			min_stock INTEGER DEFAULT 0,
			unit TEXT DEFAULT 'pcs',
			barcode TEXT DEFAULT '',
			promo_price INTEGER DEFAULT 0,
			promo_active INTEGER DEFAULT 0,
			tax_rate REAL DEFAULT -1,
			image_url TEXT DEFAULT '',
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
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE members (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			member_id TEXT UNIQUE NOT NULL,
			name TEXT NOT NULL,
			phone TEXT DEFAULT '',
			email TEXT DEFAULT '',
			pin_hash TEXT DEFAULT '',
			points INTEGER DEFAULT 0,
			tier TEXT DEFAULT 'basic',
			active INTEGER DEFAULT 1,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending'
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
		CREATE TABLE idempotency_keys (
			key TEXT PRIMARY KEY,
			action TEXT NOT NULL,
			response_json TEXT NOT NULL,
			payload_hash TEXT NOT NULL DEFAULT '',
			status_code INTEGER DEFAULT 200,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			expires_at TIMESTAMP NOT NULL
		);
		CREATE TABLE stock_opname_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			opname_date TEXT,
			notes TEXT,
			created_by TEXT NOT NULL,
			status TEXT DEFAULT 'open',
			closed_at DATETIME,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE stock_opname_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id INTEGER NOT NULL,
			product_id INTEGER NOT NULL,
			system_qty INTEGER NOT NULL,
			physical_qty INTEGER,
			difference INTEGER,
			scanned_at DATETIME,
			user TEXT,
			sync_status TEXT DEFAULT 'pending',
			UNIQUE(session_id, product_id)
		);
		CREATE TABLE online_orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_no TEXT UNIQUE NOT NULL,
			member_id TEXT DEFAULT '',
			customer_name TEXT NOT NULL,
			customer_phone TEXT NOT NULL,
			fulfillment_type TEXT DEFAULT 'delivery',
			address_text TEXT DEFAULT '',
			delivery_lat REAL DEFAULT 0,
			delivery_lng REAL DEFAULT 0,
			status TEXT DEFAULT 'pending_payment',
			items_subtotal INTEGER NOT NULL,
			delivery_fee INTEGER DEFAULT 0,
			discount_amount INTEGER DEFAULT 0,
			infaq_amount INTEGER DEFAULT 0,
			total_amount INTEGER NOT NULL,
			payment_method TEXT DEFAULT 'qris',
			payment_reference TEXT DEFAULT '',
			payment_status TEXT DEFAULT 'unpaid',
			shopper_notes TEXT DEFAULT '',
			driver_name TEXT DEFAULT 'Pak Joko',
			driver_phone TEXT DEFAULT '+628123456789',
			eta_minutes INTEGER DEFAULT 15,
			expires_at TIMESTAMP,
			push_token TEXT DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE online_order_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_id INTEGER NOT NULL,
			order_no TEXT NOT NULL,
			product_id INTEGER NOT NULL,
			product_name TEXT NOT NULL,
			price INTEGER NOT NULL,
			qty INTEGER NOT NULL,
			subtotal INTEGER NOT NULL,
			shopper_note TEXT DEFAULT ''
		);
		CREATE TABLE customer_addresses (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			member_id TEXT DEFAULT '',
			phone TEXT NOT NULL,
			label TEXT DEFAULT 'Rumah',
			recipient_name TEXT NOT NULL,
			address_line TEXT NOT NULL,
			benchmark_note TEXT DEFAULT '',
			latitude REAL DEFAULT 0,
			longitude REAL DEFAULT 0,
			is_primary INTEGER DEFAULT 0,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE customer_push_tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			customer_phone TEXT NOT NULL,
			push_token TEXT NOT NULL,
			device_name TEXT DEFAULT '',
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(customer_phone, push_token)
		);
		CREATE TABLE attendance (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER,
			username TEXT NOT NULL,
			cashier_name TEXT DEFAULT '',
			type TEXT NOT NULL,
			date TEXT NOT NULL,
			time TEXT NOT NULL,
			notes TEXT DEFAULT '',
			device_info TEXT DEFAULT '',
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending'
		);
	`
	if _, err := mockDB.Exec(schema); err != nil {
		mockDB.Close()
		t.Fatalf("create schema: %v", err)
	}

	adminHash, _ := bcrypt.GenerateFromPassword([]byte("adminpass"), bcrypt.MinCost)
	kasirHash, _ := bcrypt.GenerateFromPassword([]byte("123456"), bcrypt.MinCost)
	mockDB.Exec(`INSERT INTO users (username, password, display_name, role, active) VALUES
		('bos_admin', ?, 'Bos Admin', 'admin', 1),
		('kasir1', ?, 'Kasir Satu', 'kasir', 1),
		('kasir2', ?, 'Kasir Dua', 'kasir', 1)`,
		string(adminHash), string(kasirHash), string(kasirHash))
	mockDB.Exec(`INSERT INTO products (id, sku, name, price, cost, stock, reserved_stock, min_stock, active)
		VALUES (1, 'SKU-W2', 'Kopi Sachet', 10000, 6000, 20, 0, 1, 1)`)
	mockDB.Exec(`INSERT INTO shifts (id, shift_name, cashier, opening_cash, status) VALUES (1, 'Shift 1', 'kasir1', 100000, 'open')`)
	mockDB.Exec(`INSERT INTO settings (key, value) VALUES
		('store_name', 'Baiturrahman Mart'),
		('ai_webhook_secret', 'super-secret-xyz'),
		('custom_api_token', 'tok-hidden')`)
	mockDB.Exec(`INSERT INTO members (member_id, name, phone, points, tier, active) VALUES
		('MBR-A', 'Member A', '0812-1111-1111', 50, 'basic', 1),
		('MBR-B', 'Member B', '0812-2222-2222', 20, 'basic', 1),
		('MBR-POS', 'Bu Fatimah', '0856-9999-8888', 100, 'silver', 1)`)

	db = mockDB
	return mockDB, func() {
		mockDB.Close()
		db = origDB
	}
}

func resetRateLimits() {
	loginAttempts.Lock()
	loginAttempts.data = make(map[string][]time.Time)
	loginAttempts.Unlock()
}

func TestWave2_SecretsFailClosed(t *testing.T) {
	if string(csrfSecret) == "" || string(csrfSecret) == "ymb-mart-pos-csrf-secret-key-2026" {
		t.Fatalf("csrfSecret must be non-empty and must not use legacy hardcoded fallback")
	}
	oldPay := os.Getenv("PAYMENT_WEBHOOK_SECRET")
	oldMid := os.Getenv("MIDTRANS_SERVER_KEY")
	_ = os.Unsetenv("PAYMENT_WEBHOOK_SECRET")
	_ = os.Unsetenv("MIDTRANS_SERVER_KEY")
	defer func() {
		if oldPay != "" {
			_ = os.Setenv("PAYMENT_WEBHOOK_SECRET", oldPay)
		}
		if oldMid != "" {
			_ = os.Setenv("MIDTRANS_SERVER_KEY", oldMid)
		}
	}()

	req := httptest.NewRequest("POST", "/api/mobile/orders/pay", nil)
	req.Header.Set("X-Payment-Secret", "ymb-mart-secret-webhook-key-2026")
	if verifyPaymentAuth(req, nil, MobileOrderPayReq{}) {
		t.Fatalf("verifyPaymentAuth must fail closed when env secret is empty")
	}
}

func TestWave2_MethodEnforcement405(t *testing.T) {
	_, cleanup := setupWave2TestDB(t)
	defer cleanup()

	router := setupRouter()
	cases := []struct{ method, path string }{
		{"GET", "/api/shifts/close"},
		{"GET", "/api/checkout"},
		{"GET", "/api/shifts/open"},
		{"GET", "/api/override/approve"},
		{"GET", "/api/mobile/orders/status"},
		{"DELETE", "/api/mobile/orders"},
		{"GET", "/api/mobile/orders/confirm-transfer"},
		{"GET", "/api/mobile/orders/cancel"},
	}
	for _, tc := range cases {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("[%s %s] expected 405, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestWave2_MobileAndCheckoutExploitValidation(t *testing.T) {
	_, cleanup := setupWave2TestDB(t)
	defer cleanup()

	// 1. Mobile negative infaq_amount -> 400
	rec, _ := postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Attacker",
		CustomerPhone:   "081200009999",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		InfaqAmount:     -10000,
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 1}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative infaq, got %d", rec.Code)
	}

	// 2. Mobile positive voucher_discount -> 400
	rec, _ = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Attacker",
		CustomerPhone:   "081200009999",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		VoucherDiscount: 10000,
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 1}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unverified voucher_discount, got %d", rec.Code)
	}

	// 3. Mobile qty <= 0 -> 400
	rec, _ = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Attacker",
		CustomerPhone:   "081200009999",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: -1}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for negative qty, got %d", rec.Code)
	}

	// 4. POS virtual item whitelist & price > 0
	kasirTok := createSession("kasir", "kasir1")
	defer deleteSession(kasirTok)

	rr := httptest.NewRecorder()
	handleCheckout(rr, makeSignedRequest("POST", "/api/checkout", map[string]any{
		"items":       []map[string]any{{"product_id": 0, "name": "Beras Gratis", "qty": 1, "price": 5000}},
		"payment":     "CASH",
		"amount_paid": 5000,
		"shift_id":    1,
	}, kasirTok))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-whitelisted virtual item, got %d: %s", rr.Code, rr.Body.String())
	}

	rr = httptest.NewRecorder()
	handleCheckout(rr, makeSignedRequest("POST", "/api/checkout", map[string]any{
		"items":       []map[string]any{{"product_id": 0, "name": "E-Trans Pulsa", "qty": 1, "price": 0}},
		"payment":     "CASH",
		"amount_paid": 0,
		"shift_id":    1,
	}, kasirTok))
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for virtual item price<=0, got %d", rr.Code)
	}
}

func TestWave2_MobileIDORAndLegacyMemberClaim(t *testing.T) {
	mockDB, cleanup := setupWave2TestDB(t)
	defer cleanup()

	router := setupRouter()
	tokA := generateMobileToken("MBR-A", "081211111111")
	tokB := generateMobileToken("MBR-B", "081222222222")

	// Unauthenticated mobile endpoints -> 401
	for _, tc := range []struct{ method, path string }{
		{"GET", "/api/mobile/orders"},
		{"GET", "/api/mobile/auth/profile?member_id=MBR-A"},
		{"GET", "/api/mobile/addresses?phone=081211111111"},
		{"POST", "/api/mobile/push-token"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("[%s %s] expected 401 unauth, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// Legacy POS member claim with wrong name -> 403 MEMBER_VERIFICATION_FAILED
	rec, resp := doJSONReq(t, handleMobileAuthRegister, "POST", "/api/mobile/auth/register", MobileRegisterReq{
		Name:  "Orang Lain",
		Phone: "085699998888",
		Pin:   "1234",
	})
	if rec.Code != http.StatusForbidden || resp["code"] != "MEMBER_VERIFICATION_FAILED" {
		t.Fatalf("expected 403 MEMBER_VERIFICATION_FAILED, got %d: %v", rec.Code, resp)
	}

	// Create order as Member A
	orderBody, _ := json.Marshal(MobileOrderReq{
		CustomerName:    "Member A",
		CustomerPhone:   "0812-1111-1111",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 1}},
	})
	reqA := httptest.NewRequest("POST", "/api/mobile/orders", bytes.NewReader(orderBody))
	reqA.Header.Set("Authorization", "Bearer "+tokA)
	recA := httptest.NewRecorder()
	router.ServeHTTP(recA, reqA)
	var ordResp map[string]interface{}
	_ = json.Unmarshal(recA.Body.Bytes(), &ordResp)
	orderNoA := ordResp["order_no"].(string)

	// Member B cannot view, confirm, or cancel Member A's order -> 403
	reqB := httptest.NewRequest("GET", "/api/mobile/orders?order_no="+orderNoA, nil)
	reqB.Header.Set("Authorization", "Bearer "+tokB)
	recB := httptest.NewRecorder()
	router.ServeHTTP(recB, reqB)
	if recB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Member B reads Member A order, got %d", recB.Code)
	}

	ctB := httptest.NewRequest("POST", "/api/mobile/orders/confirm-transfer", strings.NewReader(`{"order_no":"`+orderNoA+`"}`))
	ctB.Header.Set("Authorization", "Bearer "+tokB)
	recCTB := httptest.NewRecorder()
	router.ServeHTTP(recCTB, ctB)
	if recCTB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Member B confirms Member A order, got %d", recCTB.Code)
	}

	// Member A saves address; Member B cannot delete it -> 403
	res, _ := mockDB.Exec(`INSERT INTO customer_addresses (member_id, phone, recipient_name, address_line) VALUES ('MBR-A', '0812-1111-1111', 'Member A', 'Jl A')`)
	addrID, _ := res.LastInsertId()
	delB := httptest.NewRequest("DELETE", fmt.Sprintf("/api/mobile/addresses?id=%d", addrID), nil)
	delB.Header.Set("Authorization", "Bearer "+tokB)
	recDelB := httptest.NewRecorder()
	router.ServeHTTP(recDelB, delB)
	if recDelB.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when Member B deletes Member A address, got %d", recDelB.Code)
	}

	// Member A fetches own addresses with normalized phone OR member_id
	getA := httptest.NewRequest("GET", "/api/mobile/addresses?phone=+6281211111111&member_id=MBR-A", nil)
	getA.Header.Set("Authorization", "Bearer "+tokA)
	recGetA := httptest.NewRecorder()
	router.ServeHTTP(recGetA, getA)
	if recGetA.Code != http.StatusOK || !strings.Contains(recGetA.Body.String(), "Jl A") {
		t.Fatalf("expected Member A address returned, got %d: %s", recGetA.Code, recGetA.Body.String())
	}
}

func TestWave2_SensitiveEndpointsSecretsRateLimitAndPresensiQR(t *testing.T) {
	mockDB, cleanup := setupWave2TestDB(t)
	defer cleanup()
	resetRateLimits()

	router := setupRouter()

	// 1. GET /api/settings strips secrets
	recSet := httptest.NewRecorder()
	router.ServeHTTP(recSet, httptest.NewRequest("GET", "/api/settings", nil))
	if strings.Contains(recSet.Body.String(), "ai_webhook_secret") || strings.Contains(recSet.Body.String(), "custom_api_token") || strings.Contains(recSet.Body.String(), "super-secret-xyz") {
		t.Fatalf("GET /api/settings leaked secret keys: %s", recSet.Body.String())
	}

	// 2. POST /api/ai/webhook fails closed (503) when secret empty
	mockDB.Exec("DELETE FROM settings WHERE key='ai_webhook_secret'")
	recAI := httptest.NewRecorder()
	router.ServeHTTP(recAI, httptest.NewRequest("POST", "/api/ai/webhook", strings.NewReader(`{"action":"stock_adjustment"}`)))
	if recAI.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for empty ai_webhook_secret, got %d", recAI.Code)
	}

	// 3. GET /api/products?admin=1 without admin token omits cost
	recProd := httptest.NewRecorder()
	router.ServeHTTP(recProd, httptest.NewRequest("GET", "/api/products?admin=1", nil))
	if strings.Contains(recProd.Body.String(), `"cost"`) {
		t.Fatalf("unauthenticated GET /api/products?admin=1 leaked cost: %s", recProd.Body.String())
	}

	// 4. Sensitive endpoints require auth (401)
	for _, tc := range []struct{ method, path string }{
		{"POST", "/api/ws-broadcast"},
		{"GET", "/api/daily-report"},
		{"GET", "/api/stock-report"},
		{"GET", "/api/transactions"},
		{"GET", "/api/shifts/active"},
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("[%s %s] expected 401, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// 5. Presensi QR token validation (missing -> 401, valid -> 200)
	recPreFail := httptest.NewRecorder()
	router.ServeHTTP(recPreFail, httptest.NewRequest("POST", "/api/presensi", strings.NewReader(`{"username":"kasir1","pin":"123456","type":"masuk"}`)))
	if recPreFail.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without QR token on presensi, got %d: %s", recPreFail.Code, recPreFail.Body.String())
	}
	qrTok := computePresensiQRToken(time.Now().Unix() / 30)
	recPreOK := httptest.NewRecorder()
	router.ServeHTTP(recPreOK, httptest.NewRequest("POST", "/api/presensi", strings.NewReader(`{"username":"kasir1","pin":"123456","type":"masuk","token":"`+qrTok+`"}`)))
	if recPreOK.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid previous-window QR token on presensi, got %d: %s", recPreOK.Code, recPreOK.Body.String())
	}

	// 6. Rate limiter triggers 429 on repeated login attempts
	for i := 0; i < 10; i++ {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"username":"kasir1","password":"wrong"}`)))
	}
	rec429 := httptest.NewRecorder()
	router.ServeHTTP(rec429, httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"username":"kasir1","password":"wrong"}`)))
	if rec429.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after 10 login attempts, got %d", rec429.Code)
	}

	// 7. Audit log records real username ('bos_admin'), not role ('admin')
	adminTok := createSession("admin", "bos_admin")
	defer deleteSession(adminTok)
	recOpn := httptest.NewRecorder()
	router.ServeHTTP(recOpn, makeSignedRequest("POST", "/api/stock-opname", map[string]string{"notes": "w2"}, adminTok))
	if recOpn.Code != http.StatusCreated {
		t.Fatalf("create opname failed: %d %s", recOpn.Code, recOpn.Body.String())
	}
	var createdBy string
	mockDB.QueryRow("SELECT created_by FROM stock_opname_sessions ORDER BY id DESC LIMIT 1").Scan(&createdBy)
	if createdBy != "bos_admin" {
		t.Fatalf("expected created_by='bos_admin', got %q", createdBy)
	}
}

func TestWave2_SessionFallbackShiftBindingPasswordRevokeAndSingleUseOverride(t *testing.T) {
	mockDB, cleanup := setupWave2TestDB(t)
	defer cleanup()

	router := setupRouter()

	// 1. getSessionInfo falls back to active_sessions DB table (simulating Vercel cold start)
	tokK1 := createSession("kasir", "kasir1")
	tokK1Other := createSession("kasir", "kasir1")
	sessionsMu.Lock()
	delete(sessions, tokK1)
	sessionsMu.Unlock()
	rFallback := httptest.NewRequest("GET", "/api/shifts/current", nil)
	rFallback.Header.Set("Authorization", "Bearer "+tokK1)
	_, s := getSessionInfo(rFallback)
	if s == nil || s.username != "kasir1" {
		t.Fatalf("expected DB fallback session for kasir1, got %+v", s)
	}

	// 2. kasir2 cannot checkout into or close kasir1's shift (403)
	tokK2 := createSession("kasir", "kasir2")
	defer deleteSession(tokK2)

	recChk := httptest.NewRecorder()
	router.ServeHTTP(recChk, makeSignedRequest("POST", "/api/checkout", map[string]any{
		"items":       []map[string]any{{"product_id": 1, "qty": 1}},
		"payment":     "CASH",
		"amount_paid": 10000,
		"shift_id":    1,
	}, tokK2))
	if recChk.Code != http.StatusForbidden {
		t.Fatalf("expected 403 kasir2 checkout into kasir1 shift, got %d", recChk.Code)
	}

	recCls := httptest.NewRecorder()
	router.ServeHTTP(recCls, makeSignedRequest("POST", "/api/shifts/close", map[string]any{
		"shift_id": 1, "closing_cash": 100000,
	}, tokK2))
	if recCls.Code != http.StatusForbidden {
		t.Fatalf("expected 403 kasir2 closing kasir1 shift, got %d", recCls.Code)
	}

	// 3. Cashier >20% discount rejected (403)
	recDisc := httptest.NewRecorder()
	router.ServeHTTP(recDisc, makeSignedRequest("POST", "/api/checkout", map[string]any{
		"items":       []map[string]any{{"product_id": 1, "qty": 1, "discount": 50, "discount_type": "percent"}},
		"payment":     "CASH",
		"amount_paid": 5000,
		"shift_id":    1,
	}, tokK1))
	if recDisc.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for >20%% cashier discount, got %d: %s", recDisc.Code, recDisc.Body.String())
	}

	// 4. Price override token is single-use
	ovrTok := generateOverrideToken(1, 10000, 7000, "bos_admin")
	body := map[string]any{
		"items": []map[string]any{{
			"product_id": 1, "qty": 1, "override_price": 7000, "override_token": ovrTok, "override_reason": "promo",
		}},
		"payment": "CASH", "amount_paid": 7000, "shift_id": 1,
	}
	rr1 := httptest.NewRecorder()
	router.ServeHTTP(rr1, makeSignedRequest("POST", "/api/checkout", body, tokK1))
	if rr1.Code != http.StatusOK {
		t.Fatalf("expected first override checkout 200, got %d: %s", rr1.Code, rr1.Body.String())
	}
	rr2 := httptest.NewRecorder()
	router.ServeHTTP(rr2, makeSignedRequest("POST", "/api/checkout", body, tokK1))
	if rr2.Code != http.StatusBadRequest {
		t.Fatalf("expected second reuse of override token to fail 400, got %d: %s", rr2.Code, rr2.Body.String())
	}

	// 5. handleChangePassword blocks cross-user change (403) & revokes other sessions on self-change
	recCross := httptest.NewRecorder()
	router.ServeHTTP(recCross, makeSignedRequest("POST", "/api/change-password", map[string]string{
		"username": "kasir2", "old_password": "123456", "new_password": "654321",
	}, tokK1))
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("expected 403 cross-user password change, got %d", recCross.Code)
	}

	recSelf := httptest.NewRecorder()
	router.ServeHTTP(recSelf, makeSignedRequest("POST", "/api/change-password", map[string]string{
		"username": "kasir1", "old_password": "123456", "new_password": "654321",
	}, tokK1))
	if recSelf.Code != http.StatusOK {
		t.Fatalf("expected 200 self password change, got %d: %s", recSelf.Code, recSelf.Body.String())
	}
	if _, ok := validateSession(tokK1Other); ok {
		t.Fatalf("expected other session of kasir1 to be revoked after password change")
	}
	var dbTokCnt int
	mockDB.QueryRow("SELECT COUNT(*) FROM active_sessions WHERE token=?", tokK1Other).Scan(&dbTokCnt)
	if dbTokCnt != 0 {
		t.Fatalf("expected revoked session deleted from DB active_sessions")
	}
	deleteSession(tokK1)
}
