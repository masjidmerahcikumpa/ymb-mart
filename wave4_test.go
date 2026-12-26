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
