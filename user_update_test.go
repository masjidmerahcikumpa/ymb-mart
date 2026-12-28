package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func initUserUpdateTestDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	d.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, password TEXT, display_name TEXT, role TEXT, active INTEGER DEFAULT 1, password_changed INTEGER DEFAULT 1, sync_status TEXT DEFAULT 'synced', prev_username TEXT DEFAULT '')`,
		`CREATE TABLE active_sessions (token TEXT PRIMARY KEY, role TEXT NOT NULL, username TEXT NOT NULL, expires_at TIMESTAMP NOT NULL)`,
		`CREATE TABLE audit_log (id INTEGER PRIMARY KEY AUTOINCREMENT, action TEXT, entity TEXT, entity_id TEXT, user TEXT, details TEXT, created_at TEXT DEFAULT CURRENT_TIMESTAMP)`,
		`CREATE TABLE shifts (id INTEGER PRIMARY KEY AUTOINCREMENT, shift_name TEXT, cashier TEXT, opened_at TEXT, closed_at TEXT, opening_cash INTEGER DEFAULT 0, closing_cash INTEGER DEFAULT 0, expected_cash INTEGER DEFAULT 0, cash_sales INTEGER DEFAULT 0, cash_in INTEGER DEFAULT 0, cash_out INTEGER DEFAULT 0, cash_discrepancy INTEGER DEFAULT 0, total_sales INTEGER DEFAULT 0, total_tx INTEGER DEFAULT 0, status TEXT DEFAULT 'open', sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE transactions (id INTEGER PRIMARY KEY AUTOINCREMENT, tx_id TEXT UNIQUE, shift_id INTEGER, total INTEGER, discount INTEGER, tax INTEGER, grand_total INTEGER, payment TEXT, amount_paid INTEGER, change_amount INTEGER, customer_name TEXT, member_id TEXT, cashier TEXT, notes TEXT, status TEXT DEFAULT 'completed', created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
		`CREATE TABLE attendance (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER, username TEXT, cashier_name TEXT, type TEXT, date TEXT, time TEXT, notes TEXT DEFAULT '', device_info TEXT DEFAULT '', created_at TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE stock_opname_sessions (id INTEGER PRIMARY KEY AUTOINCREMENT, created_at TEXT, opname_date TEXT, notes TEXT, created_by TEXT, status TEXT, closed_at TEXT, sync_status TEXT DEFAULT 'synced')`,
	}
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("exec schema: %v", err)
		}
	}
	return d
}

