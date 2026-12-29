package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupWave1TestDB(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	origDB := db

	mockDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite memory db: %v", err)
	}
	mockDB.SetMaxOpenConns(1)

	schema := `
		CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT NOT NULL);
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
			points INTEGER DEFAULT 0,
			tier TEXT DEFAULT 'basic',
			active INTEGER DEFAULT 1,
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
		CREATE TABLE customer_push_tokens (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			customer_phone TEXT NOT NULL,
			push_token TEXT NOT NULL,
			device_name TEXT DEFAULT '',
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(customer_phone, push_token)
		);
	`
	if _, err := mockDB.Exec(schema); err != nil {
		mockDB.Close()
		t.Fatalf("create schema: %v", err)
	}
	mockDB.Exec(`INSERT INTO settings (key, value) VALUES
		('store_lat', '-6.4042'), ('store_lng', '106.8415'), ('max_delivery_km', '2'),
		('ai_webhook_secret', 'ab'), ('low_stock_threshold', '10')`)
	mockDB.Exec(`INSERT INTO products (id, sku, name, price, cost, stock, reserved_stock, min_stock, unit, active)
		VALUES (1, 'SKU-1', 'Mie Goreng', 5000, 3000, 10, 0, 1, 'pcs', 1)`)
	mockDB.Exec(`INSERT INTO members (member_id, name, phone, points, active) VALUES ('YMB-MEM1', 'Budi', '08123456789', 0, 1)`)
	mockDB.Exec(`INSERT INTO shifts (shift_name, cashier, opening_cash, status) VALUES ('Shift 1', 'kasir1', 100000, 'open')`)

	db = mockDB
	return mockDB, func() {
		mockDB.Close()
		db = origDB
	}
}

func TestWave1_OnlineOrderExpiresAtNotAutoCancelledImmediately(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	rec, resp := postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Budi",
		CustomerPhone:   "08123456789",
		MemberID:        "YMB-MEM1",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 2}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %v", rec.Code, resp)
	}
	orderNo := resp["order_no"].(string)

	// Fresh order MUST NOT be auto-cancelled immediately (UTC vs WIB bug fixed)
	cancelled, err := CancelExpiredOrders()
	if err != nil {
		t.Fatalf("CancelExpiredOrders: %v", err)
	}
	if cancelled != 0 {
		t.Fatalf("fresh order was auto-cancelled immediately! cancelled=%d", cancelled)
	}
	var st string
	var reserved int
	mockDB.QueryRow("SELECT status FROM online_orders WHERE order_no=?", orderNo).Scan(&st)
	mockDB.QueryRow("SELECT reserved_stock FROM products WHERE id=1").Scan(&reserved)
	if st != "pending_payment" || reserved != 2 {
		t.Fatalf("expected pending_payment & reserved=2, got %s & %d", st, reserved)
	}

	// Simulate expired 16 minutes ago in UTC
	pastUTC := time.Now().UTC().Add(-16 * time.Minute).Format(time.RFC3339)
	mockDB.Exec("UPDATE online_orders SET expires_at=? WHERE order_no=?", pastUTC, orderNo)
	cancelled, err = CancelExpiredOrders()
	if err != nil || cancelled != 1 {
		t.Fatalf("expected 1 cancelled expired order, got %d err=%v", cancelled, err)
	}
	mockDB.QueryRow("SELECT status FROM online_orders WHERE order_no=?", orderNo).Scan(&st)
	mockDB.QueryRow("SELECT reserved_stock FROM products WHERE id=1").Scan(&reserved)
	if st != "cancelled" || reserved != 0 {
		t.Fatalf("expected cancelled & reserved=0, got %s & %d", st, reserved)
	}
}

