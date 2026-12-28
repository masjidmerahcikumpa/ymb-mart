package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func setupMobileAuthTestDB(t *testing.T) (*sql.DB, func()) {
	t.Helper()
	origDB := db
	mockDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite memory: %v", err)
	}
	mockDB.SetMaxOpenConns(1)
	_, err = mockDB.Exec(`CREATE TABLE members (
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
		sync_status TEXT DEFAULT 'synced'
	)`)
	if err != nil {
		mockDB.Close()
		t.Fatalf("create members table: %v", err)
	}
	db = mockDB
	return mockDB, func() {
		mockDB.Close()
		db = origDB
	}
}

func doJSONReq(t *testing.T, handler http.HandlerFunc, method, url string, payload interface{}) (*httptest.ResponseRecorder, map[string]interface{}) {
	t.Helper()
	var body *bytes.Reader
	if payload != nil {
		b, _ := json.Marshal(payload)
		body = bytes.NewReader(b)
	} else {
		body = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, url, body)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler(rec, req)
	var resp map[string]interface{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return rec, resp
}

func TestMobileAuth_RegisterLoginAndClaimPOSMember(t *testing.T) {
	mockDB, cleanup := setupMobileAuthTestDB(t)
	defer cleanup()

	// 1. Register new member (+62 format normalized to 08...)
	rec, resp := doJSONReq(t, handleMobileAuthRegister, http.MethodPost, "/api/mobile/auth/register", MobileRegisterReq{
		Name:  "H. Sulaiman",
		Phone: "+62 812-9988-7766",
		Pin:   "123456",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on register, got %d: %v", rec.Code, resp)
	}
	member := resp["member"].(map[string]interface{})
	if member["phone"] != "081299887766" {
		t.Fatalf("expected normalized phone 081299887766, got %v", member["phone"])
	}
	memberID := member["member_id"].(string)

	// 2. Duplicate register -> 409 ALREADY_REGISTERED
	rec, resp = doJSONReq(t, handleMobileAuthRegister, http.MethodPost, "/api/mobile/auth/register", MobileRegisterReq{
		Name:  "H. Sulaiman",
		Phone: "081299887766",
		Pin:   "654321",
	})
	if rec.Code != http.StatusConflict || resp["code"] != "ALREADY_REGISTERED" {
		t.Fatalf("expected 409 ALREADY_REGISTERED, got %d: %v", rec.Code, resp)
	}

	// 3. Login with wrong PIN -> 401 INVALID_PIN
	rec, resp = doJSONReq(t, handleMobileAuthLogin, http.MethodPost, "/api/mobile/auth/login", MobileLoginReq{
		Phone: "081299887766",
		Pin:   "000000",
	})
	if rec.Code != http.StatusUnauthorized || resp["code"] != "INVALID_PIN" {
		t.Fatalf("expected 401 INVALID_PIN, got %d: %v", rec.Code, resp)
	}

	// 4. Login with valid PIN -> 200 OK & signed token returned
	rec, resp = doJSONReq(t, handleMobileAuthLogin, http.MethodPost, "/api/mobile/auth/login", MobileLoginReq{
		Phone: "0812-9988-7766",
		Pin:   "123456",
	})
	if rec.Code != http.StatusOK || resp["success"] != true {
		t.Fatalf("expected 200 on valid login, got %d: %v", rec.Code, resp)
	}
	mobileTok, _ := resp["token"].(string)
	if mobileTok == "" {
		t.Fatalf("expected signed mobile token on login, got %v", resp)
	}

	// 5. Fetch live profile with Bearer token after points updated at POS kasir
	_, _ = mockDB.Exec("UPDATE members SET points=350, tier='gold' WHERE member_id=?", memberID)
	profReq := httptest.NewRequest(http.MethodGet, "/api/mobile/auth/profile?member_id="+memberID, nil)
	profReq.Header.Set("Authorization", "Bearer "+mobileTok)
	rec = httptest.NewRecorder()
	handleMobileAuthProfile(rec, profReq)
	resp = map[string]interface{}{}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on profile fetch, got %d: %v", rec.Code, resp)
	}
	prof := resp["member"].(map[string]interface{})
	if int(prof["points"].(float64)) != 350 || prof["tier"] != "VIP GOLD" {
		t.Fatalf("expected 350 points & VIP GOLD tier, got %v", prof)
	}

	// 6. Existing POS kasir member without PIN -> login returns 403 PIN_NOT_SET, register claims & preserves points
	_, _ = mockDB.Exec(`INSERT INTO members (member_id, name, phone, points, tier, active)
		VALUES ('MBR-POS-001', 'Bu Fatimah', '0856-1122-3344', 500, 'silver', 1)`)

	rec, resp = doJSONReq(t, handleMobileAuthLogin, http.MethodPost, "/api/mobile/auth/login", MobileLoginReq{
		Phone: "085611223344",
		Pin:   "1234",
	})
	if rec.Code != http.StatusForbidden || resp["code"] != "PIN_NOT_SET" {
		t.Fatalf("expected 403 PIN_NOT_SET for legacy POS member, got %d: %v", rec.Code, resp)
	}

	rec, resp = doJSONReq(t, handleMobileAuthRegister, http.MethodPost, "/api/mobile/auth/register", MobileRegisterReq{
		Name:  "Bu Fatimah",
		Phone: "085611223344",
		Pin:   "4321",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 claiming POS member, got %d: %v", rec.Code, resp)
	}
	claimed := resp["member"].(map[string]interface{})
	if claimed["member_id"] != "MBR-POS-001" || int(claimed["points"].(float64)) != 500 {
		t.Fatalf("expected claimed POS member MBR-POS-001 with 500 points, got %v", claimed)
	}
}