func TestUserUpdate_AdminAndKasirAndValidation(t *testing.T) {
	origDB := db
	origCloud := cloudDB
	defer func() {
		db = origDB
		cloudDB = origCloud
	}()

	mockDB := initUserUpdateTestDB(t)
	defer mockDB.Close()
	db = mockDB
	cloudDB = nil

	adminHash, _ := bcrypt.GenerateFromPassword([]byte("adminpass"), bcrypt.MinCost)
	kasirHash, _ := bcrypt.GenerateFromPassword([]byte("123456"), bcrypt.MinCost)

	_, err := db.Exec(`INSERT INTO users (id, username, password, display_name, role, active, password_changed, sync_status) VALUES
		(1, 'admin', ?, 'Admin Utama', 'admin', 1, 1, 'synced'),
		(2, 'kasir1', ?, 'Kasir Satu', 'kasir', 1, 1, 'synced')`,
		string(adminHash), string(kasirHash))
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}

	_, _ = db.Exec(`INSERT INTO shifts (shift_name, cashier, opened_at, status) VALUES ('Shift Fulltime', 'admin', '2026-12-28 08:00:00', 'open'), ('Shift Fulltime', 'kasir1', '2026-12-28 08:05:00', 'open')`)
	_, _ = db.Exec(`INSERT INTO transactions (tx_id, shift_id, grand_total, cashier, created_at) VALUES ('TX-1', 1, 10000, 'admin', '2026-12-28 08:10:00')`)
	_, _ = db.Exec(`INSERT INTO attendance (user_id, username, cashier_name, type, date, time, created_at) VALUES (2, 'kasir1', 'Kasir Satu', 'in', '2026-12-28', '08:00', '2026-12-28 08:00:00')`)
	_, _ = db.Exec(`INSERT INTO stock_opname_sessions (created_at, created_by, status) VALUES ('2026-12-28 08:00:00', 'admin', 'open')`)

	adminTok := createSession("admin", "admin")
	kasirTok := createSession("kasir", "kasir1")
	defer func() {
		deleteSession(adminTok)
		deleteSession(kasirTok)
	}()

	router := setupRouter()
	adminCSRF := generateCSRFToken(adminTok)
	kasirCSRF := generateCSRFToken(kasirTok)

	// 1. Admin edits own username and display_name
	body := `{"username":"Bos_BMart","display_name":"Bos BMart"}`
	req := httptest.NewRequest("PUT", "/api/users/1", bytes.NewBufferString(body))
	req.Header.Set("Authorization", adminTok)
	req.Header.Set("X-CSRF-Token", adminCSRF)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("admin edit expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	var uName, dName, prevU, syncSt string
	if err := db.QueryRow("SELECT username, display_name, prev_username, sync_status FROM users WHERE id=1").Scan(&uName, &dName, &prevU, &syncSt); err != nil {
		t.Fatalf("query updated admin: %v", err)
	}
	if uName != "bos_bmart" || dName != "Bos BMart" || prevU != "admin" || syncSt != "pending" {
		t.Fatalf("unexpected admin row: username=%q display=%q prev=%q sync=%q", uName, dName, prevU, syncSt)
	}

	// Verify active in-memory session & DB session updated
	sessionsMu.RLock()
	sessUsername := sessions[adminTok].username
	sessionsMu.RUnlock()
	if sessUsername != "bos_bmart" {
		t.Fatalf("expected in-memory session username='bos_bmart', got %q", sessUsername)
	}
	var dbSessUser string
	_ = db.QueryRow("SELECT username FROM active_sessions WHERE token=?", adminTok).Scan(&dbSessUser)
	if dbSessUser != "bos_bmart" {
		t.Fatalf("expected DB session username='bos_bmart', got %q", dbSessUser)
	}

	// Verify cascade on shifts/transactions/stock_opname_sessions
	var shCashier, txCashier, opBy string
	_ = db.QueryRow("SELECT cashier FROM shifts WHERE id=1").Scan(&shCashier)
	_ = db.QueryRow("SELECT cashier FROM transactions WHERE tx_id='TX-1'").Scan(&txCashier)
	_ = db.QueryRow("SELECT created_by FROM stock_opname_sessions WHERE id=1").Scan(&opBy)
	if shCashier != "bos_bmart" || txCashier != "bos_bmart" || opBy != "bos_bmart" {
		t.Fatalf("expected cascade to bos_bmart, got shift=%q tx=%q opname=%q", shCashier, txCashier, opBy)
	}

	// Verify change password works with new username & same token
	cpReq := httptest.NewRequest("POST", "/api/change-password", bytes.NewBufferString(`{"username":"bos_bmart","old_password":"adminpass","new_password":"newadminpass"}`))
	cpReq.Header.Set("Authorization", adminTok)
	cpReq.Header.Set("X-CSRF-Token", adminCSRF)
	cpRec := httptest.NewRecorder()
	router.ServeHTTP(cpRec, cpReq)
	if cpRec.Code != 200 {
		t.Fatalf("change password with new username expected 200, got %d: %s", cpRec.Code, cpRec.Body.String())
	}

	// 2. Admin edits kasir account
	kReq := httptest.NewRequest("PUT", "/api/users/2", bytes.NewBufferString(`{"username":"ahmad.kasir","display_name":"Ahmad Kasir"}`))
	kReq.Header.Set("Authorization", adminTok)
	kReq.Header.Set("X-CSRF-Token", adminCSRF)
	kRec := httptest.NewRecorder()
	router.ServeHTTP(kRec, kReq)
	if kRec.Code != 200 {
		t.Fatalf("kasir edit expected 200, got %d: %s", kRec.Code, kRec.Body.String())
	}
	var attUser, kShiftCashier string
	_ = db.QueryRow("SELECT username FROM attendance WHERE user_id=2").Scan(&attUser)
	_ = db.QueryRow("SELECT cashier FROM shifts WHERE id=2").Scan(&kShiftCashier)
	if attUser != "ahmad.kasir" || kShiftCashier != "ahmad.kasir" {
		t.Fatalf("expected kasir cascade to ahmad.kasir, got att=%q shift=%q", attUser, kShiftCashier)
	}
	sessionsMu.RLock()
	kSessUser := sessions[kasirTok].username
	sessionsMu.RUnlock()
	if kSessUser != "ahmad.kasir" {
		t.Fatalf("expected kasir session username='ahmad.kasir', got %q", kSessUser)
	}

	// 3. Duplicate username (case-insensitive) -> 400
	dupReq := httptest.NewRequest("PUT", "/api/users/2", bytes.NewBufferString(`{"username":"BOS_BMART","display_name":"Dup"}`))
	dupReq.Header.Set("Authorization", adminTok)
	dupReq.Header.Set("X-CSRF-Token", adminCSRF)
	dupRec := httptest.NewRecorder()
	router.ServeHTTP(dupRec, dupReq)
	if dupRec.Code != 400 {
		t.Fatalf("duplicate username expected 400, got %d: %s", dupRec.Code, dupRec.Body.String())
	}

	// 4. Invalid username -> 400
	for _, bad := range []string{"", "a", "ada spasi", "bad@name!"} {
		payload, _ := json.Marshal(map[string]string{"username": bad, "display_name": "Valid Name"})
		badReq := httptest.NewRequest("PUT", "/api/users/2", bytes.NewReader(payload))
		badReq.Header.Set("Authorization", adminTok)
		badReq.Header.Set("X-CSRF-Token", adminCSRF)
		badRec := httptest.NewRecorder()
		router.ServeHTTP(badRec, badReq)
		if badRec.Code != 400 {
			t.Fatalf("invalid username %q expected 400, got %d: %s", bad, badRec.Code, badRec.Body.String())
		}
	}

	// 5. Non-admin attempting PUT /api/users/1 -> 401
	unauthReq := httptest.NewRequest("PUT", "/api/users/1", bytes.NewBufferString(`{"username":"hacked","display_name":"Hacked"}`))
	unauthReq.Header.Set("Authorization", kasirTok)
	unauthReq.Header.Set("X-CSRF-Token", kasirCSRF)
	unauthRec := httptest.NewRecorder()
	router.ServeHTTP(unauthRec, unauthReq)
	if unauthRec.Code != 401 {
		t.Fatalf("non-admin PUT /api/users/1 expected 401, got %d: %s", unauthRec.Code, unauthRec.Body.String())
	}

	// 6. Sole active admin cannot be deactivated even after rename from 'admin'
	togReq := httptest.NewRequest("POST", "/api/users/1/toggle", bytes.NewBufferString(`{}`))
	togReq.Header.Set("Authorization", adminTok)
	togReq.Header.Set("X-CSRF-Token", adminCSRF)
	togRec := httptest.NewRecorder()
	router.ServeHTTP(togRec, togReq)
	if togRec.Code != 400 {
		t.Fatalf("toggle sole renamed admin expected 400, got %d: %s", togRec.Code, togRec.Body.String())
	}
}

