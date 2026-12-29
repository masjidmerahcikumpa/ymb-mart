package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
)

func setupDeliveryRadiusTestDB(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	origDB := db

	mockDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("failed to open sqlite memory db: %v", err)
	}
	mockDB.SetMaxOpenConns(1)

	schema := `
		CREATE TABLE settings (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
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
			min_stock INTEGER DEFAULT 0,
			promo_price INTEGER DEFAULT 0,
			promo_active INTEGER DEFAULT 0,
			active INTEGER DEFAULT 1,
			sync_status TEXT DEFAULT 'pending'
		);
		CREATE TABLE stock_opname_sessions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			status TEXT DEFAULT 'open'
		);
		CREATE TABLE stock_opname_items (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			session_id INTEGER,
			product_id INTEGER
		);
		CREATE TABLE online_orders (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			order_no TEXT UNIQUE NOT NULL,
			member_id TEXT DEFAULT '',
			customer_name TEXT DEFAULT '',
			customer_phone TEXT DEFAULT '',
			fulfillment_type TEXT DEFAULT 'delivery',
			address_text TEXT DEFAULT '',
			delivery_lat REAL DEFAULT 0,
			delivery_lng REAL DEFAULT 0,
			status TEXT DEFAULT 'pending_payment',
			items_subtotal INTEGER DEFAULT 0,
			delivery_fee INTEGER DEFAULT 0,
			discount_amount INTEGER DEFAULT 0,
			infaq_amount INTEGER DEFAULT 0,
			total_amount INTEGER DEFAULT 0,
			payment_method TEXT DEFAULT 'qris',
			payment_status TEXT DEFAULT 'unpaid',
			shopper_notes TEXT DEFAULT '',
			driver_name TEXT DEFAULT '',
			driver_phone TEXT DEFAULT '',
			eta_minutes INTEGER DEFAULT 15,
			expires_at TIMESTAMP,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			sync_status TEXT DEFAULT 'pending',
			push_token TEXT DEFAULT ''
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
			customer_phone TEXT PRIMARY KEY,
			push_token TEXT NOT NULL,
			device_name TEXT DEFAULT 'Mobile App',
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		);
		CREATE TABLE shifts (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			shift_name TEXT NOT NULL,
			cashier TEXT NOT NULL,
			opening_cash INTEGER DEFAULT 0,
			cash_sales INTEGER DEFAULT 0,
			cash_in INTEGER DEFAULT 0,
			cash_out INTEGER DEFAULT 0,
			total_sales INTEGER DEFAULT 0,
			total_tx INTEGER DEFAULT 0,
			status TEXT DEFAULT 'open',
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
			notes TEXT DEFAULT ''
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
	`
	if _, err := mockDB.Exec(schema); err != nil {
		mockDB.Close()
		t.Fatalf("failed to create test schema: %v", err)
	}

	_, err = mockDB.Exec(`INSERT INTO settings (key, value) VALUES
		('store_lat', '-6.4042'),
		('store_lng', '106.8415'),
		('max_delivery_km', '2')`)
	if err != nil {
		mockDB.Close()
		t.Fatalf("failed to seed settings: %v", err)
	}

	_, err = mockDB.Exec(`INSERT INTO products (id, sku, name, price, stock, reserved_stock, min_stock, active)
		VALUES (1, 'SKU-01', 'Beras Pandan Wangi 5kg', 65000, 20, 0, 2, 1)`)
	if err != nil {
		mockDB.Close()
		t.Fatalf("failed to seed product: %v", err)
	}

	db = mockDB
	return mockDB, func() {
		mockDB.Close()
		db = origDB
	}
}

func TestHaversineKm(t *testing.T) {
	if d := haversineKm(-6.4042, 106.8415, -6.4042, 106.8415); d != 0 {
		t.Fatalf("expected 0 km for identical coordinates, got %f", d)
	}

	near := haversineKm(-6.4042, 106.8415, -6.4065, 106.8430)
	if near < 0.25 || near > 0.35 {
		t.Fatalf("expected ~0.30 km for nearby Cikumpa address, got %.3f km", near)
	}

	far := haversineKm(-6.4042, 106.8415, -6.3726, 106.8323)
	if far < 3.4 || far > 3.9 {
		t.Fatalf("expected ~3.66 km for Margonda Depok, got %.3f km", far)
	}
}

func postMobileOrder(t *testing.T, payload MobileOrderReq) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/mobile/orders", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handleMobileCreateOrder(rec, req)

	var resp map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec, resp
}