func TestWave1_AdminConfirmOnlinePayment_RecordsLedgerAndPoints(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	memberTok := generateMobileToken("YMB-MEM1", "08123456789")
	orderBody, _ := json.Marshal(MobileOrderReq{
		CustomerName:    "Budi",
		CustomerPhone:   "08123456789",
		MemberID:        "YMB-MEM1",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		InfaqAmount:     2000,
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 2}},
	})
	orderReq := httptest.NewRequest(http.MethodPost, "/api/mobile/orders", bytes.NewReader(orderBody))
	orderReq.Header.Set("Content-Type", "application/json")
	orderReq.Header.Set("Authorization", "Bearer "+memberTok)
	rec := httptest.NewRecorder()
	handleMobileCreateOrder(rec, orderReq)
	resp := map[string]interface{}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create order: %d %v", rec.Code, resp)
	}
	orderNo := resp["order_no"].(string)

	// Confirm payment as admin
	rec, resp = doJSONReq(t, handleAdminConfirmOnlinePayment, http.MethodPost, "/api/admin/online-orders/confirm-payment", map[string]string{
		"order_no": orderNo,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm payment failed: %d %v", rec.Code, resp)
	}

	var txPay string
	var txGrand, txItemsCnt, infaqCnt, movCnt, points, shiftSales int
	mockDB.QueryRow("SELECT payment, grand_total FROM transactions WHERE tx_id=?", orderNo).Scan(&txPay, &txGrand)
	mockDB.QueryRow("SELECT COUNT(*) FROM tx_items WHERE tx_id=?", orderNo).Scan(&txItemsCnt)
	mockDB.QueryRow("SELECT COUNT(*) FROM tx_items WHERE tx_id=? AND name='Infaq Kas Masjid'", orderNo).Scan(&infaqCnt)
	mockDB.QueryRow("SELECT COUNT(*) FROM inventory_movements WHERE reference_id=?", orderNo).Scan(&movCnt)
	mockDB.QueryRow("SELECT points FROM members WHERE member_id='YMB-MEM1'").Scan(&points)
	mockDB.QueryRow("SELECT total_sales FROM shifts WHERE id=1").Scan(&shiftSales)

	if txPay != "QRIS" || txGrand != 12000 {
		t.Fatalf("expected QRIS tx 12000, got %s %d", txPay, txGrand)
	}
	if txItemsCnt != 2 || infaqCnt != 1 || movCnt != 1 {
		t.Fatalf("expected tx_items=2 infaq=1 mov=1, got %d %d %d", txItemsCnt, infaqCnt, movCnt)
	}
	if points != 12 || shiftSales != 12000 {
		t.Fatalf("expected points=12 shiftSales=12000, got %d %d", points, shiftSales)
	}
}