func TestUserUpdate_OfflineRenameTwoWaySync(t *testing.T) {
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

	_, _ = local.Exec("ALTER TABLE users ADD COLUMN prev_username TEXT DEFAULT ''")

	hash, _ := bcrypt.GenerateFromPassword([]byte("admin123"), bcrypt.MinCost)
	_, _ = cloud.Exec(`INSERT INTO users (username, password, display_name, role, active, password_changed, sync_status) VALUES ('admin', ?, 'Admin Lama', 'admin', 1, 1, 'synced')`, string(hash))
	_, _ = cloud.Exec(`INSERT INTO shifts (shift_name, cashier, opened_at, status, sync_status) VALUES ('Shift Fulltime', 'admin', '2026-12-28 08:00:00', 'open', 'synced')`)

	_, _ = local.Exec(`INSERT INTO users (username, password, display_name, role, active, password_changed, sync_status, prev_username) VALUES ('admin_baru', ?, 'Admin Baru', 'admin', 1, 1, 'pending', 'admin')`, string(hash))
	_, _ = local.Exec(`INSERT INTO shifts (shift_name, cashier, opened_at, status, sync_status) VALUES ('Shift Fulltime', 'admin_baru', '2026-12-28 08:00:00', 'open', 'pending')`)

	db = local
	cloudDB = cloud

	// Pull first: must NOT resurrect 'admin' locally
	if err := pullMasterDataFromCloud(); err != nil {
		t.Fatalf("pullMasterDataFromCloud: %v", err)
	}
	var localUserCount int
	_ = local.QueryRow("SELECT COUNT(*) FROM users").Scan(&localUserCount)
	if localUserCount != 1 {
		t.Fatalf("expected 1 local user after pull (no resurrected 'admin'), got %d", localUserCount)
	}

	// Push: must rename 'admin' -> 'admin_baru' in-place on cloud and cascade shift cashier
	if err := pushLocalTransactionsToCloud(map[int]bool{}); err != nil {
		t.Fatalf("pushLocalTransactionsToCloud: %v", err)
	}

	var cloudUserCount int
	_ = cloud.QueryRow("SELECT COUNT(*) FROM users").Scan(&cloudUserCount)
	if cloudUserCount != 1 {
		t.Fatalf("expected 1 cloud user after rename push (no duplicate), got %d", cloudUserCount)
	}
	var cUser, cDisp string
	_ = cloud.QueryRow("SELECT username, display_name FROM users LIMIT 1").Scan(&cUser, &cDisp)
	if cUser != "admin_baru" || cDisp != "Admin Baru" {
		t.Fatalf("unexpected cloud user after rename: username=%q display=%q", cUser, cDisp)
	}
	var cShiftCashier string
	_ = cloud.QueryRow("SELECT cashier FROM shifts LIMIT 1").Scan(&cShiftCashier)
	if cShiftCashier != "admin_baru" {
		t.Fatalf("expected cloud shift cashier='admin_baru', got %q", cShiftCashier)
	}
	var localSyncStatus, localPrev string
	_ = local.QueryRow("SELECT sync_status, prev_username FROM users WHERE username='admin_baru'").Scan(&localSyncStatus, &localPrev)
	if localSyncStatus != "synced" || localPrev != "" {
		t.Fatalf("expected local user synced with empty prev_username, got status=%q prev=%q", localSyncStatus, localPrev)
	}
}