func TestMobileCreateOrder_DeliveryRadiusValidation(t *testing.T) {
	mockDB, cleanup := setupDeliveryRadiusTestDB(t)
	defer cleanup()

	baseItems := []MobileOrderItemReq{{ProductID: 1, Qty: 1}}

	// 1. Delivery without GPS -> 400 GPS_REQUIRED
	rec, resp := postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Budi",
		CustomerPhone:   "081234567890",
		FulfillmentType: "delivery",
		AddressText:     "Jl. Cikumpa No. 1",
		Items:           baseItems,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when GPS missing, got %d: %v", rec.Code, resp)
	}
	if resp["code"] != "GPS_REQUIRED" {
		t.Fatalf("expected code GPS_REQUIRED, got %v", resp["code"])
	}

	// 2. Delivery outside 2 km (~3.66 km) -> 400 OUT_OF_DELIVERY_RANGE, stock untouched
	rec, resp = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Siti",
		CustomerPhone:   "081234567891",
		FulfillmentType: "delivery",
		AddressText:     "Jl. Margonda Raya, Depok",
		DeliveryLat:     -6.3726,
		DeliveryLng:     106.8323,
		Items:           baseItems,
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when > 2 km, got %d: %v", rec.Code, resp)
	}
	if resp["code"] != "OUT_OF_DELIVERY_RANGE" {
		t.Fatalf("expected code OUT_OF_DELIVERY_RANGE, got %v", resp["code"])
	}
	var reserved int
	_ = mockDB.QueryRow("SELECT reserved_stock FROM products WHERE id=1").Scan(&reserved)
	if reserved != 0 {
		t.Fatalf("expected reserved_stock to remain 0 after rejected order, got %d", reserved)
	}

	// 3. Delivery within 2 km (~0.30 km) -> 200 OK
	rec, resp = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Ahmad",
		CustomerPhone:   "081234567892",
		FulfillmentType: "delivery",
		AddressText:     "Jl. Cikumpa No. 12",
		DeliveryLat:     -6.4065,
		DeliveryLng:     106.8430,
		Items:           baseItems,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for delivery within 2 km, got %d: %v", rec.Code, resp)
	}
	if dist, ok := resp["distance_km"].(float64); !ok || dist <= 0 || math.Abs(dist-0.30) > 0.1 {
		t.Fatalf("expected distance_km ~0.30, got %v", resp["distance_km"])
	}

	// 4. Pickup without GPS -> 200 OK
	rec, resp = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Rina",
		CustomerPhone:   "081234567893",
		FulfillmentType: "pickup",
		AddressText:     "Ambil di Toko",
		Items:           baseItems,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for pickup without GPS, got %d: %v", rec.Code, resp)
	}

	// 5. Pickup with far coordinates -> 200 OK (no radius restriction on pickup)
	rec, resp = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Dedi",
		CustomerPhone:   "081234567894",
		FulfillmentType: "pickup",
		AddressText:     "Ambil di Toko",
		DeliveryLat:     -6.2000,
		DeliveryLng:     106.8000,
		Items:           baseItems,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for pickup even with far coords, got %d: %v", rec.Code, resp)
	}

	// 6. Admin raises max_delivery_km to 5 -> Margonda (~3.66 km) now allowed
	if _, err := mockDB.Exec("UPDATE settings SET value='5' WHERE key='max_delivery_km'"); err != nil {
		t.Fatalf("update max_delivery_km: %v", err)
	}
	rec, resp = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Siti",
		CustomerPhone:   "081234567891",
		FulfillmentType: "delivery",
		AddressText:     "Jl. Margonda Raya, Depok",
		DeliveryLat:     -6.3726,
		DeliveryLng:     106.8323,
		Items:           baseItems,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 after raising max_delivery_km to 5, got %d: %v", rec.Code, resp)
	}
}

