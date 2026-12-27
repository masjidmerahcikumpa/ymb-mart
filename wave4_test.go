package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWave4_MobileProfileUpdateAndChangePIN(t *testing.T) {
	mockDB, cleanup := setupMobileAuthTestDB(t)
	defer cleanup()

	// Register a member to obtain a valid signed mobile Bearer token
	rec, regResp := doJSONReq(t, handleMobileAuthRegister, http.MethodPost, "/api/mobile/auth/register", map[string]string{
		"name":  "Ahmad Awal",
		"phone": "081233334444",
		"pin":   "1234",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("register failed %d: %v", rec.Code, regResp)
	}
	token, _ := regResp["token"].(string)
	if token == "" {
		t.Fatalf("expected non-empty mobile auth token")
	}

	// Reset sync_status to 'synced' to confirm updates flip it back to 'pending'
	_, _ = mockDB.Exec(`UPDATE members SET sync_status='synced'`)

	// 1. Unauthenticated PUT /api/mobile/auth/profile -> 401
	unauthRec := httptest.NewRecorder()
	unauthReq := httptest.NewRequest(http.MethodPut, "/api/mobile/auth/profile", bytes.NewReader([]byte(`{"name":"Hack","email":"x@y.z"}`)))
	handleMobileAuthUpdateProfile(unauthRec, unauthReq)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 unauth profile update, got %d", unauthRec.Code)
	}

	// 2. Authenticated PUT /api/mobile/auth/profile updates name, email, sync_status='pending'
	updBody, _ := json.Marshal(map[string]string{"name": "Ahmad Baru", "email": "ahmad@masjid.id"})
	updReq := httptest.NewRequest(http.MethodPut, "/api/mobile/auth/profile", bytes.NewReader(updBody))
	updReq.Header.Set("Authorization", "Bearer "+token)
	updRec := httptest.NewRecorder()
	handleMobileAuthUpdateProfile(updRec, updReq)
	if updRec.Code != http.StatusOK {
		t.Fatalf("expected 200 profile update, got %d: %s", updRec.Code, updRec.Body.String())
	}
	var dbName, dbEmail, dbSync string
	_ = mockDB.QueryRow(`SELECT name, email, sync_status FROM members WHERE phone='081233334444'`).Scan(&dbName, &dbEmail, &dbSync)
	if dbName != "Ahmad Baru" || dbEmail != "ahmad@masjid.id" || dbSync != "pending" {
		t.Fatalf("unexpected member after update: name=%q email=%q sync=%q", dbName, dbEmail, dbSync)
	}

	// 3. Wrong old PIN -> 401
	_, _ = mockDB.Exec(`UPDATE members SET sync_status='synced'`)
	badPinBody, _ := json.Marshal(map[string]string{"old_pin": "9999", "new_pin": "5678"})
	badPinReq := httptest.NewRequest(http.MethodPost, "/api/mobile/auth/change-pin", bytes.NewReader(badPinBody))
	badPinReq.Header.Set("Authorization", "Bearer "+token)
	badPinRec := httptest.NewRecorder()
	handleMobileAuthChangePIN(badPinRec, badPinReq)
	if badPinRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 wrong old PIN, got %d: %s", badPinRec.Code, badPinRec.Body.String())
	}

	// 4. Valid change PIN -> 200 & login with new PIN succeeds
	okPinBody, _ := json.Marshal(map[string]string{"old_pin": "1234", "new_pin": "5678"})
	okPinReq := httptest.NewRequest(http.MethodPost, "/api/mobile/auth/change-pin", bytes.NewReader(okPinBody))
	okPinReq.Header.Set("Authorization", "Bearer "+token)
	okPinRec := httptest.NewRecorder()
	handleMobileAuthChangePIN(okPinRec, okPinReq)
	if okPinRec.Code != http.StatusOK {
		t.Fatalf("expected 200 change PIN, got %d: %s", okPinRec.Code, okPinRec.Body.String())
	}
	_ = mockDB.QueryRow(`SELECT sync_status FROM members WHERE phone='081233334444'`).Scan(&dbSync)
	if dbSync != "pending" {
		t.Fatalf("expected sync_status='pending' after PIN change, got %q", dbSync)
	}

	loginRec, loginResp := doJSONReq(t, handleMobileAuthLogin, http.MethodPost, "/api/mobile/auth/login", map[string]string{
		"phone": "081233334444",
		"pin":   "5678",
	})
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected login with new PIN 200, got %d: %v", loginRec.Code, loginResp)
	}
}

