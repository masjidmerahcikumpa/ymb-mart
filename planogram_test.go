package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func setupPlanogramTestDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	d.SetMaxOpenConns(1)
	schema := `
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
		CREATE TABLE stock_opname_sessions (id INTEGER PRIMARY KEY AUTOINCREMENT, status TEXT DEFAULT 'open');
		CREATE TABLE stock_opname_items (id INTEGER PRIMARY KEY AUTOINCREMENT, session_id INTEGER, product_id INTEGER);
	`
	if _, err := d.Exec(schema); err != nil {
		t.Fatalf("schema: %v", err)
	}
	return d
}

func TestPlanogramCRUDAndSearch(t *testing.T) {
	oldDB := db
	d := setupPlanogramTestDB(t)
	db = d
	defer func() {
		db = oldDB
		d.Close()
	}()

	// 1. Add product WITHOUT explicit sku (auto-generated internal key) + planogram
	addBody, _ := json.Marshal(map[string]any{
		"name":      "Le Minerale 600ml",
		"planogram": "F-02-B-01-4-4, G-01-B-01-3-4",
		"price":     2730,
		"cost":      2100,
		"category":  "Minuman",
		"stock":     10,
		"barcode":   "8996001600269",
		"image_url": "/products/p141_le_minerale_600ml.png",
	})
	wAdd := httptest.NewRecorder()
	handleAddProduct(wAdd, httptest.NewRequest(http.MethodPost, "/api/products", bytes.NewReader(addBody)))
	if wAdd.Code != http.StatusOK {
		t.Fatalf("add failed %d: %s", wAdd.Code, wAdd.Body.String())
	}

	var sku, plano, img string
	if err := d.QueryRow("SELECT sku, planogram, image_url FROM products WHERE name='Le Minerale 600ml'").Scan(&sku, &plano, &img); err != nil {
		t.Fatalf("query added: %v", err)
	}
	if sku == "" {
		t.Fatalf("expected auto-generated sku, got empty")
	}
	if plano != "F-02-B-01-4-4, G-01-B-01-3-4" {
		t.Fatalf("unexpected planogram: %q", plano)
	}

	// 2. Search by planogram code
	wSearch := httptest.NewRecorder()
	handleGetProducts(wSearch, httptest.NewRequest(http.MethodGet, "/api/products?search=G-01-B-01", nil))
	if wSearch.Code != http.StatusOK {
		t.Fatalf("search failed %d: %s", wSearch.Code, wSearch.Body.String())
	}
	var results []map[string]any
	if err := json.Unmarshal(wSearch.Body.Bytes(), &results); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(results) != 1 || results[0]["planogram"] != "F-02-B-01-4-4, G-01-B-01-3-4" {
		t.Fatalf("expected 1 match with planogram, got %+v", results)
	}

	// 3. Update planogram (including empty planogram)
	updBody, _ := json.Marshal(map[string]any{
		"name":      "Le Minerale 600ml",
		"planogram": "F-02-B-01-4-4",
		"price":     2730,
		"stock":     10,
		"barcode":   "8996001600269",
		"image_url": "/products/p141_le_minerale_600ml.png",
	})
	wUpd := httptest.NewRecorder()
	handleUpdateProduct(wUpd, httptest.NewRequest(http.MethodPut, "/api/products/1", bytes.NewReader(updBody)))
	if wUpd.Code != http.StatusOK {
		t.Fatalf("update failed %d: %s", wUpd.Code, wUpd.Body.String())
	}
	d.QueryRow("SELECT planogram FROM products WHERE id=1").Scan(&plano)
	if plano != "F-02-B-01-4-4" {
		t.Fatalf("expected updated planogram, got %q", plano)
	}

	// Clear planogram to empty
	updEmpty, _ := json.Marshal(map[string]any{
		"name":      "Le Minerale 600ml",
		"planogram": "",
		"price":     2730,
		"stock":     10,
	})
	wEmpty := httptest.NewRecorder()
	handleUpdateProduct(wEmpty, httptest.NewRequest(http.MethodPut, "/api/products/1", bytes.NewReader(updEmpty)))
	if wEmpty.Code != http.StatusOK {
		t.Fatalf("update empty failed %d: %s", wEmpty.Code, wEmpty.Body.String())
	}
	d.QueryRow("SELECT planogram FROM products WHERE id=1").Scan(&plano)
	if plano != "" {
		t.Fatalf("expected empty planogram, got %q", plano)
	}
}

