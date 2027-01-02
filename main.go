package main

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"
	"strings"

	_ "modernc.org/sqlite"
	_ "github.com/tursodatabase/libsql-client-go/libsql"
	"golang.org/x/crypto/bcrypt"
)

var db *sql.DB

// Session store with expiry
type session struct {
	role      string
	username  string
	expiresAt time.Time
}

var (
	sessions   = make(map[string]*session)
	sessionsMu sync.RWMutex
)

func createSession(role string, username string) string {
	b := make([]byte, 32)
	rand.Read(b)
	token := hex.EncodeToString(b)
	expiresAt := time.Now().Add(8 * time.Hour) // 8 jam per shift
	sessionsMu.Lock()
	sessions[token] = &session{
		role:      role,
		username:  username,
		expiresAt: expiresAt,
	}
	sessionsMu.Unlock()

	// Persist synchronously to DB for serverless/distributed environments (like Vercel)
	if db != nil {
		if _, err := db.Exec("INSERT OR REPLACE INTO active_sessions (token, role, username, expires_at) VALUES (?, ?, ?, ?)",
			token, role, username, expiresAt.Format(time.RFC3339)); err != nil {
			fmt.Printf("[Session] Failed to persist session: %v\n", err)
		}
	}
	return token
}

func parseSessionExpiry(expStr string) (time.Time, error) {
	s := strings.TrimSpace(expStr)
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05+07:00",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	wib := time.FixedZone("WIB", 7*3600)
	return time.ParseInLocation("2006-01-02 15:04:05", s, wib)
}

func validateSession(token string) (string, bool) {
	token = strings.TrimPrefix(token, "Bearer ")
	token = strings.TrimPrefix(token, "bearer ")
	token = strings.TrimSpace(token)

	sessionsMu.RLock()
	s, ok := sessions[token]
	sessionsMu.RUnlock()
	if ok {
		if time.Now().After(s.expiresAt) {
			deleteSession(token)
			return "", false
		}
		return s.role, true
	}

	// Fallback to database check for serverless lambdas
	if db != nil {
		var role, username, expStr string
		err := db.QueryRow("SELECT role, username, CAST(expires_at AS TEXT) FROM active_sessions WHERE token=?", token).Scan(&role, &username, &expStr)
		if err == nil {
			exp, parseErr := parseSessionExpiry(expStr)
			if parseErr == nil && time.Now().Before(exp) {
				sessionsMu.Lock()
				sessions[token] = &session{
					role:      role,
					username:  username,
					expiresAt: exp,
				}
				sessionsMu.Unlock()
				return role, true
			} else {
				deleteSession(token)
			}
		}
	}

	return "", false
}

func deleteSession(token string) {
	token = strings.TrimPrefix(token, "Bearer ")
	token = strings.TrimPrefix(token, "bearer ")
	token = strings.TrimSpace(token)

	sessionsMu.Lock()
	delete(sessions, token)
	sessionsMu.Unlock()
	if db != nil {
		db.Exec("DELETE FROM active_sessions WHERE token=?", token)
	}
}

func revokeUserSessions(username, exceptToken string) {
	exceptToken = normalizeSessionToken(exceptToken)
	sessionsMu.Lock()
	for token, s := range sessions {
		if s.username == username && token != exceptToken {
			delete(sessions, token)
		}
	}
	sessionsMu.Unlock()
	if db != nil {
		if exceptToken != "" {
			db.Exec("DELETE FROM active_sessions WHERE username=? AND token!=?", username, exceptToken)
		} else {
			db.Exec("DELETE FROM active_sessions WHERE username=?", username)
		}
	}
}

func updateUserSessionsUsername(oldUsername, newUsername string) {
	if oldUsername == "" || newUsername == "" || oldUsername == newUsername {
		return
	}
	sessionsMu.Lock()
	for _, s := range sessions {
		if s.username == oldUsername {
			s.username = newUsername
		}
	}
	sessionsMu.Unlock()
	if db != nil {
		_, _ = db.Exec("UPDATE active_sessions SET username = ? WHERE username = ?", newUsername, oldUsername)
	}
}

