package main

import (
	"database/sql"
	"testing"
)

func initTwoWaySyncTestSchema(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	d.SetMaxOpenConns(1)

	stmts := []string{
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, password TEXT, display_name TEXT, role TEXT, active INTEGER DEFAULT 1, password_changed INTEGER DEFAULT 0, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE categories (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT UNIQUE, icon TEXT)`,
		`CREATE TABLE products (id INTEGER PRIMARY KEY AUTOINCREMENT, sku TEXT UNIQUE, planogram TEXT DEFAULT '', name TEXT, description TEXT DEFAULT '', price INTEGER DEFAULT 0, cost INTEGER DEFAULT 0, category TEXT DEFAULT 'Umum', stock INTEGER DEFAULT 0, reserved_stock INTEGER DEFAULT 0, min_stock INTEGER DEFAULT 0, unit TEXT DEFAULT 'pcs', barcode TEXT DEFAULT '', promo_price INTEGER DEFAULT 0, promo_active INTEGER DEFAULT 0, tax_rate REAL DEFAULT -1, image_url TEXT DEFAULT '', active INTEGER DEFAULT 1, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE members (id INTEGER PRIMARY KEY AUTOINCREMENT, member_id TEXT UNIQUE, name TEXT, phone TEXT, email TEXT DEFAULT '', points INTEGER DEFAULT 0, tier TEXT DEFAULT 'basic', active INTEGER DEFAULT 1, pin_hash TEXT DEFAULT '', created_at TEXT DEFAULT '', sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE attendance (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER, username TEXT, cashier_name TEXT, type TEXT, date TEXT, time TEXT, notes TEXT DEFAULT '', device_info TEXT DEFAULT '', created_at TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE stock_opname_sessions (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT, opname_date TEXT, notes TEXT, created_by TEXT, status TEXT, closed_at TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE stock_opname_items (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id INTEGER, product_id INTEGER, system_qty INTEGER, physical_qty INTEGER, difference INTEGER, scanned_at TEXT, user TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE online_orders (id INTEGER PRIMARY KEY AUTOINCREMENT, order_no TEXT UNIQUE, member_id TEXT, customer_name TEXT, customer_phone TEXT, fulfillment_type TEXT, address_text TEXT, delivery_lat REAL DEFAULT 0, delivery_lng REAL DEFAULT 0, status TEXT, items_subtotal INTEGER, delivery_fee INTEGER, discount_amount INTEGER, infaq_amount INTEGER, total_amount INTEGER, payment_method TEXT, payment_reference TEXT, payment_status TEXT, shopper_notes TEXT, driver_name TEXT, driver_phone TEXT, eta_minutes INTEGER, expires_at TEXT, push_token TEXT DEFAULT '', created_at TEXT, updated_at TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE online_order_items (id INTEGER PRIMARY KEY AUTOINCREMENT, order_id INTEGER, order_no TEXT, product_id INTEGER, product_name TEXT, price INTEGER, qty INTEGER, subtotal INTEGER, shopper_note TEXT)`,
		`CREATE TABLE customer_addresses (id INTEGER PRIMARY KEY AUTOINCREMENT, member_id TEXT, phone TEXT, label TEXT, recipient_name TEXT, address_line TEXT, benchmark_note TEXT, latitude REAL, longitude REAL, is_primary INTEGER, created_at TEXT, updated_at TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE customer_push_tokens (id INTEGER PRIMARY KEY AUTOINCREMENT, customer_phone TEXT NOT NULL, push_token TEXT NOT NULL, device_name TEXT DEFAULT '', updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP, UNIQUE(customer_phone, push_token))`,
		`CREATE TABLE shifts (id INTEGER PRIMARY KEY AUTOINCREMENT, shift_name TEXT, cashier TEXT, opened_at TEXT, closed_at TEXT, opening_cash INTEGER DEFAULT 0, closing_cash INTEGER DEFAULT 0, expected_cash INTEGER DEFAULT 0, cash_sales INTEGER DEFAULT 0, cash_in INTEGER DEFAULT 0, cash_out INTEGER DEFAULT 0, cash_discrepancy INTEGER DEFAULT 0, total_sales INTEGER DEFAULT 0, total_tx INTEGER DEFAULT 0, status TEXT DEFAULT 'open', sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE cash_log (id INTEGER PRIMARY KEY AUTOINCREMENT, shift_id INTEGER, type TEXT, amount INTEGER, description TEXT, created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE transactions (id INTEGER PRIMARY KEY AUTOINCREMENT, tx_id TEXT UNIQUE, shift_id INTEGER, total INTEGER, discount INTEGER, tax INTEGER, grand_total INTEGER, payment TEXT, amount_paid INTEGER, change_amount INTEGER, customer_name TEXT, member_id TEXT, cashier TEXT, notes TEXT, status TEXT DEFAULT 'completed', created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE tx_items (id INTEGER PRIMARY KEY AUTOINCREMENT, tx_id TEXT, product_id INTEGER, name TEXT, qty INTEGER, price INTEGER, discount INTEGER, subtotal INTEGER, notes TEXT, override_price INTEGER DEFAULT 0, override_manager TEXT DEFAULT '', override_reason TEXT DEFAULT '')`,
		`CREATE TABLE inventory_movements (id INTEGER PRIMARY KEY AUTOINCREMENT, product_id INTEGER, movement_type TEXT, quantity INTEGER, stock_before INTEGER, stock_after INTEGER, reference_type TEXT, reference_id TEXT, source TEXT, reason TEXT, user TEXT, created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
	}
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("exec schema %s: %v", s, err)
		}
	}
	return d
}

func TestTwoWaySync_MultiPCTransactionsShiftsCashLog(t *testing.T) {
	origDB := db
	origCloud := cloudDB
	defer func() {
		db = origDB
		cloudDB = origCloud
	}()

	cloud := initTwoWaySyncTestSchema(t)
	pc1 := initTwoWaySyncTestSchema(t)
	pc2 := initTwoWaySyncTestSchema(t)
	defer cloud.Close()
	defer pc1.Close()
	defer pc2.Close()

	// Seed product on cloud
	_, _ = cloud.Exec(`INSERT INTO products (id, sku, name, price, cost, stock, active, sync_status) VALUES (1, 'ENV', 'rokok envio', 2000, 1000, 50, 1, 'synced')`)

	// PC1 creates shift #1, cash_log #1, and TX-PC1 (Rp 10.000)
	_, _ = pc1.Exec(`INSERT INTO shifts (shift_name, cashier, opened_at, opening_cash, total_sales, total_tx, status, sync_status) VALUES ('Shift Pagi', 'kasir1', '2026-12-25 08:00:00', 500000, 10000, 1, 'open', 'pending')`)
	_, _ = pc1.Exec(`INSERT INTO cash_log (shift_id, type, amount, description, created_at, sync_status) VALUES (1, 'cash_in', 50000, 'Modal tambahan PC1', '2026-12-25 08:05:00', 'pending')`)
	_, _ = pc1.Exec(`INSERT INTO transactions (tx_id, shift_id, total, discount, tax, grand_total, payment, amount_paid, change_amount, customer_name, cashier, notes, status, created_at, sync_status) VALUES ('TX-PC1-001', 1, 10000, 0, 0, 10000, 'CASH', 10000, 0, 'Umum', 'kasir1', '', 'completed', '2026-12-25 20:10:00', 'pending')`)
	_, _ = pc1.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes) VALUES ('TX-PC1-001', 1, 'rokok envio', 5, 2000, 0, 10000, '')`)

	// PC2 creates its OWN shift #1 (same local ID=1!), cash_log #1, and TX-PC2 (Rp 6.000)
	_, _ = pc2.Exec(`INSERT INTO shifts (shift_name, cashier, opened_at, opening_cash, total_sales, total_tx, status, sync_status) VALUES ('Shift Malam', 'kasir2', '2026-12-25 14:00:00', 300000, 6000, 1, 'open', 'pending')`)
	_, _ = pc2.Exec(`INSERT INTO cash_log (shift_id, type, amount, description, created_at, sync_status) VALUES (1, 'cash_drop', 20000, 'Beli es batu PC2', '2026-12-25 15:00:00', 'pending')`)
	_, _ = pc2.Exec(`INSERT INTO transactions (tx_id, shift_id, total, discount, tax, grand_total, payment, amount_paid, change_amount, customer_name, cashier, notes, status, created_at, sync_status) VALUES ('TX-PC2-001', 1, 6000, 0, 0, 6000, 'QRIS', 6000, 0, 'Umum', 'kasir2', '', 'completed', '2026-12-25 20:20:00', 'pending')`)
	_, _ = pc2.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes) VALUES ('TX-PC2-001', 1, 'rokok envio', 3, 2000, 0, 6000, '')`)

	cloudDB = cloud

	// 1. PC1 pushes to cloud
	db = pc1
	if err := pushLocalTransactionsToCloud(); err != nil {
		t.Fatalf("pc1 push: %v", err)
	}

	// 2. PC2 pushes to cloud & pulls from cloud
	db = pc2
	if err := pushLocalTransactionsToCloud(); err != nil {
		t.Fatalf("pc2 push: %v", err)
	}
	if err := pullMasterDataFromCloud(); err != nil {
		t.Fatalf("pc2 pull: %v", err)
	}

	// 3. PC1 pulls from cloud
	db = pc1
	if err := pullMasterDataFromCloud(); err != nil {
		t.Fatalf("pc1 pull: %v", err)
	}

	// 4. Re-pull on PC1 to verify idempotency (zero duplicates)
	if err := pullMasterDataFromCloud(); err != nil {
		t.Fatalf("pc1 second pull: %v", err)
	}

	// Assert both PC1 and PC2 have identical combined totals: 2 tx (Rp 16.000), 2 tx_items, 2 shifts, 2 cash_log
	for label, d := range map[string]*sql.DB{"PC1": pc1, "PC2": pc2} {
		var txCount, sumTotal, itemCount, shiftCount, cashLogCount int
		_ = d.QueryRow("SELECT COUNT(*), COALESCE(SUM(grand_total),0) FROM transactions WHERE status='completed'").Scan(&txCount, &sumTotal)
		_ = d.QueryRow("SELECT COUNT(*) FROM tx_items").Scan(&itemCount)
		_ = d.QueryRow("SELECT COUNT(*) FROM shifts").Scan(&shiftCount)
		_ = d.QueryRow("SELECT COUNT(*) FROM cash_log").Scan(&cashLogCount)

		if txCount != 2 || sumTotal != 16000 {
			t.Fatalf("%s: expected 2 tx totaling 16000, got %d tx totaling %d", label, txCount, sumTotal)
		}
		if itemCount != 2 {
			t.Fatalf("%s: expected 2 tx_items, got %d", label, itemCount)
		}
		if shiftCount != 2 {
			t.Fatalf("%s: expected 2 shifts (no ID collision), got %d", label, shiftCount)
		}
		if cashLogCount != 2 {
			t.Fatalf("%s: expected 2 cash_log entries, got %d", label, cashLogCount)
		}
	}

	// 5. Simulate Turso RFC3339 timestamp formatting + closing shift on PC1 -> must NOT leave phantom open shift
	_, _ = cloud.Exec(`UPDATE shifts SET opened_at = '2026-12-25T08:00:00Z' WHERE cashier = 'kasir1'`)
	db = pc1
	if err := pullMasterDataFromCloud(); err != nil {
		t.Fatalf("pc1 pull rfc3339: %v", err)
	}
	_, _ = pc1.Exec(`UPDATE shifts SET status = 'closed', closed_at = '2026-12-25 16:00:00', sync_status = 'pending' WHERE cashier = 'kasir1'`)
	if err := pushLocalTransactionsToCloud(); err != nil {
		t.Fatalf("pc1 push close: %v", err)
	}
	var openKasir1Cloud int
	_ = cloud.QueryRow("SELECT COUNT(*) FROM shifts WHERE cashier = 'kasir1' AND status = 'open'").Scan(&openKasir1Cloud)
	if openKasir1Cloud != 0 {
		t.Fatalf("expected 0 open shifts for kasir1 in cloud after close, got %d", openKasir1Cloud)
	}
}