func TestWave1_CancelAwaitingVerification_AndStateMachine(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	// Setup mock Expo server to verify "delivering" notification text
	var mu sync.Mutex
	var seenTitles []string
	mockExpo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var msgs []ExpoPushMessage
		if json.Unmarshal(b, &msgs) == nil && len(msgs) > 0 {
			mu.Lock()
			seenTitles = append(seenTitles, msgs[0].Title)
			mu.Unlock()
		}
		w.WriteHeader(200)
		w.Write([]byte(`{"data":[{"status":"ok"}]}`))
	}))
	defer mockExpo.Close()
	oldURL := expoPushAPIURL
	expoPushAPIURL = mockExpo.URL
	defer func() { expoPushAPIURL = oldURL }()

	rec, resp := postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Budi",
		CustomerPhone:   "08123456789",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		PushToken:       "ExponentPushToken[test1234567890]",
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 2}},
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create order: %d %v", rec.Code, resp)
	}
	orderNo := resp["order_no"].(string)
	orderTok, _ := resp["order_token"].(string)

	// Unpaid cannot jump to completed
	rec, _ = doJSONReq(t, handleMobileUpdateOrderStatus, http.MethodPost, "/api/mobile/orders/status", map[string]string{
		"order_no": orderNo, "status": "completed",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 jumping unpaid->completed, got %d", rec.Code)
	}

	// Move to awaiting_verification (buyer holds X-Order-Token)
	ctBody, _ := json.Marshal(map[string]string{"order_no": orderNo})
	ctReq := httptest.NewRequest(http.MethodPost, "/api/mobile/orders/confirm-transfer", bytes.NewReader(ctBody))
	ctReq.Header.Set("Content-Type", "application/json")
	ctReq.Header.Set("X-Order-Token", orderTok)
	rec = httptest.NewRecorder()
	handleMobileConfirmTransfer(rec, ctReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm transfer: %d (%s)", rec.Code, rec.Body.String())
	}

	// Authenticated staff can cancel awaiting_verification & release reserved_stock
	adminTok := "tok-w1-admin"
	sessionsMu.Lock()
	sessions[adminTok] = &session{role: "admin", username: "admin", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer deleteSession(adminTok)

	body, _ := json.Marshal(map[string]string{"order_no": orderNo})
	req := httptest.NewRequest("POST", "/api/mobile/orders/cancel", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+adminTok)
	rr := httptest.NewRecorder()
	handleMobileCancelOrder(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected staff cancel awaiting_verification 200, got %d: %s", rr.Code, rr.Body.String())
	}

	var reserved int
	var syncStatus string
	mockDB.QueryRow("SELECT reserved_stock FROM products WHERE id=1").Scan(&reserved)
	mockDB.QueryRow("SELECT sync_status FROM online_orders WHERE order_no=?", orderNo).Scan(&syncStatus)
	if reserved != 0 || syncStatus != "pending" {
		t.Fatalf("expected reserved=0 sync_status=pending, got %d %s", reserved, syncStatus)
	}

	// Completed cannot revert to pending_payment; notifyOrderStatusChange handles "delivering"
	mockDB.Exec(`INSERT INTO online_orders (order_no, customer_name, customer_phone, fulfillment_type, status, payment_status, items_subtotal, total_amount, push_token)
		VALUES ('YMB-DELIV-1', 'Siti', '0812000', 'delivery', 'completed', 'paid', 10000, 10000, 'ExponentPushToken[test1234567890]')`)
	rec, _ = doJSONReq(t, handleMobileUpdateOrderStatus, http.MethodPost, "/api/mobile/orders/status", map[string]string{
		"order_no": "YMB-DELIV-1", "status": "pending_payment",
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 reverting completed->pending_payment, got %d", rec.Code)
	}
	notifyOrderStatusChange("YMB-DELIV-1", "delivering")
	mu.Lock()
	foundDelivering := false
	for _, ttl := range seenTitles {
		if strings.Contains(ttl, "Diantar") {
			foundDelivering = true
			break
		}
	}
	titlesCopy := append([]string(nil), seenTitles...)
	mu.Unlock()
	if !foundDelivering {
		t.Fatalf("expected delivering push title mentioning Diantar, got %v", titlesCopy)
	}
}

func TestWave1_VoidTransaction_SyncPendingAndIdempotent(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	mockDB.Exec(`UPDATE shifts SET status='closed', opening_cash=100000, cash_sales=10000, cash_in=20000, cash_out=5000,
		expected_cash=125000, closing_cash=125000, cash_discrepancy=0, total_sales=10000, total_tx=1 WHERE id=1`)
	mockDB.Exec(`INSERT INTO transactions (tx_id, shift_id, total, grand_total, payment, amount_paid, member_id, cashier, notes, status, sync_status)
		VALUES ('TX-VOID-1', 1, 10000, 10000, 'CASH', 10000, 'YMB-MEM1', 'kasir1', 'nota awal', 'completed', 'synced')`)
	mockDB.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal) VALUES ('TX-VOID-1', 1, 'Mie Goreng', 2, 5000, 0, 10000)`)
	mockDB.Exec(`UPDATE members SET points=3 WHERE member_id='YMB-MEM1'`)

	adminTok := "tok-w1-void"
	sessionsMu.Lock()
	sessions[adminTok] = &session{role: "admin", username: "bos", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer deleteSession(adminTok)

	rr1 := httptest.NewRecorder()
	handleVoidTransaction(rr1, makeSignedRequest("POST", "/api/transactions/TX-VOID-1/void", nil, adminTok))
	if rr1.Code != http.StatusOK {
		t.Fatalf("void1 failed: %d %s", rr1.Code, rr1.Body.String())
	}
	// Second void must be idempotent (no double stock restore)
	rr2 := httptest.NewRecorder()
	handleVoidTransaction(rr2, makeSignedRequest("POST", "/api/transactions/TX-VOID-1/void", nil, adminTok))
	if rr2.Code != http.StatusOK {
		t.Fatalf("void2 failed: %d %s", rr2.Code, rr2.Body.String())
	}

	var syncSt, notes string
	var stock, points, expCash, disc int
	mockDB.QueryRow("SELECT sync_status, notes FROM transactions WHERE tx_id='TX-VOID-1'").Scan(&syncSt, &notes)
	mockDB.QueryRow("SELECT stock FROM products WHERE id=1").Scan(&stock)
	mockDB.QueryRow("SELECT points FROM members WHERE member_id='YMB-MEM1'").Scan(&points)
	mockDB.QueryRow("SELECT expected_cash, cash_discrepancy FROM shifts WHERE id=1").Scan(&expCash, &disc)

	if syncSt != "pending" || !strings.Contains(notes, "nota awal") || !strings.Contains(notes, "bos") {
		t.Fatalf("unexpected void tx metadata: sync=%s notes=%q", syncSt, notes)
	}
	if stock != 12 || points != 0 {
		t.Fatalf("expected stock=12 points=0, got %d %d", stock, points)
	}
	if expCash != 115000 || disc != 10000 {
		t.Fatalf("expected closed shift recomputed exp=115000 disc=10000, got %d %d", expCash, disc)
	}
}

func TestWave1_Checkout_ReservedStockAndIdempotencyAndDiscount(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	// Stock=10, reserved=8 -> available=2
	mockDB.Exec("UPDATE products SET reserved_stock=8 WHERE id=1")

	kasirTok := "tok-w1-chk"
	sessionsMu.Lock()
	sessions[kasirTok] = &session{role: "kasir", username: "kasir1", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer deleteSession(kasirTok)

	// Trying to buy 3 must fail because only 2 are unreserved
	reqFail := makeSignedRequest("POST", "/api/checkout", map[string]any{
		"items":       []map[string]any{{"product_id": 1, "qty": 3}},
		"payment":     "CASH",
		"amount_paid": 20000,
		"cashier":     "kasir1",
		"shift_id":    1,
	}, kasirTok)
	rrFail := httptest.NewRecorder()
	handleCheckout(rrFail, reqFail)
	if rrFail.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 selling reserved stock, got %d: %s", rrFail.Code, rrFail.Body.String())
	}

	// Underpaid cash must fail
	reqUnder := makeSignedRequest("POST", "/api/checkout", map[string]any{
		"items":       []map[string]any{{"product_id": 1, "qty": 2}},
		"payment":     "CASH",
		"amount_paid": 5000,
		"cashier":     "kasir1",
		"shift_id":    1,
	}, kasirTok)
	rrUnder := httptest.NewRecorder()
	handleCheckout(rrUnder, reqUnder)
	if rrUnder.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 underpaid cash, got %d", rrUnder.Code)
	}

	// Idempotency + computed itemDiscount (10% of 10000 = 1000)
	mkReq := func() *http.Request {
		r := makeSignedRequest("POST", "/api/checkout", map[string]any{
			"items":       []map[string]any{{"product_id": 1, "qty": 2, "discount": 10, "discount_type": "percent"}},
			"payment":     "CASH",
			"amount_paid": 10000,
			"cashier":     "kasir1",
			"shift_id":    1,
		}, kasirTok)
		r.Header.Set("Idempotency-Key", "idem-w1-001")
		return r
	}
	rr1 := httptest.NewRecorder()
	handleCheckout(rr1, mkReq())
	rr2 := httptest.NewRecorder()
	handleCheckout(rr2, mkReq())
	if rr1.Code != 200 || rr2.Code != 200 {
		t.Fatalf("expected 200 both idempotent calls, got %d %d", rr1.Code, rr2.Code)
	}

	var txCount, storedDisc, stockAfter int
	mockDB.QueryRow("SELECT COUNT(*) FROM transactions").Scan(&txCount)
	mockDB.QueryRow("SELECT discount FROM tx_items WHERE product_id=1 LIMIT 1").Scan(&storedDisc)
	mockDB.QueryRow("SELECT stock FROM products WHERE id=1").Scan(&stockAfter)
	if txCount != 1 || storedDisc != 1000 || stockAfter != 8 {
		t.Fatalf("expected tx=1 disc=1000 stock=8, got tx=%d disc=%d stock=%d", txCount, storedDisc, stockAfter)
	}
}

func TestWave1_StockOpname_ContractAndLocks(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	adminTok := "tok-w1-opn"
	sessionsMu.Lock()
	sessions[adminTok] = &session{role: "admin", username: "admin", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer deleteSession(adminTok)

	// 1. Create first open session -> 201
	rr1 := httptest.NewRecorder()
	handleCreateStockOpname(rr1, makeSignedRequest("POST", "/api/stock-opname", map[string]string{"notes": "cek"}, adminTok))
	if rr1.Code != http.StatusCreated {
		t.Fatalf("create opname1: %d %s", rr1.Code, rr1.Body.String())
	}

	// 2. Second overlapping open session -> 409
	rr2 := httptest.NewRecorder()
	handleCreateStockOpname(rr2, makeSignedRequest("POST", "/api/stock-opname", map[string]string{"notes": "dobel"}, adminTok))
	if rr2.Code != http.StatusConflict {
		t.Fatalf("expected 409 overlapping opname, got %d", rr2.Code)
	}

	// 3. Get detail returns product_name, product_sku, unit, explicit physical_qty:null
	rrGet := httptest.NewRecorder()
	handleGetStockOpname(rrGet, makeSignedRequest("GET", "/api/stock-opname/1", nil, adminTok))
	if rrGet.Code != http.StatusOK {
		t.Fatalf("get opname: %d %s", rrGet.Code, rrGet.Body.String())
	}
	raw := rrGet.Body.String()
	for _, key := range []string{`"product_name":"Mie Goreng"`, `"product_sku":"SKU-1"`, `"unit":"pcs"`, `"physical_qty":null`} {
		if !strings.Contains(raw, key) {
			t.Fatalf("missing %s in opname response: %s", key, raw)
		}
	}

	// 4. Stock adjustment & handleUpdateProduct stock edit blocked during open opname
	rrAdj := httptest.NewRecorder()
	handleStockAdjustment(rrAdj, makeSignedRequest("POST", "/api/stock-adjustment", map[string]any{
		"product_id": 1, "quantity": 5, "type": "in", "reason": "test",
	}, adminTok))
	if rrAdj.Code != http.StatusConflict {
		t.Fatalf("expected 409 adjustment during opname, got %d", rrAdj.Code)
	}

	rrUpd := httptest.NewRecorder()
	handleUpdateProduct(rrUpd, makeSignedRequest("PUT", "/api/products/1", map[string]any{
		"name": "Mie Goreng", "price": 5000, "stock": 99,
	}, adminTok))
	if rrUpd.Code != http.StatusConflict {
		t.Fatalf("expected 409 product stock edit during opname, got %d", rrUpd.Code)
	}
	_ = mockDB
}

func TestWave1_MemberTransactionsJoin_AndAISettingsShortSecret(t *testing.T) {
	mockDB, cleanup := setupWave1TestDB(t)
	defer cleanup()

	mockDB.Exec(`INSERT INTO transactions (tx_id, total, grand_total, payment, member_id, cashier, status)
		VALUES ('TX-MEM-1', 15000, 15000, 'QRIS', 'YMB-MEM1', 'kasir1', 'completed')`)

	rrMem := httptest.NewRecorder()
	handleMemberTransactions(rrMem, httptest.NewRequest("GET", "/api/members/YMB-MEM1/transactions", nil))
	if rrMem.Code != http.StatusOK || !strings.Contains(rrMem.Body.String(), "TX-MEM-1") {
		t.Fatalf("expected member tx TX-MEM-1, got %d: %s", rrMem.Code, rrMem.Body.String())
	}

	// 2-char ai_webhook_secret must not panic
	rrAI := httptest.NewRecorder()
	handleGetAISettings(rrAI, httptest.NewRequest("GET", "/api/ai/settings", nil))
	if rrAI.Code != http.StatusOK || !strings.Contains(rrAI.Body.String(), `"ai_webhook_secret":"****"`) {
		t.Fatalf("expected masked short secret without panic, got %d: %s", rrAI.Code, rrAI.Body.String())
	}
}