func TestPlanogramSyncTwoWay(t *testing.T) {
	oldDB, oldCloud := db, cloudDB
	local := setupPlanogramTestDB(t)
	cloud := setupPlanogramTestDB(t)
	// Add extra tables expected by pullFromCloud if needed
	db = local
	cloudDB = cloud
	defer func() {
		db, cloudDB = oldDB, oldCloud
		local.Close()
		cloud.Close()
	}()

	_, err := local.Exec(`INSERT INTO products (sku, planogram, name, price, cost, stock, image_url, sync_status)
		VALUES ('SKU-SYNC-1', 'A-02-B-01-2-5', 'Kecap ABC 130ml', 6982, 6650, 10, '/products/p1.png', 'pending')`)
	if err != nil {
		t.Fatalf("insert local: %v", err)
	}
	if _, err := pushLocalProductsToCloud(); err != nil {
		t.Fatalf("pushLocalProductsToCloud: %v", err)
	}
	var cPlano, cImg string
	if err := cloud.QueryRow("SELECT planogram, image_url FROM products WHERE sku='SKU-SYNC-1'").Scan(&cPlano, &cImg); err != nil {
		t.Fatalf("query cloud: %v", err)
	}
	if cPlano != "A-02-B-01-2-5" || cImg != "/products/p1.png" {
		t.Fatalf("cloud mismatch: planogram=%q image_url=%q", cPlano, cImg)
	}

	// Update planogram on cloud, ensure second push doesn't duplicate
	_, _ = local.Exec("UPDATE products SET planogram='A-02-B-01-2-5, G-01-B-01-1-1', sync_status='pending' WHERE sku='SKU-SYNC-1'")
	if _, err := pushLocalProductsToCloud(); err != nil {
		t.Fatalf("push 2: %v", err)
	}
	var cnt int
	cloud.QueryRow("SELECT COUNT(*) FROM products").Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("expected 1 product in cloud (no duplicates), got %d", cnt)
	}
	cloud.QueryRow("SELECT planogram FROM products WHERE sku='SKU-SYNC-1'").Scan(&cPlano)
	if cPlano != "A-02-B-01-2-5, G-01-B-01-1-1" {
		t.Fatalf("expected updated cloud planogram, got %q", cPlano)
	}
}

func TestStaticProductsHandler(t *testing.T) {
	dir := filepath.Join("frontend_dist", "products")
	_, statErr := os.Stat(dir)
	createdDir := os.IsNotExist(statErr)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	tmpFile := filepath.Join(dir, "_test_bmart_check.png")
	pngBytes := []byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}
	if err := os.WriteFile(tmpFile, pngBytes, 0644); err != nil {
		t.Fatalf("write: %v", err)
	}
	defer func() {
		os.Remove(tmpFile)
		if createdDir {
			_ = os.Remove(dir)
		}
	}()

	router := setupRouter()

	// Valid PNG request
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/products/_test_bmart_check.png", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("expected image/png, got %q", ct)
	}
	if !bytes.Equal(w.Body.Bytes(), pngBytes) {
		t.Fatalf("unexpected body bytes")
	}

	// Path traversal blocked
	wTrav := httptest.NewRecorder()
	router.ServeHTTP(wTrav, httptest.NewRequest(http.MethodGet, "/products/..%2Flogo-bmart.png", nil))
	if wTrav.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on traversal, got %d", wTrav.Code)
	}
}