func TestWave4_CreateOrderCourierFromSettings_AndSyncVercelPush(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	_, _ = mockDB.Exec(`INSERT OR REPLACE INTO settings (key, value) VALUES ('courier_name', 'Ustadz Kurir Resmi')`)
	_, _ = mockDB.Exec(`INSERT OR REPLACE INTO settings (key, value) VALUES ('courier_phone', '081987654321')`)

	rec, resp := postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Jamaah",
		CustomerPhone:   "08123456789",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		PushToken:       "ExponentPushToken[wave4syncpush123]",
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 1}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create order failed: %d %v", rec.Code, resp)
	}
	orderNo := resp["order_no"].(string)

	var driverName, driverPhone string
	if err := mockDB.QueryRow(`SELECT driver_name, driver_phone FROM online_orders WHERE order_no=?`, orderNo).Scan(&driverName, &driverPhone); err != nil {
		t.Fatalf("query online order courier: %v", err)
	}
	if driverName != "Ustadz Kurir Resmi" || driverPhone != "081987654321" {
		t.Fatalf("expected courier from settings, got name=%q phone=%q", driverName, driverPhone)
	}

	// Verify dispatchOrderStatusNotification runs synchronously when VERCEL=1
	var gotPush bool
	mockExpo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "wave4syncpush123") {
			gotPush = true
		}
		w.WriteHeader(200)
		w.Write([]byte(`{"data":[{"status":"ok"}]}`))
	}))
	defer mockExpo.Close()

	oldURL := expoPushAPIURL
	expoPushAPIURL = mockExpo.URL
	defer func() { expoPushAPIURL = oldURL }()

	oldVercel := os.Getenv("VERCEL")
	os.Setenv("VERCEL", "1")
	defer os.Setenv("VERCEL", oldVercel)

	start := time.Now()
	dispatchOrderStatusNotification(orderNo, "paid")
	_ = time.Since(start)

	// No sleep: synchronous execution under VERCEL=1 must have already completed HTTP request
	if !gotPush {
		t.Fatalf("expected synchronous Expo push delivery when VERCEL=1")
	}
}

