package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func initPresensiTestDB(t *testing.T) *sql.DB {
	t.Helper()
	d, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	d.SetMaxOpenConns(1)
	stmts := []string{
		`CREATE TABLE settings (key TEXT PRIMARY KEY, value TEXT, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE users (id INTEGER PRIMARY KEY AUTOINCREMENT, username TEXT UNIQUE, password TEXT, display_name TEXT, role TEXT, active INTEGER DEFAULT 1, password_changed INTEGER DEFAULT 1, sync_status TEXT DEFAULT 'synced')`,
		`CREATE TABLE active_sessions (token TEXT PRIMARY KEY, role TEXT NOT NULL, username TEXT NOT NULL, expires_at TIMESTAMP NOT NULL)`,
		`CREATE TABLE attendance (id INTEGER PRIMARY KEY AUTOINCREMENT, user_id INTEGER, username TEXT, cashier_name TEXT, type TEXT, date TEXT, time TEXT, notes TEXT DEFAULT '', device_info TEXT DEFAULT '', created_at TEXT, sync_status TEXT DEFAULT 'pending')`,
	}
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			t.Fatalf("exec schema: %v", err)
		}
	}
	return d
}

func TestPresensi_OncePerDayEnforced(t *testing.T) {
	origDB := db
	origCloud := cloudDB
	defer func() {
		db = origDB
		cloudDB = origCloud
	}()

	mockDB := initPresensiTestDB(t)
	defer mockDB.Close()
	db = mockDB
	cloudDB = nil

	hash, _ := bcrypt.GenerateFromPassword([]byte("123456"), bcrypt.MinCost)
	_, err := db.Exec(`INSERT INTO users (id, username, password, display_name, role, active) VALUES
		(1, 'kasir1', ?, 'Kasir Satu', 'kasir', 1),
		(2, 'kasir2', ?, 'Kasir Dua', 'kasir', 1),
		(3, 'kasir3', ?, 'Kasir Tiga', 'kasir', 1)`,
		string(hash), string(hash), string(hash))
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}

	yesterday := nowWIB().AddDate(0, 0, -1).Format("2006-01-02")
	_, _ = db.Exec(`INSERT INTO attendance (user_id, username, cashier_name, type, date, time, created_at) VALUES
		(3, 'kasir3', 'Kasir Tiga', 'masuk', ?, '08:00:00', ?),
		(3, 'kasir3', 'Kasir Tiga', 'pulang', ?, '17:00:00', ?)`,
		yesterday, yesterday+" 08:00:00", yesterday, yesterday+" 17:00:00")

	router := setupRouter()
	qrTok := computePresensiQRToken(time.Now().Unix() / 30)

	postPresensi := func(username, pType string) *httptest.ResponseRecorder {
		payload, _ := json.Marshal(map[string]string{
			"username": username,
			"pin":      "123456",
			"type":     pType,
			"token":    qrTok,
		})
		req := httptest.NewRequest("POST", "/api/presensi", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Pulang before Masuk -> 400
	if rec := postPresensi("kasir1", "pulang"); rec.Code != http.StatusBadRequest {
		t.Fatalf("pulang before masuk expected 400, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. First Masuk for kasir1 -> 200
	if rec := postPresensi("kasir1", "masuk"); rec.Code != http.StatusOK {
		t.Fatalf("first masuk kasir1 expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Second Masuk for kasir1 same day -> 409
	if rec := postPresensi("kasir1", "masuk"); rec.Code != http.StatusConflict {
		t.Fatalf("second masuk kasir1 expected 409, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. First Pulang for kasir1 same day -> 200
	if rec := postPresensi("kasir1", "pulang"); rec.Code != http.StatusOK {
		t.Fatalf("first pulang kasir1 expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Second Pulang for kasir1 same day -> 409
	if rec := postPresensi("kasir1", "pulang"); rec.Code != http.StatusConflict {
		t.Fatalf("second pulang kasir1 expected 409, got %d: %s", rec.Code, rec.Body.String())
	}

	// 6. First Masuk for kasir2 same day -> 200 (limit is per user)
	if rec := postPresensi("kasir2", "masuk"); rec.Code != http.StatusOK {
		t.Fatalf("first masuk kasir2 expected 200, got %d: %s", rec.Code, rec.Body.String())
	}

	// 7. Yesterday's records for kasir3 do NOT block today's Masuk -> 200
	if rec := postPresensi("kasir3", "masuk"); rec.Code != http.StatusOK {
		t.Fatalf("kasir3 masuk today with yesterday history expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}