func cleanupSessions() {
	for {
		time.Sleep(5 * time.Minute)
		now := time.Now()

		// Clean expired sessions in memory & DB
		sessionsMu.Lock()
		for token, s := range sessions {
			if now.After(s.expiresAt) {
				delete(sessions, token)
			}
		}
		sessionsMu.Unlock()
		if db != nil {
			db.Exec("DELETE FROM active_sessions WHERE expires_at < ?", now.Format(time.RFC3339))
		}
		pruneUsedOverrideTokens()

		// Clean expired CSRF tokens
		csrfTokens.Lock()
		for token, entry := range csrfTokens.data {
			if now.After(entry.expiresAt) {
				delete(csrfTokens.data, token)
			}
		}
		csrfTokens.Unlock()

		// Clean expired display tokens
		displayTokens.Lock()
		for token, exp := range displayTokens.data {
			if now.After(exp) {
				delete(displayTokens.data, token)
			}
		}
		displayTokens.Unlock()

		// Clean stale rate limiter entries
		loginAttempts.Lock()
		for key, attempts := range loginAttempts.data {
			var valid []time.Time
			for _, t := range attempts {
				if now.Sub(t) < 10*time.Minute {
					valid = append(valid, t)
				}
			}
			if len(valid) == 0 {
				delete(loginAttempts.data, key)
			} else {
				loginAttempts.data[key] = valid
			}
		}
		loginAttempts.Unlock()
	}
}

// Generate secure random ID
func generateID(prefix string, length int) string {
	b := make([]byte, length)
	rand.Read(b)
	return fmt.Sprintf("%s%s", prefix, hex.EncodeToString(b)[:length*2])
}

type Product struct {
	ID             int     `json:"id"`
	SKU            string  `json:"sku"`
	Planogram      string  `json:"planogram"`
	Name           string  `json:"name"`
	Description   string  `json:"description,omitempty"`
	Price         int     `json:"price"`
	Cost          int     `json:"cost,omitempty"`
	Category      string  `json:"category"`
	Stock         int     `json:"stock"`
	ReservedStock int     `json:"reserved_stock"`
	OnlineStock   int     `json:"online_stock"`
	MinStock      int     `json:"min_stock,omitempty"`
	Unit          string  `json:"unit"`
	Barcode       string  `json:"barcode"`
	PromoPrice    int     `json:"promo_price"`
	PromoActive   int     `json:"promo_active"`
	TaxRate       float64 `json:"tax_rate"`
	Active        int     `json:"active"`
	ImageURL      string  `json:"image_url,omitempty"`
	IsOpnameLocked bool   `json:"is_opname_locked"`
}

type Transaction struct {
	ID         int     `json:"id"`
	TxID       string  `json:"tx_id"`
	ShiftID    *int    `json:"shift_id"`
	Total      int     `json:"total"`
	Discount   int     `json:"discount"`
	Tax        int     `json:"tax"`
	GrandTotal int     `json:"grand_total"`
	Payment    string  `json:"payment"`
	AmountPaid int     `json:"amount_paid"`
	ChangeAmt  int     `json:"change_amount"`
	Customer   string  `json:"customer_name"`
	MemberID   *string `json:"member_id"`
	Cashier    string  `json:"cashier"`
	Notes      string  `json:"notes"`
	Status     string  `json:"status"`
	CreatedAt  string  `json:"created_at"`
}

type TxItem struct {
	ID        int    `json:"id"`
	TxID      string `json:"tx_id"`
	ProductID int    `json:"product_id"`
	Name      string `json:"name"`
	Qty       int    `json:"qty"`
	Price     int    `json:"price"`
	Discount  int    `json:"discount"`
	Subtotal  int    `json:"subtotal"`
	Notes     string `json:"notes"`
}