func TestWave4_NoDeadlockSingleConn_TransactionsActiveShiftsOnlineOrders(t *testing.T) {
	d, adminTok, _, cleanup := setupWave3HTTPDB(t)
	defer cleanup()

	// Ensure online order tables exist on the single-connection test DB
	stmts := []string{
		`CREATE TABLE online_orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_no TEXT UNIQUE, member_id TEXT DEFAULT '', customer_name TEXT, customer_phone TEXT,
			fulfillment_type TEXT DEFAULT 'delivery', address_text TEXT DEFAULT '',
			delivery_lat REAL DEFAULT 0, delivery_lng REAL DEFAULT 0, status TEXT DEFAULT 'pending_payment',
			items_subtotal INTEGER DEFAULT 0, delivery_fee INTEGER DEFAULT 0, discount_amount INTEGER DEFAULT 0,
			infaq_amount INTEGER DEFAULT 0, total_amount INTEGER DEFAULT 0, payment_method TEXT DEFAULT 'qris',
			payment_status TEXT DEFAULT 'unpaid', shopper_notes TEXT DEFAULT '', driver_name TEXT DEFAULT '',
			driver_phone TEXT DEFAULT '', eta_minutes INTEGER DEFAULT 15, expires_at TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP
		)`,
		`CREATE TABLE online_order_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_id INTEGER, order_no TEXT, product_id INTEGER, product_name TEXT,
			price INTEGER DEFAULT 0, qty INTEGER DEFAULT 0, subtotal INTEGER DEFAULT 0, shopper_note TEXT DEFAULT ''
		)`,
	}
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("create online order table: %v", err)
		}
	}

	// Seed product, open shift + cash_log, completed transaction + tx_items, online order + items
	_, _ = d.Exec(`INSERT INTO products (id, sku, name, price, stock, active, sync_status) VALUES (1, 'SKU-DL', 'Air Mineral', 3000, 20, 1, 'synced')`)
	_, _ = d.Exec(`INSERT INTO shifts (id, shift_name, cashier, opened_at, opening_cash, total_sales, total_tx, status, sync_status) VALUES (1, 'Pagi', 'admin', '2026-12-27 07:00:00', 100000, 6000, 1, 'open', 'pending')`)
	_, _ = d.Exec(`INSERT INTO cash_log (shift_id, type, amount, description, created_at, sync_status) VALUES (1, 'cash_in', 20000, 'Modal tambahan', '2026-12-27 07:05:00', 'pending')`)
	_, _ = d.Exec(`INSERT INTO transactions (tx_id, shift_id, total, discount, tax, grand_total, payment, amount_paid, change_amount, customer_name, cashier, notes, status, created_at, sync_status) VALUES ('TX-DL-1', 1, 6000, 0, 0, 6000, 'CASH', 10000, 4000, 'Umum', 'admin', '', 'completed', '2026-12-27 08:00:00', 'pending')`)
	_, _ = d.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes) VALUES ('TX-DL-1', 1, 'Air Mineral', 2, 3000, 0, 6000, '')`)
	_, _ = d.Exec(`INSERT INTO online_orders (id, order_no, customer_name, customer_phone, status, items_subtotal, total_amount) VALUES (1, 'ORD-DL-1', 'Budi', '08123456789', 'paid', 6000, 6000)`)
	_, _ = d.Exec(`INSERT INTO online_order_items (order_id, order_no, product_id, product_name, price, qty, subtotal) VALUES (1, 'ORD-DL-1', 1, 'Air Mineral', 3000, 2, 6000)`)

	// 1. handleGetActiveShifts must not deadlock and must populate cash_sales & cash_in
	shReq := httptest.NewRequest(http.MethodGet, "/api/shifts/active", nil)
	shReq.Header.Set("Authorization", adminTok)
	shW := httptest.NewRecorder()
	handleGetActiveShifts(shW, shReq)
	if shW.Code != http.StatusOK {
		t.Fatalf("handleGetActiveShifts status %d: %s", shW.Code, shW.Body.String())
	}
	var shList []map[string]any
	if err := json.Unmarshal(shW.Body.Bytes(), &shList); err != nil || len(shList) != 1 {
		t.Fatalf("expected 1 active shift, got %s (err=%v)", shW.Body.String(), err)
	}
	if int(shList[0]["cash_sales"].(float64)) != 6000 || int(shList[0]["cash_in"].(float64)) != 20000 {
		t.Fatalf("unexpected open shift stats: %+v", shList[0])
	}

	// 2. handleGetTransactions must not deadlock and must return nested items
	txReq := httptest.NewRequest(http.MethodGet, "/api/transactions?limit=10", nil)
	txReq.Header.Set("Authorization", adminTok)
	txW := httptest.NewRecorder()
	handleGetTransactions(txW, txReq)
	if txW.Code != http.StatusOK {
		t.Fatalf("handleGetTransactions status %d: %s", txW.Code, txW.Body.String())
	}
	var txList []map[string]any
	if err := json.Unmarshal(txW.Body.Bytes(), &txList); err != nil || len(txList) != 1 {
		t.Fatalf("expected 1 transaction, got %s (err=%v)", txW.Body.String(), err)
	}
	if items, ok := txList[0]["items"].([]any); !ok || len(items) != 1 {
		t.Fatalf("expected 1 nested tx item, got %+v", txList[0]["items"])
	}

	// 3. handleMobileGetOrders must not deadlock and must return nested items
	ooReq := httptest.NewRequest(http.MethodGet, "/api/mobile/orders", nil)
	ooReq.Header.Set("Authorization", adminTok)
	ooW := httptest.NewRecorder()
	handleMobileGetOrders(ooW, ooReq)
	if ooW.Code != http.StatusOK {
		t.Fatalf("handleMobileGetOrders status %d: %s", ooW.Code, ooW.Body.String())
	}
	var ooList []map[string]any
	if err := json.Unmarshal(ooW.Body.Bytes(), &ooList); err != nil || len(ooList) != 1 {
		t.Fatalf("expected 1 online order, got %s (err=%v)", ooW.Body.String(), err)
	}
	if items, ok := ooList[0]["items"].([]any); !ok || len(items) != 1 {
		t.Fatalf("expected 1 nested online order item, got %+v", ooList[0]["items"])
	}
}