func TestMobileOrder_QRISOnlyAndVerificationFlow(t *testing.T) {
	mockDB, cleanup := setupDeliveryRadiusTestDB(t)
	defer cleanup()

	// 1. QRIS order -> awaiting_verification -> admin confirm payment -> stock deducted -> delivering -> completed
	rec, resp := postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Farhan",
		CustomerPhone:   "081200001111",
		FulfillmentType: "pickup",
		PaymentMethod:   "qris",
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 2}},
	})
	if rec.Code != http.StatusCreated || resp["status"] != "pending_payment" {
		t.Fatalf("expected 201 pending_payment for QRIS, got %d: %v", rec.Code, resp)
	}
	qrisOrderNo := resp["order_no"].(string)
	qrisOrderTok, _ := resp["order_token"].(string)

	// Buyer taps "Saya Sudah Bayar" (authenticated via X-Order-Token)
	ctBody, _ := json.Marshal(map[string]string{"order_no": qrisOrderNo})
	ctReq := httptest.NewRequest(http.MethodPost, "/api/mobile/orders/confirm-transfer", bytes.NewReader(ctBody))
	ctReq.Header.Set("Content-Type", "application/json")
	ctReq.Header.Set("X-Order-Token", qrisOrderTok)
	rec = httptest.NewRecorder()
	handleMobileConfirmTransfer(rec, ctReq)
	resp = map[string]interface{}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK || resp["status"] != "awaiting_verification" {
		t.Fatalf("expected 200 awaiting_verification, got %d: %v", rec.Code, resp)
	}

	// Cashier verifies in Shopee Partner and clicks "Konfirmasi Lunas"
	rec, resp = doJSONReq(t, handleAdminConfirmOnlinePayment, http.MethodPost, "/api/admin/online-orders/confirm-payment", map[string]string{
		"order_no": qrisOrderNo,
	})
	if rec.Code != http.StatusOK || resp["status"] != "paid" || resp["payment_status"] != "paid" {
		t.Fatalf("expected 200 paid, got %d: %v", rec.Code, resp)
	}
	var stock, reserved int
	_ = mockDB.QueryRow("SELECT stock, reserved_stock FROM products WHERE id=1").Scan(&stock, &reserved)
	if stock != 18 || reserved != 0 {
		t.Fatalf("expected stock=18, reserved=0 after QRIS confirm, got stock=%d reserved=%d", stock, reserved)
	}
	var txCnt, txItemCnt, movCnt int
	var txPay string
	_ = mockDB.QueryRow("SELECT COUNT(*), COALESCE(MAX(payment),'') FROM transactions WHERE tx_id=?", qrisOrderNo).Scan(&txCnt, &txPay)
	_ = mockDB.QueryRow("SELECT COUNT(*) FROM tx_items WHERE tx_id=?", qrisOrderNo).Scan(&txItemCnt)
	_ = mockDB.QueryRow("SELECT COUNT(*) FROM inventory_movements WHERE reference_id=?", qrisOrderNo).Scan(&movCnt)
	if txCnt != 1 || txPay != "QRIS" || txItemCnt != 1 || movCnt != 1 {
		t.Fatalf("expected ledger rows on QRIS confirm (tx=%d pay=%s items=%d mov=%d)", txCnt, txPay, txItemCnt, movCnt)
	}

	rec, resp = doJSONReq(t, handleMobileUpdateOrderStatus, http.MethodPost, "/api/mobile/orders/status", map[string]string{
		"order_no": qrisOrderNo,
		"status":   "delivering",
	})
	if rec.Code != http.StatusOK || resp["status"] != "delivering" {
		t.Fatalf("expected 200 delivering, got %d: %v", rec.Code, resp)
	}

	rec, resp = doJSONReq(t, handleMobileUpdateOrderStatus, http.MethodPost, "/api/mobile/orders/status", map[string]string{
		"order_no": qrisOrderNo,
		"status":   "completed",
	})
	if rec.Code != http.StatusOK || resp["status"] != "completed" {
		t.Fatalf("expected 200 completed, got %d: %v", rec.Code, resp)
	}

	// 2. COD order must be rejected (HTTP 400 PAYMENT_METHOD_NOT_ALLOWED)
	rec, resp = postMobileOrder(t, MobileOrderReq{
		CustomerName:    "Hasan",
		CustomerPhone:   "081200002222",
		FulfillmentType: "delivery",
		AddressText:     "Jl. Cikumpa No. 9",
		DeliveryLat:     -6.4050,
		DeliveryLng:     106.8420,
		PaymentMethod:   "cod",
		Items:           []MobileOrderItemReq{{ProductID: 1, Qty: 3}},
	})
	if rec.Code != http.StatusBadRequest || resp["code"] != "PAYMENT_METHOD_NOT_ALLOWED" {
		t.Fatalf("expected 400 PAYMENT_METHOD_NOT_ALLOWED for COD, got %d: %v", rec.Code, resp)
	}
}