type Shift struct {
	ID           int     `json:"id"`
	ShiftName    string  `json:"shift_name"`
	Cashier      string  `json:"cashier"`
	CashierName  string  `json:"cashier_name,omitempty"`
	OpenedAt     string  `json:"opened_at"`
	ClosedAt     *string `json:"closed_at"`
	OpeningCash  int     `json:"opening_cash"`
	ClosingCash  int     `json:"closing_cash"`
	ExpectedCash int     `json:"expected_cash"`
	CashSales    int     `json:"cash_sales"`
	CashIn       int     `json:"cash_in"`
	CashOut      int     `json:"cash_out"`
	Discrepancy  int     `json:"cash_discrepancy"`
	TotalSales   int     `json:"total_sales"`
	TotalTx      int     `json:"total_tx"`
	Status       string  `json:"status"`
}

type CashLog struct {
	ID          int    `json:"id"`
	ShiftID     int    `json:"shift_id"`
	Type        string `json:"type"`
	Amount      int    `json:"amount"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
}

type Member struct {
	ID       int    `json:"id"`
	MemberID string `json:"member_id"`
	Name     string `json:"name"`
	Phone    string `json:"phone"`
	Email    string `json:"email"`
	Points   int    `json:"points"`
	Tier     string `json:"tier"`
	Active   int    `json:"active"`
}

type User struct {
	ID              int    `json:"id"`
	Username        string `json:"username"`
	Password        string `json:"-"`
	DisplayName     string `json:"display_name"`
	Role            string `json:"role"`
	Active          int    `json:"active"`
	PasswordChanged int    `json:"password_changed"`
}

type StockOpnameSession struct {
	ID         int64   `json:"id"`
	CreatedAt  string  `json:"created_at"`
	OpnameDate string  `json:"opname_date,omitempty"`
	Notes      string  `json:"notes,omitempty"`
	CreatedBy  string  `json:"created_by"`
	Status     string  `json:"status"`
	ClosedAt   *string `json:"closed_at,omitempty"`
}

type StockOpnameItem struct {
	ID          int64   `json:"id"`
	SessionID   int64   `json:"session_id"`
	ProductID   int64   `json:"product_id"`
	SystemQty   int64   `json:"system_qty"`
	PhysicalQty *int64  `json:"physical_qty,omitempty"`
	Difference  *int64  `json:"difference,omitempty"`
	ScannedAt   *string `json:"scanned_at,omitempty"`
	User        *string `json:"user,omitempty"`
}

type CartItemReq struct {
	ProductID      int     `json:"product_id"`
	Qty            int     `json:"qty"`
	Notes          string  `json:"notes"`
	Discount       float64 `json:"discount"`
	DiscountType   string  `json:"discount_type,omitempty"` // "nominal" or "percent"
	Name           string  `json:"name,omitempty"`
	Price          int     `json:"price,omitempty"`
	OverridePrice  int     `json:"override_price,omitempty"`
	OverrideToken  string  `json:"override_token,omitempty"`
	OverrideReason string  `json:"override_reason,omitempty"`
}

type CheckoutReq struct {
	Items         []CartItemReq `json:"items"`
	Payment       string        `json:"payment"`
	Discount      int           `json:"discount"`
	DiscountType  string        `json:"discount_type,omitempty"` // "nominal" or "percent"
	Infaq         int           `json:"infaq,omitempty"`
	AmountPaid    int           `json:"amount_paid"`
	CustomerName  string        `json:"customer_name"`
	MemberID      string        `json:"member_id"`
	Cashier       string        `json:"cashier"`
	ShiftID       int           `json:"shift_id"`
	Notes         string        `json:"notes"`
}

type HoldReq struct {
	Items        json.RawMessage `json:"items"`
	CustomerName string          `json:"customer_name"`
}

func getDataDir() string {
	exe, err := os.Executable()
	if err != nil {
		return "."
	}
	return filepath.Dir(exe)
}

func initDB() {
	offlineOnly := os.Getenv("POS_OFFLINE_ONLY") == "1"
	var tursoURL, tursoToken string
	if offlineOnly {
		fmt.Printf("[POS] POS_OFFLINE_ONLY=1 active: cloud sync disabled (pure local SQLite)\n")
	} else {
		// Read config: env vars first, then config.json fallback
		tursoURL = os.Getenv("TURSO_DATABASE_URL")
		tursoToken = os.Getenv("TURSO_AUTH_TOKEN")

		// Fallback: read from external config.json (never embedded in binary/git)
		if tursoURL == "" || tursoToken == "" {
			extURL, extToken := loadExternalConfig()
			if extURL != "" || extToken != "" {
				if tursoURL == "" {
					tursoURL = extURL
				}
				if tursoToken == "" {
					tursoToken = extToken
				}
				fmt.Printf("[POS] Config loaded from external config.json\n")
			}
		}
	}

	isVercel := !offlineOnly && os.Getenv("VERCEL") == "1"

	if isVercel && tursoURL != "" && tursoToken != "" {
		httpTursoURL := strings.TrimSpace(tursoURL)
		if strings.HasPrefix(httpTursoURL, "libsql://") {
			httpTursoURL = "https://" + strings.TrimPrefix(httpTursoURL, "libsql://")
		}
		connStr := fmt.Sprintf("%s?authToken=%s", httpTursoURL, strings.TrimSpace(tursoToken))
		var err error
		db, err = sql.Open("libsql", connStr)
		if err != nil {
			fmt.Printf("[POS] Turso connection initialization failed: %v\n", err)
			db = nil
		} else {
			db.SetMaxOpenConns(10)
			fmt.Printf("[POS] DB: Turso Cloud active (Vercel Serverless HTTPS: %s)\n", httpTursoURL)
			// Fast-path for Vercel cold starts: skip 60+ sequential DDL/seed round-trips if schema v10 is already applied
			var migrated int
			if qErr := db.QueryRow("SELECT COUNT(*) FROM schema_migrations WHERE version >= 10").Scan(&migrated); qErr == nil && migrated > 0 {
				fmt.Printf("[POS] Schema v10 already applied on Turso; skipping cold-start migrations\n")
				return
			}
			go func() {
				db.Exec("UPDATE transactions SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE shifts SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE cash_log SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE inventory_movements SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE users SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE products SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE attendance SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE stock_opname_sessions SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE stock_opname_items SET sync_status = 'synced' WHERE sync_status != 'synced'")
				db.Exec("UPDATE members SET sync_status = 'synced' WHERE sync_status != 'synced'")
			}()
		}
	}

	// For local desktop app or fallback: always use Local SQLite as primary DB (offline-first)
	if db == nil {
		dir := getDataDir()
		dbPath := filepath.Join(dir, "ymb-mart.db")
		var err error
		db, err = sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)")
		if err != nil {
			log.Fatal(err)
		}
		// Crucial for SQLite: serialize through single connection to prevent SQLITE_BUSY locking
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)
		db.Exec("PRAGMA journal_mode = WAL")
		db.Exec("PRAGMA busy_timeout = 5000")
		db.Exec("PRAGMA foreign_keys = ON")
		fmt.Printf("[POS] DB: Local SQLite active (offline-first mode: %s)\n", dbPath)
	}

	tables := `
	CREATE TABLE IF NOT EXISTS products (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		sku TEXT UNIQUE NOT NULL, planogram TEXT DEFAULT '', name TEXT NOT NULL,
		price INTEGER DEFAULT 0, cost INTEGER DEFAULT 0,
		category TEXT DEFAULT 'Umum', stock INTEGER DEFAULT 0,
		unit TEXT DEFAULT 'pcs', barcode TEXT DEFAULT '',
		promo_price INTEGER DEFAULT 0, promo_active INTEGER DEFAULT 0,
		tax_rate REAL DEFAULT -1,
		image_url TEXT DEFAULT '',
		active INTEGER DEFAULT 1, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE IF NOT EXISTS categories (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT UNIQUE NOT NULL, icon TEXT DEFAULT '📦'
	);
	CREATE TABLE IF NOT EXISTS transactions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tx_id TEXT UNIQUE NOT NULL, shift_id INTEGER,
		total INTEGER DEFAULT 0, discount INTEGER DEFAULT 0,
		tax INTEGER DEFAULT 0, grand_total INTEGER DEFAULT 0,
		payment TEXT DEFAULT 'CASH', amount_paid INTEGER DEFAULT 0,
		change_amount INTEGER DEFAULT 0, customer_name TEXT DEFAULT '',
		member_id INTEGER DEFAULT NULL, cashier TEXT DEFAULT 'kasir',
		notes TEXT DEFAULT '', status TEXT DEFAULT 'completed',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE IF NOT EXISTS tx_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		tx_id TEXT NOT NULL, product_id INTEGER,
		name TEXT NOT NULL, qty INTEGER DEFAULT 1,
		price INTEGER DEFAULT 0, discount INTEGER DEFAULT 0,
		subtotal INTEGER DEFAULT 0, notes TEXT DEFAULT ''
	);
	CREATE TABLE IF NOT EXISTS users (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT UNIQUE NOT NULL, password TEXT NOT NULL,
		display_name TEXT DEFAULT '', role TEXT DEFAULT 'kasir',
		active INTEGER DEFAULT 1
	);
	CREATE TABLE IF NOT EXISTS shifts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		shift_name TEXT NOT NULL, cashier TEXT NOT NULL,
		opened_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		closed_at TIMESTAMP DEFAULT NULL,
		opening_cash INTEGER DEFAULT 0, closing_cash INTEGER DEFAULT 0,
		expected_cash INTEGER DEFAULT 0, cash_sales INTEGER DEFAULT 0,
		cash_in INTEGER DEFAULT 0, cash_out INTEGER DEFAULT 0, cash_discrepancy INTEGER DEFAULT 0,
		total_sales INTEGER DEFAULT 0, total_tx INTEGER DEFAULT 0,
		status TEXT DEFAULT 'open'
	);
	CREATE TABLE IF NOT EXISTS cash_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		shift_id INTEGER, type TEXT NOT NULL,
		amount INTEGER DEFAULT 0, description TEXT DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE IF NOT EXISTS members (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		member_id TEXT UNIQUE NOT NULL, name TEXT NOT NULL,
		phone TEXT DEFAULT '', email TEXT DEFAULT '',
		pin_hash TEXT DEFAULT '',
		points INTEGER DEFAULT 0, tier TEXT DEFAULT 'basic',
		active INTEGER DEFAULT 1, created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE IF NOT EXISTS holds (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		hold_id TEXT UNIQUE NOT NULL, items_json TEXT NOT NULL,
		customer_name TEXT DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	);
	CREATE TABLE IF NOT EXISTS settings (
		key TEXT PRIMARY KEY, value TEXT NOT NULL,
		sync_status TEXT DEFAULT 'synced'
	);
	CREATE TABLE IF NOT EXISTS attendance (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER,
		username TEXT NOT NULL,
		cashier_name TEXT NOT NULL,
		type TEXT NOT NULL,
		date TEXT NOT NULL,
		time TEXT NOT NULL,
		notes TEXT DEFAULT '',
		device_info TEXT DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		sync_status TEXT DEFAULT 'pending'
	);`
	db.Exec(tables)
	db.Exec("CREATE INDEX IF NOT EXISTS idx_attendance_date ON attendance(date)")
	db.Exec("CREATE INDEX IF NOT EXISTS idx_attendance_user ON attendance(username)")

	// Create inventory_movements table
	db.Exec(`CREATE TABLE IF NOT EXISTS inventory_movements (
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
		FOREIGN KEY (product_id) REFERENCES products(id)
	)`)

	// Create idempotency_keys table
	db.Exec(`CREATE TABLE IF NOT EXISTS idempotency_keys (
		key TEXT PRIMARY KEY,
		action TEXT NOT NULL,
		response_json TEXT NOT NULL,
		payload_hash TEXT NOT NULL DEFAULT '',
		status_code INTEGER DEFAULT 200,
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		expires_at TIMESTAMP NOT NULL
	)`)

	// Schema migrations
	db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (
		version INTEGER PRIMARY KEY,
		name TEXT NOT NULL,
		applied_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		checksum TEXT DEFAULT ''
	)`)

	db.Exec(`CREATE TABLE IF NOT EXISTS customer_push_tokens (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		customer_phone TEXT NOT NULL,
		push_token TEXT NOT NULL,
		device_name TEXT DEFAULT '',
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		UNIQUE(customer_phone, push_token)
	)`)

	db.Exec(`CREATE TABLE IF NOT EXISTS audit_log (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		action TEXT NOT NULL, entity TEXT DEFAULT '',
		entity_id TEXT DEFAULT '', user TEXT DEFAULT '',
		details TEXT DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
	)`)
	db.Exec(`CREATE TABLE IF NOT EXISTS active_sessions (
		token TEXT PRIMARY KEY,
		role TEXT NOT NULL,
		username TEXT NOT NULL,
		expires_at TEXT NOT NULL
	)`)

	// Tables for Mobile App Online Orders & Customer Addresses
	db.Exec(`CREATE TABLE IF NOT EXISTS customer_addresses (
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
	)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_cust_addr_phone ON customer_addresses(phone)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_cust_addr_member ON customer_addresses(member_id)`)

	db.Exec(`CREATE TABLE IF NOT EXISTS online_orders (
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
		driver_name TEXT DEFAULT 'Kurir BMart',
		driver_phone TEXT DEFAULT '',
		eta_minutes INTEGER DEFAULT 15,
		expires_at TIMESTAMP,
		push_token TEXT DEFAULT '',
		created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
		sync_status TEXT DEFAULT 'pending'
	)`)

	db.Exec(`CREATE TABLE IF NOT EXISTS online_order_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		order_id INTEGER NOT NULL,
		order_no TEXT NOT NULL,
		product_id INTEGER NOT NULL,
		product_name TEXT NOT NULL,
		price INTEGER NOT NULL,
		qty INTEGER NOT NULL,
		subtotal INTEGER NOT NULL,
		shopper_note TEXT DEFAULT '',
		FOREIGN KEY (order_id) REFERENCES online_orders(id)
	)`)

	// Stock Opname tables (created BEFORE ALTER TABLE migrations so fresh DBs never miss sync_status)
	db.Exec(`CREATE TABLE IF NOT EXISTS stock_opname_sessions (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		opname_date TEXT,
		notes TEXT,
		created_by TEXT NOT NULL,
		status TEXT DEFAULT 'open' CHECK(status IN ('open', 'closed')),
		closed_at DATETIME,
		sync_status TEXT DEFAULT 'pending'
	)`)
	db.Exec(`CREATE TABLE IF NOT EXISTS stock_opname_items (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		session_id INTEGER NOT NULL,
		product_id INTEGER NOT NULL,
		system_qty INTEGER NOT NULL CHECK(system_qty >= 0),
		physical_qty INTEGER CHECK(physical_qty IS NULL OR physical_qty >= 0),
		difference INTEGER,
		scanned_at DATETIME,
		user TEXT,
		sync_status TEXT DEFAULT 'pending',
		UNIQUE(session_id, product_id),
		FOREIGN KEY (session_id) REFERENCES stock_opname_sessions(id),
		FOREIGN KEY (product_id) REFERENCES products(id)
	)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_opname_items_session ON stock_opname_items(session_id)`)
	db.Exec(`CREATE INDEX IF NOT EXISTS idx_opname_items_product ON stock_opname_items(product_id)`)

	// Migration: add columns that may not exist in older DBs (runs AFTER all CREATE TABLE statements)
	db.Exec("ALTER TABLE users ADD COLUMN password_changed INTEGER DEFAULT 0")
	db.Exec("ALTER TABLE users ADD COLUMN sync_status TEXT DEFAULT 'synced'")
	db.Exec("ALTER TABLE users ADD COLUMN prev_username TEXT DEFAULT ''")
	db.Exec("ALTER TABLE products ADD COLUMN tax_rate REAL DEFAULT -1")
	db.Exec("ALTER TABLE products ADD COLUMN description TEXT DEFAULT ''")
	db.Exec("ALTER TABLE products ADD COLUMN min_stock INTEGER DEFAULT 0")
	db.Exec("ALTER TABLE products ADD COLUMN reserved_stock INTEGER DEFAULT 0")
	db.Exec("ALTER TABLE products ADD COLUMN image_url TEXT DEFAULT ''")
	db.Exec("ALTER TABLE products ADD COLUMN planogram TEXT DEFAULT ''")
	db.Exec("ALTER TABLE products ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE transactions ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE shifts ADD COLUMN cash_in INTEGER DEFAULT 0")
	db.Exec("ALTER TABLE shifts ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE cash_log ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE inventory_movements ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE attendance ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE stock_opname_sessions ADD COLUMN opname_date TEXT")
	db.Exec("ALTER TABLE stock_opname_sessions ADD COLUMN notes TEXT")
	db.Exec("ALTER TABLE stock_opname_sessions ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE stock_opname_items ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE members ADD COLUMN pin_hash TEXT DEFAULT ''")
	db.Exec("ALTER TABLE members ADD COLUMN sync_status TEXT DEFAULT 'pending'")
	db.Exec("ALTER TABLE tx_items ADD COLUMN override_price INTEGER DEFAULT 0")
	db.Exec("ALTER TABLE tx_items ADD COLUMN override_manager TEXT DEFAULT ''")
	db.Exec("ALTER TABLE tx_items ADD COLUMN override_reason TEXT DEFAULT ''")
	db.Exec("ALTER TABLE online_orders ADD COLUMN delivery_lat REAL DEFAULT 0")
	db.Exec("ALTER TABLE online_orders ADD COLUMN delivery_lng REAL DEFAULT 0")
	db.Exec("ALTER TABLE online_orders ADD COLUMN push_token TEXT DEFAULT ''")
	db.Exec("ALTER TABLE settings ADD COLUMN sync_status TEXT DEFAULT 'synced'")

	db.Exec("INSERT OR IGNORE INTO schema_migrations (version,name,checksum) VALUES (1,'initial','v2.2')")

	// Seed data
	cats := [][2]string{{"Makanan", "🍜"}, {"Minuman", "🥤"}, {"Snack", "🍿"}, {"Lainnya", "📦"}}
	for _, c := range cats {
		db.Exec("INSERT OR IGNORE INTO categories (name, icon) VALUES (?, ?)", c[0], c[1])
	}

	// Ensure default admin user exists
	var adminCount int
	db.QueryRow("SELECT COUNT(*) FROM users WHERE role='admin'").Scan(&adminCount)
	if adminCount == 0 {
		hash, _ := bcrypt.GenerateFromPassword([]byte("admin123"), 10)
		db.Exec("INSERT INTO users (username,password,display_name,role) VALUES (?,?,?,?)", "admin", string(hash), "Admin Utama", "admin")
	}

	settings := map[string]string{
		"store_name":   "BMart",
		"opening_cash": "500000",
		"store_address": "Jl. Tole Iskandar No.KM. 3, Mekar Jaya, Kec. Sukmajaya, Kota Depok, Jawa Barat 16411",
		"store_phone":  "081234567890",
		"ad_title":     "Promo Spesial Hari Ini!",
		"ad_desc":      "Dapatkan diskon menarik untuk semua produk pilihan",
		"ad_marquee":   "🎉 Promo Spesial! Diskon menarik untuk semua produk! 🎉",
		"ad_cards":     "[]",
		"qris_merchant":       "POS Simulator",
		"qris_amount":         "0",
		"ppn_rate":            "0",
		"low_stock_threshold": "10",
		"public_presensi_url": "https://ymb-mart.vercel.app",
		"etrans_admin_fee":    "1500",
		"store_lat":           "-6.4042",
		"store_lng":           "106.8415",
		"max_delivery_km":     "2",
		"qris_image_data":      "",
		"qris_merchant_name":   "BMart (ShopeePay QRIS)",
		"receipt_logo_data":        "/logo-bmart-thermal.png",
		"thermal_printer_name":     "",
		"thermal_auto_open_drawer": "cash",
		"courier_name":             "Kurir BMart",
		"courier_phone":       "",
		"courier_vehicle":     "",
	}
	for k, v := range settings {
		db.Exec("INSERT OR IGNORE INTO settings (key,value) VALUES (?,?)", k, v)
	}
	db.Exec("UPDATE settings SET value='https://ymb-mart.vercel.app' WHERE key='public_presensi_url' AND (value='' OR value LIKE '%localhost%' OR value LIKE '%127.0.0.1%')")
	db.Exec("UPDATE settings SET value='BMart', sync_status='pending' WHERE key='store_name' AND (value='YMB Mart' OR value LIKE '%Baiturrahman Mart%' OR value='Masjid Jami'' Baiturrahman')")
	db.Exec("UPDATE settings SET value='BMart (ShopeePay QRIS)', sync_status='pending' WHERE key='qris_merchant_name' AND (value LIKE '%Baiturrahman Mart%' OR value LIKE '%YMB Mart%')")
	db.Exec("UPDATE settings SET value='Kurir BMart', sync_status='pending' WHERE key='courier_name' AND (value LIKE '%Baiturrahman Mart%' OR value LIKE '%YMB Mart%')")
	for _, sKey := range []string{"ad_title", "ad_marquee", "ad_desc", "receipt_footer"} {
		db.Exec("UPDATE settings SET value=REPLACE(REPLACE(value, 'Baiturrahman Mart', 'BMart'), 'YMB Mart', 'BMart'), sync_status='pending' WHERE key=? AND (value LIKE '%Baiturrahman Mart%' OR value LIKE '%YMB Mart%')", sKey)
	}
	db.Exec("INSERT OR REPLACE INTO schema_migrations (version,name,checksum) VALUES (10,'v2.3.30','add_receipt_logo_setting')")

	// Start background Sync Engine ONLY AFTER all DDL migrations & seeds finish
	if !isVercel && tursoURL != "" && tursoToken != "" {
		InitSyncEngine(tursoURL, tursoToken)
	}

	// Start background cleaner for expired reservations
	go startExpiredOrderReleaser()
}

func startExpiredOrderReleaser() {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if db == nil {
			continue
		}
		count, err := CancelExpiredOrders()
		if err != nil {
			logError("CancelExpiredOrders", err)
		} else if count > 0 {
			log.Printf("[Auto-Cancel] %d pesanan online kedaluwarsa dibatalkan & reserved stock dilepaskan\n", count)
		}
	}
}

var wibLocation = time.FixedZone("WIB", 7*3600)

func nowWIB() time.Time {
	return time.Now().In(wibLocation)
}

func now() string {
	return nowWIB().Format("2006-01-02 15:04:05")
}
