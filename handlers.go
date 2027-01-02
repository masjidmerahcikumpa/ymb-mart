package main

import (
	"bytes"
	"database/sql"
	"encoding/csv"
	"encoding/json"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"log"
	"math"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/bcrypt"
)

var (
	wsClients          = make(map[*websocket.Conn]bool)
	wsMu               sync.Mutex
	checkoutMu         sync.Mutex
	presensiMu         sync.Mutex
	lastDisplayState   *WSMessage
	lastDisplayStateMu sync.RWMutex
)

type WSMessage struct {
	Type string      `json:"type"`
	Data interface{} `json:"data"`
}

func wsBroadcast(msg WSMessage) {
	// Track latest customer display state for automatic reconnection replay
	switch msg.Type {
	case "cart_update", "show_qris", "hide_qris", "new_transaction":
		lastDisplayStateMu.Lock()
		msgCopy := msg
		lastDisplayState = &msgCopy
		lastDisplayStateMu.Unlock()
	case "reset_display":
		lastDisplayStateMu.Lock()
		lastDisplayState = nil
		lastDisplayStateMu.Unlock()
	}

	wsMu.Lock()
	defer wsMu.Unlock()
	data, _ := json.Marshal(msg)
	for client := range wsClients {
		if err := client.WriteMessage(websocket.TextMessage, data); err != nil {
			client.Close()
			delete(wsClients, client)
		}
	}
}

func handleGetCustomerDisplayState(w http.ResponseWriter, r *http.Request) {
	activeCashier := ""
	if db != nil {
		_ = db.QueryRow(`SELECT COALESCE(u.display_name, s.cashier)
			FROM shifts s LEFT JOIN users u ON s.cashier = u.username
			WHERE s.status = 'open' ORDER BY s.id DESC LIMIT 1`).Scan(&activeCashier)
	}
	lastDisplayStateMu.RLock()
	defer lastDisplayStateMu.RUnlock()
	if lastDisplayState == nil {
		jsonResponse(w, map[string]interface{}{"active": false, "active_cashier": activeCashier}, 200)
		return
	}
	jsonResponse(w, map[string]interface{}{
		"active":         true,
		"state":          lastDisplayState,
		"active_cashier": activeCashier,
	}, 200)
}

func jsonResponse(w http.ResponseWriter, data interface{}, status int) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// CSRF middleware for state-changing endpoints
func requireCSRF(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Skip CSRF for GET/HEAD/OPTIONS
		if r.Method == "GET" || r.Method == "HEAD" || r.Method == "OPTIONS" {
			next(w, r)
			return
		}
		// Verify session is valid first
		token := r.Header.Get("Authorization")
		if token == "" {
			jsonResponse(w, map[string]string{"error": "Login required"}, 401)
			return
		}
		if _, valid := validateSession(token); !valid {
			jsonResponse(w, map[string]string{"error": "Session expired"}, 401)
			return
		}
		// Validate CSRF token
		csrf := r.Header.Get("X-CSRF-Token")
		if csrf == "" {
			csrf = r.FormValue("csrf_token")
		}
		if !validateCSRF(csrf, token) {
			jsonResponse(w, map[string]string{"error": "CSRF token invalid or missing"}, 403)
			return
		}
		next(w, r)
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v interface{}) error {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20) // 1MB limit
	return json.NewDecoder(r.Body).Decode(v)
}

func parseID(path string) int {
	parts := strings.Split(path, "/")
	for _, p := range parts {
		if id, err := strconv.Atoi(p); err == nil {
			return id
		}
	}
	return 0
}

func logError(context string, err error) {
	if err != nil {
		fmt.Printf("[ERROR] %s: %v\n", context, err)
	}
}

// === Auth ===

func auditLog(action, entity, entityID, user, details string) {
	db.Exec("INSERT INTO audit_log (action,entity,entity_id,user,details) VALUES (?,?,?,?,?)",
		action, entity, entityID, user, details)
}


// === RATE LIMITER ===
var loginAttempts = struct {
	sync.RWMutex
	data map[string][]time.Time
}{data: make(map[string][]time.Time)}

func clientIP(r *http.Request) string {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		if parts := strings.Split(xff, ","); len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
			return strings.TrimSpace(parts[0])
		}
	}
	if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
		return xri
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}

func checkRateLimit(key string, maxAttempts int, window time.Duration) bool {
	loginAttempts.Lock()
	defer loginAttempts.Unlock()
	now := time.Now()
	attempts := loginAttempts.data[key]
	// Remove old attempts
	var valid []time.Time
	for _, t := range attempts {
		if now.Sub(t) < window {
			valid = append(valid, t)
		}
	}
	if len(valid) >= maxAttempts {
		loginAttempts.data[key] = valid
		return false // blocked
	}
	loginAttempts.data[key] = append(valid, now)
	return true // allowed
}

// === CSRF TOKEN ===
func initCSRFSecret() []byte {
	if s := strings.TrimSpace(os.Getenv("CSRF_SECRET")); s != "" {
		return []byte(s)
	}
	if os.Getenv("VERCEL") == "1" {
		if t := strings.TrimSpace(os.Getenv("TURSO_AUTH_TOKEN")); t != "" {
			log.Println("[SECURITY WARNING] CSRF_SECRET env var not set on Vercel; deriving from TURSO_AUTH_TOKEN")
			sum := sha256.Sum256([]byte("ymb-csrf-v2:" + t))
			return sum[:]
		}
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic("failed to generate CSRF secret: " + err.Error())
	}
	return b
}

var (
	csrfSecret = initCSRFSecret()
	csrfTokens = struct {
		sync.RWMutex
		data map[string]csrfTokenEntry
	}{data: make(map[string]csrfTokenEntry)}
	usedOverrideTokens = struct {
		sync.Mutex
		data map[string]time.Time
	}{data: make(map[string]time.Time)}
)

func consumeOverrideToken(token string) {
	token = strings.TrimSpace(token)
	if token == "" {
		return
	}
	usedOverrideTokens.Lock()
	usedOverrideTokens.data[token] = time.Now().Add(20 * time.Minute)
	usedOverrideTokens.Unlock()
}

func pruneUsedOverrideTokens() {
	now := time.Now()
	usedOverrideTokens.Lock()
	for k, exp := range usedOverrideTokens.data {
		if now.After(exp) {
			delete(usedOverrideTokens.data, k)
		}
	}
	usedOverrideTokens.Unlock()
}

func getSessionUsername(r *http.Request) string {
	_, sess := getSessionInfo(r)
	if sess == nil {
		return "unknown"
	}
	if strings.TrimSpace(sess.username) != "" {
		return sess.username
	}
	if strings.TrimSpace(sess.role) != "" {
		return sess.role
	}
	return "unknown"
}

type csrfTokenEntry struct {
	sessionToken string
	expiresAt    time.Time
}

func normalizeSessionToken(token string) string {
	token = strings.TrimPrefix(token, "Bearer ")
	token = strings.TrimPrefix(token, "bearer ")
	return strings.TrimSpace(token)
}

func generateCSRFToken(sessionToken string) string {
	sessionToken = normalizeSessionToken(sessionToken)
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, csrfSecret)
	mac.Write([]byte(sessionToken + ":" + ts))
	sig := hex.EncodeToString(mac.Sum(nil))
	token := ts + "." + sig

	// Also cache in memory for local single-instance fast path
	csrfTokens.Lock()
	if len(csrfTokens.data) > 500 {
		now := time.Now()
		for k, v := range csrfTokens.data {
			if now.After(v.expiresAt) {
				delete(csrfTokens.data, k)
			}
		}
	}
	csrfTokens.data[token] = csrfTokenEntry{sessionToken: sessionToken, expiresAt: time.Now().Add(24 * time.Hour)}
	csrfTokens.Unlock()

	return token
}

func validateCSRF(token string, sessionToken string) bool {
	token = strings.TrimSpace(token)
	sessionToken = normalizeSessionToken(sessionToken)
	// Enforce non-empty CSRF token and valid session token
	if token == "" || sessionToken == "" {
		return false
	}

	// 1. Verify stateless HMAC signature
	parts := strings.Split(token, ".")
	if len(parts) == 2 {
		tsStr, sig := parts[0], parts[1]
		ts, err := strconv.ParseInt(tsStr, 10, 64)
		if err == nil {
			// Valid for 24 hours (86400s) with 60s clock skew tolerance
			now := time.Now().Unix()
			if now-ts <= 86400 && now >= ts-60 {
				mac := hmac.New(sha256.New, csrfSecret)
				mac.Write([]byte(sessionToken + ":" + tsStr))
				expectedSig := hex.EncodeToString(mac.Sum(nil))
				if hmac.Equal([]byte(sig), []byte(expectedSig)) {
					return true
				}
			}
		}
	}

	// 2. Fallback to in-memory check for cached tokens
	csrfTokens.RLock()
	entry, exists := csrfTokens.data[token]
	csrfTokens.RUnlock()
	if exists && time.Now().Before(entry.expiresAt) && normalizeSessionToken(entry.sessionToken) == sessionToken {
		return true
	}

	// No bypass: if token is invalid or signature doesn't match, reject
	return false
}

func generateOverrideToken(productID, originalPrice, overridePrice int, managerUsername string) string {
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	nonceBytes := make([]byte, 8)
	_, _ = rand.Read(nonceBytes)
	nonce := hex.EncodeToString(nonceBytes)
	payload := fmt.Sprintf("%d:%d:%d:%s:%s:%s", productID, originalPrice, overridePrice, managerUsername, ts, nonce)
	mac := hmac.New(sha256.New, csrfSecret)
	mac.Write([]byte(payload))
	sig := hex.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf("%s.%s.%s.%s", ts, managerUsername, nonce, sig)
}

func validateOverrideToken(token string, productID, originalPrice, overridePrice int) (string, bool) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 4 {
		return "", false
	}
	tsStr := parts[0]
	managerUsername := parts[1]
	nonce := parts[2]
	sig := parts[3]

	ts, err := strconv.ParseInt(tsStr, 10, 64)
	if err != nil {
		return "", false
	}
	now := time.Now().Unix()
	// Single-use short-lived token: valid for 15 minutes (900s) with 60s clock skew tolerance
	if now-ts > 900 || now < ts-60 {
		return "", false
	}

	usedOverrideTokens.Lock()
	if exp, used := usedOverrideTokens.data[token]; used && time.Now().Before(exp) {
		usedOverrideTokens.Unlock()
		return "", false
	}
	usedOverrideTokens.Unlock()

	payload := fmt.Sprintf("%d:%d:%d:%s:%s:%s", productID, originalPrice, overridePrice, managerUsername, tsStr, nonce)
	mac := hmac.New(sha256.New, csrfSecret)
	mac.Write([]byte(payload))
	expectedSig := hex.EncodeToString(mac.Sum(nil))

	if subtle.ConstantTimeCompare([]byte(sig), []byte(expectedSig)) != 1 {
		return "", false
	}
	return managerUsername, true
}

func handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSON(w,r, &req); err != nil {
		jsonResponse(w, map[string]string{"status": "error", "message": "Invalid request"}, 400)
		return
	}
	if req.Username == "" || req.Password == "" {
		jsonResponse(w, map[string]string{"status": "error", "message": "Username dan password wajib diisi"}, 400)
		return
	}
	if !checkRateLimit("login:"+clientIP(r)+":"+strings.ToLower(strings.TrimSpace(req.Username)), 10, 5*time.Minute) {
		jsonResponse(w, map[string]string{"status": "error", "message": "Terlalu banyak percobaan login. Silakan coba lagi beberapa menit lagi."}, 429)
		return
	}

	var user User
	err := db.QueryRow("SELECT id,username,password,display_name,role,password_changed FROM users WHERE username=? AND active=1",
		req.Username).Scan(&user.ID, &user.Username, &user.Password, &user.DisplayName, &user.Role, &user.PasswordChanged)
	if err != nil {
		if err == sql.ErrNoRows {
			jsonResponse(w, map[string]string{"status": "error", "message": "Username atau password salah"}, 401)
		} else {
			log.Printf("[LOGIN ERROR] DB query error: %v\n", err)
			jsonResponse(w, map[string]string{"status": "error", "message": "Database error: " + err.Error()}, 500)
		}
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)); err != nil {
		jsonResponse(w, map[string]string{"status": "error", "message": "Username atau password salah"}, 401)
		return
	}

	token := createSession(user.Role, user.Username)
	jsonResponse(w, map[string]interface{}{
		"status":           "ok",
		"username":         user.Username,
		"display_name":     user.DisplayName,
		"role":             user.Role,
		"token":            token,
		"password_changed": user.PasswordChanged,
	}, 200)
}

func handleLogout(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("Authorization")
	if token != "" {
		deleteSession(token)
	}
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

func requireAuthHandler(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireAuth(r, "") {
			jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
			return
		}
		next(w, r)
	}
}

func requireAuth(r *http.Request, requiredRole string) bool {
	token := r.Header.Get("Authorization")
	if token == "" {
		token = r.URL.Query().Get("token")
	}
	if token == "" {
		return false
	}
	token = strings.TrimPrefix(token, "Bearer ")
	token = strings.TrimPrefix(token, "bearer ")
	token = strings.TrimSpace(token)
	role, ok := validateSession(token)
	if !ok {
		return false
	}
	if requiredRole == "admin" && role != "admin" {
		return false
	}
	return true
}

func handleGetUsers(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query("SELECT id,username,display_name,role,active,password_changed FROM users")
	if err != nil {
		logError("handleGetUsers", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()
	var users []map[string]interface{}
	for rows.Next() {
		var id, active, pwdChanged int
		var username, display, role string
		rows.Scan(&id, &username, &display, &role, &active, &pwdChanged)
		users = append(users, map[string]interface{}{
			"id":               id,
			"username":         username,
			"display_name":     display,
			"role":             role,
			"active":           active,
			"password_changed": pwdChanged,
		})
	}
	if users == nil {
		users = []map[string]interface{}{}
	}
	jsonResponse(w, users, 200)
}

func handleAddCashier(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		PIN         string `json:"pin"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format data tidak valid"}, 400)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	req.DisplayName = strings.TrimSpace(req.DisplayName)
	req.PIN = strings.TrimSpace(req.PIN)

	if req.Username == "" {
		jsonResponse(w, map[string]string{"error": "Username / ID Kasir wajib diisi"}, 400)
		return
	}
	if req.DisplayName == "" {
		jsonResponse(w, map[string]string{"error": "Nama lengkap kasir wajib diisi"}, 400)
		return
	}
	if req.PIN == "" {
		req.PIN = "123456"
	}
	pinRegex := regexp.MustCompile(`^\d{6}$`)
	if !pinRegex.MatchString(req.PIN) {
		jsonResponse(w, map[string]string{"error": "PIN kasir harus tepat 6 angka (0-9)"}, 400)
		return
	}

	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM users WHERE username = ?", req.Username).Scan(&count)
	if err == nil && count > 0 {
		jsonResponse(w, map[string]string{"error": "Username / ID Kasir '" + req.Username + "' sudah digunakan"}, 400)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.PIN), 10)
	if err != nil {
		logError("handleAddCashier bcrypt", err)
		jsonResponse(w, map[string]string{"error": "Gagal mengenkripsi PIN"}, 500)
		return
	}

	res, err := db.Exec("INSERT INTO users (username, password, display_name, role, active, password_changed, sync_status) VALUES (?, ?, ?, 'kasir', 1, 0, 'pending')",
		req.Username, string(hash), req.DisplayName)
	if err != nil {
		logError("handleAddCashier insert", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan kasir: " + err.Error()}, 500)
		return
	}
	newID, _ := res.LastInsertId()

	if cloudDB != nil {
		go func(u, h, d string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := cloudDB.ExecContext(ctx, `INSERT INTO users (username, password, display_name, role, active, password_changed) 
				VALUES (?, ?, ?, 'kasir', 1, 0)
				ON CONFLICT(username) DO UPDATE SET password=excluded.password, display_name=excluded.display_name, role=excluded.role, active=excluded.active, password_changed=excluded.password_changed`,
				u, h, d)
			if err == nil {
				db.Exec("UPDATE users SET sync_status='synced' WHERE username=?", u)
			}
		}(req.Username, string(hash), req.DisplayName)
	}
	go TriggerSync()

	adminUser := getSessionUsername(r)
	auditLog("user_create", "user", req.Username, adminUser, fmt.Sprintf("Created cashier: %s (%s)", req.DisplayName, req.Username))

	jsonResponse(w, map[string]interface{}{
		"status":           "ok",
		"id":               newID,
		"username":         req.Username,
		"display_name":     req.DisplayName,
		"role":             "kasir",
		"active":           1,
		"password_changed": 0,
		"message":          "Akun kasir berhasil dibuat dengan PIN default 123456",
	}, 200)
}

func handleToggleUserStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" && r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 {
		jsonResponse(w, map[string]string{"error": "Invalid URL path"}, 400)
		return
	}
	id, err := strconv.Atoi(parts[2])
	if err != nil {
		jsonResponse(w, map[string]string{"error": "ID pengguna tidak valid"}, 400)
		return
	}

	var username, role string
	var currentActive int
	err = db.QueryRow("SELECT username, role, active FROM users WHERE id = ?", id).Scan(&username, &role, &currentActive)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Pengguna tidak ditemukan"}, 404)
		return
	}

	if role == "admin" && currentActive == 1 {
		var activeAdminCount int
		_ = db.QueryRow("SELECT COUNT(*) FROM users WHERE role = 'admin' AND active = 1").Scan(&activeAdminCount)
		if activeAdminCount <= 1 {
			jsonResponse(w, map[string]string{"error": "Akun Admin aktif terakhir tidak boleh dinonaktifkan"}, 400)
			return
		}
	}

	newActive := 1
	if currentActive == 1 {
		newActive = 0
	}

	_, err = db.Exec("UPDATE users SET active = ?, sync_status = 'pending' WHERE id = ?", newActive, id)
	if err != nil {
		logError("handleToggleUserStatus", err)
		jsonResponse(w, map[string]string{"error": "Gagal memperbarui status pengguna"}, 500)
		return
	}

	if cloudDB != nil {
		go func(u string, act int) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := cloudDB.ExecContext(ctx, "UPDATE users SET active=? WHERE username=?", act, u)
			if err == nil {
				db.Exec("UPDATE users SET sync_status='synced' WHERE username=?", u)
			}
		}(username, newActive)
	}
	go TriggerSync()

	adminUser := getSessionUsername(r)
	actionLabel := "diaktifkan"
	if newActive == 0 {
		actionLabel = "dinonaktifkan"
	}
	auditLog("user_toggle", "user", username, adminUser, fmt.Sprintf("Akun %s %s", username, actionLabel))

	jsonResponse(w, map[string]interface{}{
		"status":  "ok",
		"id":      id,
		"active":  newActive,
		"message": fmt.Sprintf("Akun %s berhasil %s", username, actionLabel),
	}, 200)
}

func handleResetUserPIN(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 {
		jsonResponse(w, map[string]string{"error": "Invalid URL path"}, 400)
		return
	}
	id, err := strconv.Atoi(parts[2])
	if err != nil {
		jsonResponse(w, map[string]string{"error": "ID pengguna tidak valid"}, 400)
		return
	}

	var username, role string
	err = db.QueryRow("SELECT username, role FROM users WHERE id = ?", id).Scan(&username, &role)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Pengguna tidak ditemukan"}, 404)
		return
	}
	if role == "admin" {
		jsonResponse(w, map[string]string{"error": "Reset PIN ini khusus untuk akun kasir"}, 400)
		return
	}

	var req struct {
		PIN string `json:"pin"`
	}
	decodeJSON(w, r, &req)

	targetPIN := strings.TrimSpace(req.PIN)
	if targetPIN == "" {
		targetPIN = "123456"
	}
	pinRegex := regexp.MustCompile(`^\d{6}$`)
	if !pinRegex.MatchString(targetPIN) {
		jsonResponse(w, map[string]string{"error": "PIN kasir harus tepat 6 angka (0-9)"}, 400)
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(targetPIN), 10)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Gagal mengenkripsi PIN baru"}, 500)
		return
	}

	_, err = db.Exec("UPDATE users SET password = ?, password_changed = 0, sync_status = 'pending' WHERE id = ?", string(hash), id)
	if err != nil {
		logError("handleResetUserPIN", err)
		jsonResponse(w, map[string]string{"error": "Gagal mereset PIN pengguna"}, 500)
		return
	}

	if cloudDB != nil {
		go func(u, h string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := cloudDB.ExecContext(ctx, "UPDATE users SET password=?, password_changed=0 WHERE username=?", h, u)
			if err == nil {
				db.Exec("UPDATE users SET sync_status='synced' WHERE username=?", u)
			}
		}(username, string(hash))
	}
	go TriggerSync()

	adminUser := getSessionUsername(r)
	auditLog("user_reset_pin", "user", username, adminUser, fmt.Sprintf("Reset PIN kasir %s ke default 123456", username))

	jsonResponse(w, map[string]interface{}{
		"status":  "ok",
		"id":      id,
		"message": fmt.Sprintf("PIN kasir %s berhasil direset ke default (123456). Kasir wajib menggantinya saat login berikutnya.", username),
	}, 200)
}

var usernameFormatRegex = regexp.MustCompile(`^[a-z0-9._-]{2,32}$`)

func handleUpdateUser(w http.ResponseWriter, r *http.Request) {
	if r.Method != "PUT" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) != 3 || parts[0] != "api" || parts[1] != "users" {
		jsonResponse(w, map[string]string{"error": "Invalid URL path"}, 400)
		return
	}
	id, err := strconv.Atoi(parts[2])
	if err != nil || id <= 0 {
		jsonResponse(w, map[string]string{"error": "ID pengguna tidak valid"}, 400)
		return
	}

	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format data tidak valid"}, 400)
		return
	}

	req.Username = strings.ToLower(strings.TrimSpace(req.Username))
	req.DisplayName = strings.TrimSpace(req.DisplayName)

	if req.Username == "" {
		jsonResponse(w, map[string]string{"error": "Username / ID login wajib diisi"}, 400)
		return
	}
	if !usernameFormatRegex.MatchString(req.Username) {
		jsonResponse(w, map[string]string{"error": "Username hanya boleh huruf kecil, angka, titik (.), strip (-), atau underscore (_) (2-32 karakter)"}, 400)
		return
	}
	if req.DisplayName == "" {
		jsonResponse(w, map[string]string{"error": "Nama lengkap wajib diisi"}, 400)
		return
	}
	if len([]rune(req.DisplayName)) > 100 {
		jsonResponse(w, map[string]string{"error": "Nama lengkap maksimal 100 karakter"}, 400)
		return
	}

	var oldUsername, oldDisplayName, role, passwordHash string
	var active, pwdChanged int
	err = db.QueryRow("SELECT username, display_name, role, password, active, password_changed FROM users WHERE id = ?", id).
		Scan(&oldUsername, &oldDisplayName, &role, &passwordHash, &active, &pwdChanged)
	if err != nil {
		if err == sql.ErrNoRows {
			jsonResponse(w, map[string]string{"error": "Pengguna tidak ditemukan"}, 404)
		} else {
			logError("handleUpdateUser select", err)
			jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		}
		return
	}

	var dupCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM users WHERE LOWER(username) = LOWER(?) AND id != ?", req.Username, id).Scan(&dupCount); err == nil && dupCount > 0 {
		jsonResponse(w, map[string]string{"error": "Username '" + req.Username + "' sudah digunakan akun lain"}, 400)
		return
	}

	var existingPrev string
	_ = db.QueryRow("SELECT COALESCE(prev_username, '') FROM users WHERE id = ?", id).Scan(&existingPrev)

	syncStatus := "pending"
	if os.Getenv("VERCEL") == "1" {
		syncStatus = "synced"
	}

	nextPrev := existingPrev
	if req.Username != oldUsername {
		if existingPrev == "" {
			nextPrev = oldUsername
		} else if existingPrev == req.Username {
			nextPrev = ""
		}
	}

	_, err = db.Exec("UPDATE users SET username = ?, display_name = ?, sync_status = ? WHERE id = ?", req.Username, req.DisplayName, syncStatus, id)
	if err != nil {
		logError("handleUpdateUser update", err)
		jsonResponse(w, map[string]string{"error": "Gagal memperbarui data akun"}, 500)
		return
	}

	if os.Getenv("VERCEL") != "1" && (req.Username != oldUsername || nextPrev != existingPrev) {
		if _, pErr := db.Exec("UPDATE users SET prev_username = ? WHERE id = ?", nextPrev, id); pErr != nil {
			_, _ = db.Exec("ALTER TABLE users ADD COLUMN prev_username TEXT DEFAULT ''")
			_, _ = db.Exec("UPDATE users SET prev_username = ? WHERE id = ?", nextPrev, id)
		}
	}

	if req.Username != oldUsername {
		updateUserSessionsUsername(oldUsername, req.Username)
		_, _ = db.Exec("UPDATE shifts SET cashier = ? WHERE cashier = ?", req.Username, oldUsername)
		_, _ = db.Exec("UPDATE transactions SET cashier = ? WHERE cashier = ?", req.Username, oldUsername)
		_, _ = db.Exec("UPDATE attendance SET username = ? WHERE username = ?", req.Username, oldUsername)
		_, _ = db.Exec("UPDATE stock_opname_sessions SET created_by = ? WHERE created_by = ?", req.Username, oldUsername)
	}

	if cloudDB != nil {
		u := User{
			ID:              id,
			Username:        req.Username,
			Password:        passwordHash,
			DisplayName:     req.DisplayName,
			Role:            role,
			Active:          active,
			PasswordChanged: pwdChanged,
		}
		go func(user User, prev string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if cErr := pushSingleUserToCloud(ctx, user, prev); cErr == nil {
				if _, uErr := db.Exec("UPDATE users SET sync_status = 'synced', prev_username = '' WHERE id = ? AND username = ?", user.ID, user.Username); uErr != nil {
					_, _ = db.Exec("UPDATE users SET sync_status = 'synced' WHERE id = ? AND username = ?", user.ID, user.Username)
				}
			}
		}(u, nextPrev)
	}
	go TriggerSync()

	adminUser := getSessionUsername(r)
	auditLog("user_update", "user", req.Username, adminUser,
		fmt.Sprintf("Updated user #%d (%s): username %s->%s, display_name %s->%s", id, role, oldUsername, req.Username, oldDisplayName, req.DisplayName))

	jsonResponse(w, map[string]interface{}{
		"status":       "ok",
		"id":           id,
		"old_username": oldUsername,
		"username":     req.Username,
		"display_name": req.DisplayName,
		"role":         role,
		"message":      "Data akun berhasil diperbarui",
	}, 200)
}

// === Products ===
func handleGetProducts(w http.ResponseWriter, r *http.Request) {
	isAdmin := r.URL.Query().Get("admin") == "1" && requireAuth(r, "admin")
	q := "SELECT id,sku,COALESCE(planogram,''),name,description,price,category,stock,COALESCE(reserved_stock,0),min_stock,unit,barcode,promo_price,promo_active,tax_rate,active,COALESCE(image_url,'') FROM products WHERE active=1"
	if isAdmin {
		q = "SELECT id,sku,COALESCE(planogram,''),name,description,price,cost,category,stock,COALESCE(reserved_stock,0),min_stock,unit,barcode,promo_price,promo_active,tax_rate,active,COALESCE(image_url,'') FROM products WHERE active=1"
	}
	var args []interface{}
	if cat := r.URL.Query().Get("category"); cat != "" && cat != "Semua" {
		q += " AND category=?"
		args = append(args, cat)
	}
	if search := r.URL.Query().Get("search"); search != "" {
		q += " AND (name LIKE ? OR barcode LIKE ? OR sku LIKE ? OR planogram LIKE ?)"
		s := "%" + search + "%"
		args = append(args, s, s, s, s)
	}
	// Check open opname sessions before opening main product rows (avoids holding 2 connections with MaxOpenConns=1)
	lockedOpnameProducts := make(map[int]bool)
	var openOpnames int
	_ = db.QueryRow("SELECT COUNT(*) FROM stock_opname_sessions WHERE status = 'open'").Scan(&openOpnames)
	if openOpnames > 0 {
		opRows, err := db.Query("SELECT DISTINCT soi.product_id FROM stock_opname_items soi JOIN stock_opname_sessions sos ON soi.session_id = sos.id WHERE sos.status = 'open'")
		if err == nil {
			for opRows.Next() {
				var pid int
				if err := opRows.Scan(&pid); err == nil {
					lockedOpnameProducts[pid] = true
				}
			}
			opRows.Close()
		}
	}

	rows, err := db.Query(q, args...)
	if err != nil {
		logError("handleGetProducts", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()

	var products []map[string]interface{}
	for rows.Next() {
		if isAdmin {
			var p Product
			rows.Scan(&p.ID, &p.SKU, &p.Planogram, &p.Name, &p.Description, &p.Price, &p.Cost, &p.Category, &p.Stock, &p.ReservedStock, &p.MinStock, &p.Unit, &p.Barcode, &p.PromoPrice, &p.PromoActive, &p.TaxRate, &p.Active, &p.ImageURL)
			onlineStock := p.Stock - p.ReservedStock - p.MinStock
			if onlineStock < 0 {
				onlineStock = 0
			}
			p.OnlineStock = onlineStock
			isLocked := lockedOpnameProducts[p.ID]
			p.IsOpnameLocked = isLocked
			products = append(products, map[string]interface{}{
				"id": p.ID, "sku": p.SKU, "planogram": p.Planogram, "name": p.Name, "description": p.Description,
				"price": p.Price, "cost": p.Cost, "category": p.Category,
				"stock": p.Stock, "reserved_stock": p.ReservedStock, "online_stock": onlineStock,
				"min_stock": p.MinStock, "unit": p.Unit, "barcode": p.Barcode,
				"promo_price": p.PromoPrice, "promo_active": p.PromoActive, "tax_rate": p.TaxRate, "active": p.Active,
				"image_url": p.ImageURL,
				"is_opname_locked": isLocked,
			})
		} else {
			var id, price, stock, reservedStock, minStock, promoPrice, promoActive, active int
			var sku, planogram, name, description, category, unit, barcode, imageURL string
			var taxRate float64
			rows.Scan(&id, &sku, &planogram, &name, &description, &price, &category, &stock, &reservedStock, &minStock, &unit, &barcode, &promoPrice, &promoActive, &taxRate, &active, &imageURL)
			onlineStock := stock - reservedStock - minStock
			if onlineStock < 0 {
				onlineStock = 0
			}
			isLocked := lockedOpnameProducts[id]
			products = append(products, map[string]interface{}{
				"id": id, "sku": sku, "planogram": planogram, "name": name, "description": description,
				"price": price, "category": category,
				"stock": stock, "reserved_stock": reservedStock, "online_stock": onlineStock,
				"min_stock": minStock, "unit": unit, "barcode": barcode,
				"promo_price": promoPrice, "promo_active": promoActive, "tax_rate": taxRate, "active": active,
				"image_url": imageURL,
				"is_opname_locked": isLocked,
			})
		}
	}
	if products == nil {
		products = []map[string]interface{}{}
	}
	jsonResponse(w, products, 200)
}

func handleGetCategories(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query("SELECT id,name,icon FROM categories ORDER BY name")
	if err != nil {
		logError("handleGetCategories", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()
	var cats []map[string]interface{}
	for rows.Next() {
		var id int
		var name, icon string
		rows.Scan(&id, &name, &icon)
		cats = append(cats, map[string]interface{}{"id": id, "name": name, "icon": icon})
	}
	if cats == nil {
		cats = []map[string]interface{}{}
	}
	jsonResponse(w, cats, 200)
}

func handleAddProduct(w http.ResponseWriter, r *http.Request) {
	var p Product
	if err := decodeJSON(w, r, &p); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	p.SKU = strings.TrimSpace(p.SKU)
	p.Planogram = strings.TrimSpace(p.Planogram)
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		jsonResponse(w, map[string]string{"error": "Nama produk wajib diisi"}, 400)
		return
	}
	if p.SKU == "" {
		p.SKU = fmt.Sprintf("SKU-%d", time.Now().UnixNano()%1000000000)
	}
	var count int
	err := db.QueryRow("SELECT COUNT(*) FROM products WHERE sku = ?", p.SKU).Scan(&count)
	if err == nil && count > 0 {
		jsonResponse(w, map[string]string{"error": "SKU '" + p.SKU + "' sudah terdaftar di sistem"}, 400)
		return
	}
	_, err = db.Exec("INSERT INTO products (sku,planogram,name,description,price,cost,category,stock,min_stock,unit,barcode,promo_price,promo_active,tax_rate,image_url,sync_status) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending')",
		p.SKU, p.Planogram, p.Name, p.Description, p.Price, p.Cost, p.Category, p.Stock, p.MinStock, p.Unit, p.Barcode, p.PromoPrice, p.PromoActive, p.TaxRate, p.ImageURL)
	if err != nil {
		logError("handleAddProduct", err)
		jsonResponse(w, map[string]string{"error": "Gagal tambah produk: " + err.Error()}, 500)
		return
	}
	TriggerSync()
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

func isProductInOpenOpname(productID int) bool {
	if db == nil || productID <= 0 {
		return false
	}
	var cnt int
	err := db.QueryRow(`SELECT COUNT(*) FROM stock_opname_items soi 
		JOIN stock_opname_sessions sos ON soi.session_id = sos.id 
		WHERE sos.status = 'open' AND soi.product_id = ?`, productID).Scan(&cnt)
	return err == nil && cnt > 0
}

func isProductInOpenOpnameTx(tx *sql.Tx, productID int) bool {
	if tx == nil || productID <= 0 {
		return false
	}
	var cnt int
	err := tx.QueryRow(`SELECT COUNT(*) FROM stock_opname_items soi 
		JOIN stock_opname_sessions sos ON soi.session_id = sos.id 
		WHERE sos.status = 'open' AND soi.product_id = ?`, productID).Scan(&cnt)
	return err == nil && cnt > 0
}

func handleUpdateProduct(w http.ResponseWriter, r *http.Request) {
	id := parseID(r.URL.Path)
	if id == 0 {
		jsonResponse(w, map[string]string{"error": "Invalid ID"}, 400)
		return
	}
	var p Product
	if err := decodeJSON(w,r, &p); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	var currentStock, reservedStock int
	if err := db.QueryRow("SELECT stock, COALESCE(reserved_stock, 0) FROM products WHERE id=?", id).Scan(&currentStock, &reservedStock); err != nil {
		jsonResponse(w, map[string]string{"error": "Produk tidak ditemukan"}, 404)
		return
	}
	if p.Stock != currentStock {
		if isProductInOpenOpname(id) {
			jsonResponse(w, map[string]string{"error": "Produk sedang dalam sesi Stock Opname aktif; stok tidak dapat diubah"}, 409)
			return
		}
		if p.Stock < reservedStock {
			jsonResponse(w, map[string]string{"error": fmt.Sprintf("Stok tidak boleh kurang dari stok reservasi online (%d)", reservedStock)}, 400)
			return
		}
	}
	p.Planogram = strings.TrimSpace(p.Planogram)
	_, err := db.Exec("UPDATE products SET name=?,planogram=?,description=?,price=?,cost=?,category=?,stock=?,min_stock=?,unit=?,barcode=?,promo_price=?,promo_active=?,tax_rate=?,image_url=?,sync_status='pending' WHERE id=?",
		p.Name, p.Planogram, p.Description, p.Price, p.Cost, p.Category, p.Stock, p.MinStock, p.Unit, p.Barcode, p.PromoPrice, p.PromoActive, p.TaxRate, p.ImageURL, id)
	if err != nil {
		logError("handleUpdateProduct", err)
		jsonResponse(w, map[string]string{"error": "Gagal update produk"}, 500)
		return
	}
	TriggerSync()
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

func handleDeleteProduct(w http.ResponseWriter, r *http.Request) {
	id := parseID(r.URL.Path)
	if id == 0 {
		jsonResponse(w, map[string]string{"error": "Invalid ID"}, 400)
		return
	}
	_, err := db.Exec("UPDATE products SET active=0,sync_status='pending' WHERE id=?", id)
	if err != nil {
		logError("handleDeleteProduct", err)
		jsonResponse(w, map[string]string{"error": "Gagal hapus produk"}, 500)
		return
	}
	TriggerSync()
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

// === Shifts ===
func handleOpenShift(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Cashier     string `json:"cashier"`
		ShiftName   string `json:"shift_name"`
		OpeningCash int    `json:"opening_cash"`
	}
	if err := decodeJSON(w,r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	if req.OpeningCash < 0 {
		jsonResponse(w, map[string]string{"error": "Modal awal tidak boleh negatif"}, 400)
		return
	}
	_, sess := getSessionInfo(r)
	if sess != nil && sess.username != "" {
		if sess.role != "admin" || strings.TrimSpace(req.Cashier) == "" {
			req.Cashier = sess.username
		}
	}
	if req.Cashier == "" {
		req.Cashier = "admin"
	}
	if strings.TrimSpace(req.ShiftName) == "" {
		req.ShiftName = "Fulltime"
	}
	openedAt := now()
	res, err := db.Exec("INSERT INTO shifts (shift_name,cashier,opened_at,opening_cash,status,sync_status) VALUES (?,?,?,?,?,?)",
		req.ShiftName, req.Cashier, openedAt, req.OpeningCash, "open", "pending")
	if err != nil {
		logError("handleOpenShift", err)
		jsonResponse(w, map[string]string{"error": "Gagal buka shift"}, 500)
		return
	}
	sid, _ := res.LastInsertId()
	db.Exec("INSERT INTO cash_log (shift_id,type,amount,description,created_at,sync_status) VALUES (?,?,?,?,?,'pending')",
		sid, "opening", req.OpeningCash, fmt.Sprintf("Opening cash shift %s", req.ShiftName), now())

	var dispName string
	db.QueryRow("SELECT display_name FROM users WHERE username=?", req.Cashier).Scan(&dispName)
	if dispName == "" {
		dispName = req.Cashier
	}
	wsBroadcast(WSMessage{
		Type: "shift_open",
		Data: map[string]interface{}{
			"shift_id": sid,
			"cashier":  dispName,
		},
	})
	go TriggerSync()

	jsonResponse(w, map[string]interface{}{
		"status":       "ok",
		"id":           sid,
		"shift_id":     sid,
		"shift_name":   req.ShiftName,
		"cashier":      req.Cashier,
		"opening_cash": req.OpeningCash,
	}, 200)
}

func handleGetShifts(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	var rows *sql.Rows
	var err error
	if status != "" {
		rows, err = db.Query(`SELECT s.id,s.shift_name,s.cashier,COALESCE(u.display_name,s.cashier),s.opened_at,s.closed_at,s.opening_cash,s.closing_cash,s.expected_cash,s.cash_sales,COALESCE(s.cash_in,0),s.cash_out,s.cash_discrepancy,s.total_sales,s.total_tx,s.status FROM shifts s LEFT JOIN users u ON s.cashier=u.username WHERE s.status=? ORDER BY s.opened_at DESC`, status)
	} else {
		rows, err = db.Query(`SELECT s.id,s.shift_name,s.cashier,COALESCE(u.display_name,s.cashier),s.opened_at,s.closed_at,s.opening_cash,s.closing_cash,s.expected_cash,s.cash_sales,COALESCE(s.cash_in,0),s.cash_out,s.cash_discrepancy,s.total_sales,s.total_tx,s.status FROM shifts s LEFT JOIN users u ON s.cashier=u.username ORDER BY s.opened_at DESC LIMIT 50`)
	}
	if err != nil {
		logError("handleGetShifts", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()
	var shifts []Shift
	for rows.Next() {
		var s Shift
		rows.Scan(&s.ID, &s.ShiftName, &s.Cashier, &s.CashierName, &s.OpenedAt, &s.ClosedAt, &s.OpeningCash, &s.ClosingCash, &s.ExpectedCash, &s.CashSales, &s.CashIn, &s.CashOut, &s.Discrepancy, &s.TotalSales, &s.TotalTx, &s.Status)
		s.OpenedAt = normalizeSyncTimestamp(s.OpenedAt)
		if s.ClosedAt != nil && *s.ClosedAt != "" {
			c := normalizeSyncTimestamp(*s.ClosedAt)
			s.ClosedAt = &c
		}
		shifts = append(shifts, s)
	}
	if shifts == nil {
		shifts = []Shift{}
	}
	for i := range shifts {
		populateOpenShiftStats(&shifts[i])
	}
	jsonResponse(w, shifts, 200)
}

func handleGetActiveShifts(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query(`SELECT s.id,s.shift_name,s.cashier,COALESCE(u.display_name,s.cashier),s.opened_at,s.closed_at,s.opening_cash,s.closing_cash,s.expected_cash,s.cash_sales,COALESCE(s.cash_in,0),s.cash_out,s.cash_discrepancy,s.total_sales,s.total_tx,s.status FROM shifts s LEFT JOIN users u ON s.cashier=u.username WHERE s.status='open' ORDER BY s.id DESC`)
	if err != nil {
		logError("handleGetActiveShifts", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	var shifts []Shift
	for rows.Next() {
		var s Shift
		rows.Scan(&s.ID, &s.ShiftName, &s.Cashier, &s.CashierName, &s.OpenedAt, &s.ClosedAt, &s.OpeningCash, &s.ClosingCash, &s.ExpectedCash, &s.CashSales, &s.CashIn, &s.CashOut, &s.Discrepancy, &s.TotalSales, &s.TotalTx, &s.Status)
		s.OpenedAt = normalizeSyncTimestamp(s.OpenedAt)
		if s.ClosedAt != nil && *s.ClosedAt != "" {
			c := normalizeSyncTimestamp(*s.ClosedAt)
			s.ClosedAt = &c
		}
		shifts = append(shifts, s)
	}
	// Close rows before running follow-up queries to avoid SQLite SetMaxOpenConns(1) deadlock
	rows.Close()
	for i := range shifts {
		populateOpenShiftStats(&shifts[i])
	}
	if shifts == nil {
		shifts = []Shift{}
	}
	jsonResponse(w, shifts, 200)
}

func populateOpenShiftStats(s *Shift) {
	if db == nil || s == nil || s.Status != "open" {
		return
	}
	var cs, co, ci int
	db.QueryRow("SELECT COALESCE(SUM(grand_total),0) FROM transactions WHERE shift_id=? AND payment='CASH' AND status='completed'", s.ID).Scan(&cs)
	db.QueryRow("SELECT COALESCE(SUM(amount),0) FROM cash_log WHERE shift_id=? AND (type='cash_drop' OR type='cash_out')", s.ID).Scan(&co)
	db.QueryRow("SELECT COALESCE(SUM(amount),0) FROM cash_log WHERE shift_id=? AND type='cash_in'", s.ID).Scan(&ci)
	s.CashSales = cs
	s.CashOut = co
	s.CashIn = ci
	s.ExpectedCash = s.OpeningCash + cs + ci - co
}

func handleGetCurrentShift(w http.ResponseWriter, r *http.Request) {
	_, sess := getSessionInfo(r)
	var s Shift
	var err error
	if sess != nil && sess.username != "" {
		err = db.QueryRow(`SELECT s.id,s.shift_name,s.cashier,COALESCE(u.display_name,s.cashier),s.opened_at,s.closed_at,s.opening_cash,s.closing_cash,s.expected_cash,s.cash_sales,COALESCE(s.cash_in,0),s.cash_out,s.cash_discrepancy,s.total_sales,s.total_tx,s.status FROM shifts s LEFT JOIN users u ON s.cashier=u.username WHERE s.status='open' AND s.cashier=? ORDER BY s.id DESC LIMIT 1`, sess.username).
			Scan(&s.ID, &s.ShiftName, &s.Cashier, &s.CashierName, &s.OpenedAt, &s.ClosedAt, &s.OpeningCash, &s.ClosingCash, &s.ExpectedCash, &s.CashSales, &s.CashIn, &s.CashOut, &s.Discrepancy, &s.TotalSales, &s.TotalTx, &s.Status)
	} else {
		jsonResponse(w, nil, 200)
		return
	}
	if err != nil {
		jsonResponse(w, nil, 200)
		return
	}
	s.OpenedAt = normalizeSyncTimestamp(s.OpenedAt)
	if s.ClosedAt != nil && *s.ClosedAt != "" {
		c := normalizeSyncTimestamp(*s.ClosedAt)
		s.ClosedAt = &c
	}
	populateOpenShiftStats(&s)
	jsonResponse(w, s, 200)
}

func closeShiftAtomic(shiftID int, closingCashPtr *int, notes string) (map[string]interface{}, int, string) {
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("closeShiftAtomic begin", err)
		return nil, 500, "Database error"
	}
	defer tx.Rollback()

	var shift Shift
	if err := tx.QueryRow("SELECT id,opening_cash,shift_name FROM shifts WHERE id=? AND status='open'", shiftID).
		Scan(&shift.ID, &shift.OpeningCash, &shift.ShiftName); err != nil {
		return nil, 404, "Shift tidak ditemukan atau sudah ditutup"
	}

	var cashSales, qrisSales, cashOut, cashIn, totalSales, totalTx int
	tx.QueryRow("SELECT COALESCE(SUM(grand_total),0) FROM transactions WHERE shift_id=? AND payment='CASH' AND status='completed'", shiftID).Scan(&cashSales)
	tx.QueryRow("SELECT COALESCE(SUM(grand_total),0) FROM transactions WHERE shift_id=? AND payment!='CASH' AND status='completed'", shiftID).Scan(&qrisSales)
	tx.QueryRow("SELECT COALESCE(SUM(amount),0) FROM cash_log WHERE shift_id=? AND (type='cash_drop' OR type='cash_out')", shiftID).Scan(&cashOut)
	tx.QueryRow("SELECT COALESCE(SUM(amount),0) FROM cash_log WHERE shift_id=? AND type='cash_in'", shiftID).Scan(&cashIn)
	tx.QueryRow("SELECT COALESCE(SUM(grand_total),0), COUNT(*) FROM transactions WHERE shift_id=? AND status='completed'", shiftID).Scan(&totalSales, &totalTx)

	expected := shift.OpeningCash + cashSales + cashIn - cashOut
	closingCash := expected
	discrepancy := 0
	if closingCashPtr != nil {
		closingCash = *closingCashPtr
		discrepancy = closingCash - expected
	}

	res, err := tx.Exec(`UPDATE shifts SET closed_at=?,closing_cash=?,expected_cash=?,cash_sales=?,cash_in=?,cash_out=?,cash_discrepancy=?,total_sales=?,total_tx=?,status='closed',sync_status='pending'
		WHERE id=? AND status='open'`,
		now(), closingCash, expected, cashSales, cashIn, cashOut, discrepancy, totalSales, totalTx, shiftID)
	if err != nil {
		logError("closeShiftAtomic update", err)
		return nil, 500, "Gagal menutup shift"
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		return nil, 409, "Shift sudah ditutup oleh proses lain"
	}
	if qrisSales > 0 {
		tx.Exec("INSERT INTO cash_log (shift_id,type,amount,description,created_at,sync_status) VALUES (?,?,?,?,?,'pending')",
			shiftID, "qris_sales", qrisSales, fmt.Sprintf("Penjualan QRIS/Non-Tunai shift %s", shift.ShiftName), now())
	}
	desc := fmt.Sprintf("Closing cash shift %s", shift.ShiftName)
	if notes != "" {
		desc = fmt.Sprintf("Closing cash shift %s: %s", shift.ShiftName, notes)
	}
	tx.Exec("INSERT INTO cash_log (shift_id,type,amount,description,created_at,sync_status) VALUES (?,?,?,?,?,'pending')",
		shiftID, "closing", closingCash, desc, now())

	if err := tx.Commit(); err != nil {
		logError("closeShiftAtomic commit", err)
		return nil, 500, "Gagal menyimpan penutupan shift"
	}

	go TriggerSync()
	wsBroadcast(WSMessage{
		Type: "shift_close",
		Data: map[string]interface{}{"shift_id": shiftID},
	})

	return map[string]interface{}{
		"status":      "ok",
		"shift_id":    shiftID,
		"opening":     shift.OpeningCash,
		"cash_sales":  cashSales,
		"cash_in":     cashIn,
		"cash_out":    cashOut,
		"qris_sales":  qrisSales,
		"total_sales": totalSales,
		"total_tx":    totalTx,
		"expected":    expected,
		"closing":     closingCash,
		"discrepancy": discrepancy,
	}, 200, ""
}

func handleCloseCurrentShift(w http.ResponseWriter, r *http.Request) {
	_, sess := getSessionInfo(r)
	var req struct {
		ShiftID     int    `json:"shift_id"`
		ClosingCash *int   `json:"closing_cash"`
		ActualCash  *int   `json:"actual_cash"`
		Notes       string `json:"notes"`
	}
	decodeJSON(w, r, &req)

	shiftID := req.ShiftID
	if shiftID == 0 {
		var err error
		if sess != nil && sess.username != "" && sess.role != "admin" {
			err = db.QueryRow("SELECT id FROM shifts WHERE status='open' AND cashier=? ORDER BY id DESC LIMIT 1", sess.username).Scan(&shiftID)
		} else {
			err = db.QueryRow("SELECT id FROM shifts WHERE status='open' ORDER BY id DESC LIMIT 1").Scan(&shiftID)
		}
		if err != nil || shiftID == 0 {
			jsonResponse(w, map[string]string{"error": "Tidak ada shift aktif yang terbuka"}, 404)
			return
		}
	} else if sess != nil && sess.role != "admin" {
		var shiftCashier string
		if err := db.QueryRow("SELECT cashier FROM shifts WHERE id=? AND status='open'", shiftID).Scan(&shiftCashier); err != nil {
			jsonResponse(w, map[string]string{"error": "Shift tidak ditemukan atau sudah ditutup"}, 404)
			return
		}
		if shiftCashier != sess.username {
			jsonResponse(w, map[string]string{"error": "Anda tidak berhak menutup shift kasir lain"}, 403)
			return
		}
	}

	closingPtr := req.ClosingCash
	if req.ActualCash != nil {
		closingPtr = req.ActualCash
	}
	resp, code, errMsg := closeShiftAtomic(shiftID, closingPtr, req.Notes)
	if errMsg != "" {
		jsonResponse(w, map[string]string{"error": errMsg}, code)
		return
	}
	jsonResponse(w, resp, code)
}

func handleCloseShift(w http.ResponseWriter, r *http.Request) {
	id := parseID(r.URL.Path)
	if id == 0 {
		jsonResponse(w, map[string]string{"error": "Invalid ID"}, 400)
		return
	}
	var req struct {
		ClosingCash *int   `json:"closing_cash"`
		Notes       string `json:"notes"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	resp, code, errMsg := closeShiftAtomic(id, req.ClosingCash, req.Notes)
	if errMsg != "" {
		jsonResponse(w, map[string]string{"error": errMsg}, code)
		return
	}
	jsonResponse(w, resp, code)
}

func handleCloseShiftSelf(w http.ResponseWriter, r *http.Request) {
	token, sess := getSessionInfo(r)
	if token == "" || sess == nil {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}

	id := parseID(r.URL.Path)
	if id == 0 {
		jsonResponse(w, map[string]string{"error": "Invalid ID"}, 400)
		return
	}

	var req struct {
		ClosingCash *int   `json:"closing_cash"`
		Notes       string `json:"notes"`
	}
	decodeJSON(w, r, &req)

	var shiftCashier string
	if err := db.QueryRow("SELECT cashier FROM shifts WHERE id=? AND status='open'", id).Scan(&shiftCashier); err != nil {
		jsonResponse(w, map[string]string{"error": "Shift tidak ditemukan atau sudah ditutup"}, 404)
		return
	}
	if sess.role != "admin" && shiftCashier != "" && shiftCashier != sess.username && shiftCashier != sess.role {
		jsonResponse(w, map[string]string{"error": "Shift bukan milik kasir ini"}, 403)
		return
	}

	resp, code, errMsg := closeShiftAtomic(id, req.ClosingCash, req.Notes)
	if errMsg != "" {
		jsonResponse(w, map[string]string{"error": errMsg}, code)
		return
	}
	jsonResponse(w, resp, code)
}

// === Cash ===
func recordShiftCashLog(w http.ResponseWriter, r *http.Request, logType, label, defaultDesc string) {
	_, sess := getSessionInfo(r)
	if sess == nil {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}

	var req struct {
		ShiftID     int    `json:"shift_id"`
		Amount      int    `json:"amount"`
		Description string `json:"description"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}
	if req.ShiftID <= 0 {
		jsonResponse(w, map[string]string{"error": "Shift ID tidak valid"}, 400)
		return
	}
	if req.Amount <= 0 {
		jsonResponse(w, map[string]string{"error": fmt.Sprintf("Nominal %s harus lebih besar dari 0", label)}, 400)
		return
	}

	var shiftCashier, shiftStatus string
	if err := db.QueryRow("SELECT cashier, status FROM shifts WHERE id=?", req.ShiftID).Scan(&shiftCashier, &shiftStatus); err != nil {
		jsonResponse(w, map[string]string{"error": "Shift tidak ditemukan"}, 404)
		return
	}
	if shiftStatus != "open" {
		jsonResponse(w, map[string]string{"error": "Shift kasir sudah ditutup"}, 400)
		return
	}
	if sess.role != "admin" && shiftCashier != "" && shiftCashier != sess.username && shiftCashier != sess.role {
		jsonResponse(w, map[string]string{"error": "Shift bukan milik kasir ini"}, 403)
		return
	}

	if strings.TrimSpace(req.Description) == "" {
		req.Description = defaultDesc
	}
	_, err := db.Exec("INSERT INTO cash_log (shift_id,type,amount,description,created_at,sync_status) VALUES (?,?,?,?,?,'pending')",
		req.ShiftID, logType, req.Amount, req.Description, now())
	if err != nil {
		logError("recordShiftCashLog", err)
		jsonResponse(w, map[string]string{"error": fmt.Sprintf("Gagal mencatat %s", label)}, 500)
		return
	}
	go TriggerSync()
	wsBroadcast(WSMessage{
		Type: "cash_update",
		Data: map[string]interface{}{"shift_id": req.ShiftID, "type": logType, "amount": req.Amount, "desc": req.Description},
	})
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

func handleCashDrop(w http.ResponseWriter, r *http.Request) {
	recordShiftCashLog(w, r, "cash_drop", "cash drop", "Cash drop ke bank / brankas")
}

func handleCashIn(w http.ResponseWriter, r *http.Request) {
	recordShiftCashLog(w, r, "cash_in", "cash in", "Suntikan modal / uang kembalian")
}

func handleGetCashLog(w http.ResponseWriter, r *http.Request) {
	id := parseID(r.URL.Path)
	var rows *sql.Rows
	var err error
	if id > 0 {
		rows, err = db.Query("SELECT id,shift_id,type,amount,description,created_at FROM cash_log WHERE shift_id=? ORDER BY created_at DESC", id)
	} else {
		rows, err = db.Query("SELECT id,shift_id,type,amount,description,created_at FROM cash_log ORDER BY created_at DESC LIMIT 150")
	}
	if err != nil {
		logError("handleGetCashLog", err)
		jsonResponse(w, []CashLog{}, 200)
		return
	}
	defer rows.Close()
	var logs []CashLog
	for rows.Next() {
		var l CashLog
		rows.Scan(&l.ID, &l.ShiftID, &l.Type, &l.Amount, &l.Description, &l.CreatedAt)
		l.CreatedAt = normalizeSyncTimestamp(l.CreatedAt)
		logs = append(logs, l)
	}
	if logs == nil {
		logs = []CashLog{}
	}
	jsonResponse(w, logs, 200)
}

// === Members ===
func handleGetMembers(w http.ResponseWriter, r *http.Request) {
	search := r.URL.Query().Get("search")
	var rows *sql.Rows
	var err error
	if search != "" {
		s := "%" + search + "%"
		rows, err = db.Query("SELECT id,member_id,name,phone,email,points,tier,active FROM members WHERE active=1 AND (name LIKE ? OR phone LIKE ? OR member_id LIKE ?)", s, s, s)
	} else {
		rows, err = db.Query("SELECT id,member_id,name,phone,email,points,tier,active FROM members WHERE active=1 ORDER BY name")
	}
	if err != nil {
		logError("handleGetMembers", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()
	var members []Member
	for rows.Next() {
		var m Member
		rows.Scan(&m.ID, &m.MemberID, &m.Name, &m.Phone, &m.Email, &m.Points, &m.Tier, &m.Active)
		members = append(members, m)
	}
	if members == nil {
		members = []Member{}
	}
	jsonResponse(w, members, 200)
}

func handleAddMember(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name  string `json:"name"`
		Phone string `json:"phone"`
		Email string `json:"email"`
	}
	decodeJSON(w,r, &req)
	mid := generateID("MEM", 6)
	db.Exec("INSERT INTO members (member_id,name,phone,email,sync_status) VALUES (?,?,?,?,'pending')", mid, req.Name, req.Phone, req.Email)
	go TriggerSync()
	jsonResponse(w, map[string]string{"status": "ok", "member_id": mid}, 200)
}

func handleGetMember(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	mid := parts[len(parts)-1]
	var m Member
	// Search by member_id OR name (LIKE)
	err := db.QueryRow("SELECT id,member_id,name,phone,email,points,tier FROM members WHERE active=1 AND (member_id=? OR name LIKE ?)", mid, "%"+mid+"%").
		Scan(&m.ID, &m.MemberID, &m.Name, &m.Phone, &m.Email, &m.Points, &m.Tier)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Member not found"}, 404)
		return
	}
	jsonResponse(w, m, 200)
}

func handleUpdateMember(w http.ResponseWriter, r *http.Request) {
	cleanPath := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 3 {
		jsonResponse(w, map[string]string{"error": "Member ID invalid"}, 400)
		return
	}
	target := strings.TrimSpace(parts[len(parts)-1])
	var req struct {
		Name  string `json:"name"`
		Phone string `json:"phone"`
		Email string `json:"email"`
		Tier  string `json:"tier"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.Phone = strings.TrimSpace(req.Phone)
	req.Email = strings.TrimSpace(req.Email)
	req.Tier = strings.ToLower(strings.TrimSpace(req.Tier))
	if req.Name == "" || req.Phone == "" {
		jsonResponse(w, map[string]string{"error": "Nama dan No. HP wajib diisi"}, 400)
		return
	}
	if req.Tier == "" {
		req.Tier = "basic"
	}
	var res sql.Result
	var err error
	if id, pErr := strconv.Atoi(target); pErr == nil && id > 0 {
		res, err = db.Exec("UPDATE members SET name=?, phone=?, email=?, tier=?, sync_status='pending' WHERE id=? AND active=1", req.Name, req.Phone, req.Email, req.Tier, id)
	} else {
		res, err = db.Exec("UPDATE members SET name=?, phone=?, email=?, tier=?, sync_status='pending' WHERE member_id=? AND active=1", req.Name, req.Phone, req.Email, req.Tier, target)
	}
	if err != nil {
		logError("handleUpdateMember", err)
		jsonResponse(w, map[string]string{"error": "Gagal memperbarui member"}, 500)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		jsonResponse(w, map[string]string{"error": "Member tidak ditemukan"}, 404)
		return
	}
	auditLog("member_update", "member", target, getSessionUsername(r), fmt.Sprintf("Updated member %s", req.Name))
	go TriggerSync()
	jsonResponse(w, map[string]string{"status": "ok", "message": "Data member berhasil diperbarui"}, 200)
}

func handleDeleteMember(w http.ResponseWriter, r *http.Request) {
	cleanPath := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 3 {
		jsonResponse(w, map[string]string{"error": "Member ID invalid"}, 400)
		return
	}
	target := strings.TrimSpace(parts[len(parts)-1])
	var res sql.Result
	var err error
	if id, pErr := strconv.Atoi(target); pErr == nil && id > 0 {
		res, err = db.Exec("UPDATE members SET active=0, sync_status='pending' WHERE id=? AND active=1", id)
	} else {
		res, err = db.Exec("UPDATE members SET active=0, sync_status='pending' WHERE member_id=? AND active=1", target)
	}
	if err != nil {
		logError("handleDeleteMember", err)
		jsonResponse(w, map[string]string{"error": "Gagal menghapus member"}, 500)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		jsonResponse(w, map[string]string{"error": "Member tidak ditemukan"}, 404)
		return
	}
	auditLog("member_delete", "member", target, getSessionUsername(r), "Soft-deleted member")
	go TriggerSync()
	jsonResponse(w, map[string]string{"status": "ok", "message": "Member berhasil dihapus"}, 200)
}

// === Manager Approval: Price Override ===
func handleApprovePriceOverride(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ManagerUsername string `json:"manager_username"`
		ManagerPassword string `json:"manager_password"`
		ProductID       int    `json:"product_id"`
		OriginalPrice   int    `json:"original_price"`
		OverridePrice   int    `json:"override_price"`
		Reason          string `json:"reason"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}

	mgrUser := strings.TrimSpace(req.ManagerUsername)
	mgrPass := strings.TrimSpace(req.ManagerPassword)
	if mgrUser == "" || mgrPass == "" {
		jsonResponse(w, map[string]string{"error": "Username dan PIN/Password manajer wajib diisi"}, 400)
		return
	}
	if !checkRateLimit("override:"+clientIP(r)+":"+strings.ToLower(mgrUser), 10, 5*time.Minute) {
		jsonResponse(w, map[string]string{"error": "Terlalu banyak percobaan approval. Silakan coba lagi beberapa menit lagi."}, 429)
		return
	}
	if req.OverridePrice < 0 {
		jsonResponse(w, map[string]string{"error": "Harga override tidak boleh bernilai negatif"}, 400)
		return
	}

	var user User
	err := db.QueryRow("SELECT id, username, password, display_name, role FROM users WHERE username=? AND active=1", mgrUser).
		Scan(&user.ID, &user.Username, &user.Password, &user.DisplayName, &user.Role)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Akun manajer tidak ditemukan atau non-aktif"}, 401)
		return
	}

	if user.Role != "admin" && user.Role != "manager" {
		jsonResponse(w, map[string]string{"error": "Hanya akun dengan hak akses Manajer atau Admin yang dapat menyetujui perubahan harga"}, 403)
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(mgrPass)); err != nil {
		jsonResponse(w, map[string]string{"error": "PIN atau password manajer salah"}, 401)
		return
	}

	actualOriginalPrice := req.OriginalPrice
	if req.ProductID > 0 {
		var pPrice, pPromoPrice, pPromoActive int
		err := db.QueryRow("SELECT price, promo_price, promo_active FROM products WHERE id=?", req.ProductID).
			Scan(&pPrice, &pPromoPrice, &pPromoActive)
		if err == nil {
			actualOriginalPrice = pPrice
			if pPromoActive == 1 && pPromoPrice > 0 {
				actualOriginalPrice = pPromoPrice
			}
		}
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "Disetujui Manajer"
	}

	token := generateOverrideToken(req.ProductID, actualOriginalPrice, req.OverridePrice, user.Username)

	jsonResponse(w, map[string]interface{}{
		"status":           "ok",
		"override_token":   token,
		"manager_username": user.Username,
		"manager_name":     user.DisplayName,
		"original_price":   actualOriginalPrice,
		"override_price":   req.OverridePrice,
		"reason":           reason,
	}, 200)
}

// === Checkout (with transaction + stock check) ===
func handleCheckout(w http.ResponseWriter, r *http.Request) {
	var req CheckoutReq
	decodeJSON(w,r, &req)

	if len(req.Items) == 0 {
		jsonResponse(w, map[string]string{"error": "Cart kosong"}, 400)
		return
	}

	_, sess := getSessionInfo(r)
	if sess != nil && sess.username != "" {
		if sess.role != "admin" || strings.TrimSpace(req.Cashier) == "" {
			req.Cashier = sess.username
		}
	}

	// Shift validation: every transaction must belong to an active shift
	shiftID := req.ShiftID
	if shiftID <= 0 {
		var sID int
		err := db.QueryRow("SELECT id FROM shifts WHERE status='open' AND cashier=? ORDER BY id DESC LIMIT 1", req.Cashier).Scan(&sID)
		if err == nil && sID > 0 {
			shiftID = sID
			req.ShiftID = sID
		} else {
			jsonResponse(w, map[string]string{"error": "Shift kasir belum dibuka. Silakan buka shift terlebih dahulu sebelum memproses transaksi."}, 400)
			return
		}
	} else {
		var sStatus, sCashier string
		err := db.QueryRow("SELECT status, cashier FROM shifts WHERE id=?", shiftID).Scan(&sStatus, &sCashier)
		if err != nil || sStatus != "open" {
			jsonResponse(w, map[string]string{"error": "Shift kasir tidak aktif atau sudah ditutup. Buka shift baru terlebih dahulu."}, 400)
			return
		}
		if sess != nil && sess.role != "admin" && sCashier != sess.username {
			jsonResponse(w, map[string]string{"error": "Shift kasir bukan milik akun Anda"}, 403)
			return
		}
	}

	maxCashierDiscPct := 20.0
	if sess != nil && sess.role != "admin" && sess.role != "manager" {
		var cfgDisc string
		if db.QueryRow("SELECT value FROM settings WHERE key='max_cashier_discount_pct'").Scan(&cfgDisc) == nil && cfgDisc != "" {
			if parsed, pErr := strconv.ParseFloat(strings.TrimSpace(cfgDisc), 64); pErr == nil && parsed >= 0 && parsed <= 100 {
				maxCashierDiscPct = parsed
			}
		}
	}

	txID := generateID("TX", 8)
	total := 0
	type checkoutItem struct {
		ProductID int     `json:"product_id"`
		Name      string  `json:"name"`
		Qty       int     `json:"qty"`
		Price     int     `json:"price"`
		Discount  float64 `json:"discount"`
		Subtotal  int     `json:"subtotal"`
		TaxRate   float64 `json:"tax_rate"`
		Notes     string  `json:"notes"`
	}
	// Idempotency check (fast-path)
	idempKey := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if idempKey != "" {
		var cachedJSON string
		var cachedCode int
		if err := db.QueryRow("SELECT response_json, status_code FROM idempotency_keys WHERE key=? AND expires_at > ?", idempKey, now()).Scan(&cachedJSON, &cachedCode); err == nil && cachedJSON != "" {
			if cachedCode <= 0 {
				cachedCode = 200
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			w.WriteHeader(cachedCode)
			w.Write([]byte(cachedJSON))
			return
		}
	}

	// Prevent concurrent checkout
	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	if idempKey != "" {
		var cachedJSON string
		var cachedCode int
		if err := db.QueryRow("SELECT response_json, status_code FROM idempotency_keys WHERE key=? AND expires_at > ?", idempKey, now()).Scan(&cachedJSON, &cachedCode); err == nil && cachedJSON != "" {
			if cachedCode <= 0 {
				cachedCode = 200
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			w.WriteHeader(cachedCode)
			w.Write([]byte(cachedJSON))
			return
		}
	}

	var items []checkoutItem
	var failedItems []string
	var usedTokensToConsume []string

	// Use transaction for stock deduction
	sqlTx, err := db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelDefault})
	if err != nil {
		logError("checkout begin", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer sqlTx.Rollback()
	createdAtWIB := now()

	allowedVirtualPrefixes := []string{"e-trans", "e-voucher", "infaq", "pulsa", "token", "topup", "layanan e-trans"}

	for _, ci := range req.Items {
		if ci.Qty <= 0 {
			jsonResponse(w, map[string]string{"error": "Jumlah produk tidak valid (harus lebih dari 0)"}, 400)
			return
		}
		if ci.ProductID <= 0 {
			itemName := strings.TrimSpace(ci.Name)
			if itemName == "" {
				itemName = "Layanan E-Trans"
			}
			lowerName := strings.ToLower(itemName)
			allowed := false
			for _, pfx := range allowedVirtualPrefixes {
				if strings.HasPrefix(lowerName, pfx) {
					allowed = true
					break
				}
			}
			if !allowed {
				jsonResponse(w, map[string]string{"error": "Item virtual tidak diizinkan (hanya E-Trans, E-Voucher, atau Infaq)"}, 400)
				return
			}
			effectivePrice := ci.Price
			if effectivePrice <= 0 {
				jsonResponse(w, map[string]string{"error": "Harga layanan virtual harus lebih dari 0"}, 400)
				return
			}
			if ci.Discount != 0 {
				jsonResponse(w, map[string]string{"error": "Layanan virtual tidak mendukung diskon"}, 400)
				return
			}
			sub := effectivePrice * ci.Qty
			total += sub
			items = append(items, checkoutItem{
				ProductID: 0,
				Name:      itemName,
				Qty:       ci.Qty,
				Price:     effectivePrice,
				Discount:  0,
				Subtotal:  sub,
				TaxRate:   0,
				Notes:     ci.Notes,
			})
			sqlTx.Exec(`INSERT INTO tx_items (tx_id,product_id,name,qty,price,discount,subtotal,notes,override_price,override_manager,override_reason) 
				VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
				txID, 0, itemName, ci.Qty, effectivePrice, 0, sub, ci.Notes, 0, "", "")
			continue
		}
		var p Product
		err := sqlTx.QueryRow("SELECT id,name,price,promo_price,promo_active,stock,COALESCE(reserved_stock,0),tax_rate FROM products WHERE id=? AND active=1", ci.ProductID).
			Scan(&p.ID, &p.Name, &p.Price, &p.PromoPrice, &p.PromoActive, &p.Stock, &p.ReservedStock, &p.TaxRate)
		if err != nil {
			failedItems = append(failedItems, fmt.Sprintf("Produk ID %d tidak ditemukan", ci.ProductID))
			continue
		}
		// Guard: Check if product is locked in an active stock opname session
		if isProductInOpenOpnameTx(sqlTx, ci.ProductID) {
			failedItems = append(failedItems, fmt.Sprintf("%s (sedang dalam sesi Stock Opname)", p.Name))
			continue
		}
		availStock := p.Stock - p.ReservedStock
		if availStock < 0 {
			availStock = 0
		}
		if availStock < ci.Qty {
			failedItems = append(failedItems, fmt.Sprintf("%s (stok tersedia: %d, reservasi online: %d, diminta: %d)", p.Name, availStock, p.ReservedStock, ci.Qty))
			continue
		}
		effectivePrice := p.Price
		if p.PromoActive == 1 && p.PromoPrice > 0 {
			effectivePrice = p.PromoPrice
		}
		catalogPrice := effectivePrice
		overrideManager := ""
		overrideReason := ""

		// Price override evaluation
		reqOverridePrice := ci.OverridePrice
		if reqOverridePrice == 0 && ci.Price > 0 && ci.Price != effectivePrice {
			reqOverridePrice = ci.Price
		}

		if reqOverridePrice > 0 && reqOverridePrice != effectivePrice {
			mgr, ok := validateOverrideToken(ci.OverrideToken, p.ID, effectivePrice, reqOverridePrice)
			if !ok {
				failedItems = append(failedItems, fmt.Sprintf("%s (perubahan harga Rp%d ke Rp%d memerlukan approval manajer yang sah)", p.Name, effectivePrice, reqOverridePrice))
				continue
			}
			usedTokensToConsume = append(usedTokensToConsume, ci.OverrideToken)
			effectivePrice = reqOverridePrice
			overrideManager = mgr
			overrideReason = ci.OverrideReason
		}

		var itemDiscount int
		if ci.DiscountType == "percent" {
			// Round to nearest integer for Rupiah
			itemDiscount = int(math.Round(float64(effectivePrice*ci.Qty) * ci.Discount / 100.0))
		} else if ci.DiscountType == "line_nominal" {
			itemDiscount = int(math.Round(ci.Discount))
		} else {
			itemDiscount = int(ci.Discount) * ci.Qty
		}
		if itemDiscount < 0 { itemDiscount = 0 }
		if sess != nil && sess.role != "admin" && sess.role != "manager" && overrideManager == "" && effectivePrice*ci.Qty > 0 {
			maxAllowed := int(math.Round(float64(effectivePrice*ci.Qty) * maxCashierDiscPct / 100.0))
			if itemDiscount > maxAllowed {
				jsonResponse(w, map[string]string{"error": fmt.Sprintf("Diskon melebihi batas kasir (maks %.0f%%). Memerlukan persetujuan Admin/Manajer.", maxCashierDiscPct)}, 403)
				return
			}
		}
		sub := effectivePrice*ci.Qty - itemDiscount
		if sub < 0 { sub = 0 }
		total += sub
		itemNotes := ci.Notes
		if overrideManager != "" {
			ovrNote := fmt.Sprintf("[Override: Rp%d->Rp%d by @%s: %s]", catalogPrice, effectivePrice, overrideManager, overrideReason)
			if itemNotes != "" {
				itemNotes += " " + ovrNote
			} else {
				itemNotes = ovrNote
			}
		}
		updRes, updErr := sqlTx.Exec("UPDATE products SET stock=stock-? WHERE id=? AND (stock - COALESCE(reserved_stock,0))>=?", ci.Qty, ci.ProductID, ci.Qty)
		if updErr != nil {
			failedItems = append(failedItems, fmt.Sprintf("%s (gagal potong stok)", p.Name))
			continue
		}
		if aff, _ := updRes.RowsAffected(); aff != 1 {
			failedItems = append(failedItems, fmt.Sprintf("%s (stok berubah/tidak cukup)", p.Name))
			continue
		}
		items = append(items, checkoutItem{
			ProductID: ci.ProductID,
			Name:      p.Name,
			Qty:       ci.Qty,
			Price:     effectivePrice,
			Discount:  float64(itemDiscount),
			Subtotal:  sub,
			TaxRate:   p.TaxRate,
			Notes:     itemNotes,
		})
		sqlTx.Exec(`INSERT INTO tx_items (tx_id,product_id,name,qty,price,discount,subtotal,notes,override_price,override_manager,override_reason) 
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			txID, ci.ProductID, p.Name, ci.Qty, effectivePrice, itemDiscount, sub, itemNotes, reqOverridePrice, overrideManager, overrideReason)
		sqlTx.Exec("INSERT INTO inventory_movements (product_id,movement_type,quantity,stock_before,stock_after,reference_type,reference_id,source,reason,user,created_at,sync_status) VALUES (?,?,?,?,?,?,?,?,?,?,?,'pending')",
			ci.ProductID, "sale", -ci.Qty, p.Stock, p.Stock-ci.Qty, "transaction", txID, "checkout", "Sale via checkout", req.Cashier, createdAtWIB)
	}

	if len(failedItems) > 0 {
		jsonResponse(w, map[string]interface{}{
			"error":        "checkout_failed",
			"message":      "Checkout gagal. Beberapa produk tidak dapat diproses: " + strings.Join(failedItems, ", "),
			"failed_items": failedItems,
		}, 400)
		return
	}

	if len(items) == 0 {
		jsonResponse(w, map[string]string{"error": "Tidak ada produk valid"}, 400)
		return
	}

	discount := req.Discount
	// Validate discount
	if discount < 0 {
		jsonResponse(w, map[string]string{"error": "Diskon tidak boleh negatif"}, 400)
		return
	}
	if req.DiscountType == "percent" {
		if req.Discount > 100 {
			jsonResponse(w, map[string]string{"error": "Diskon persen tidak boleh lebih dari 100%"}, 400)
			return
		}
		discount = int(math.Round(float64(total) * float64(req.Discount) / 100.0))
	}
	if sess != nil && sess.role != "admin" && sess.role != "manager" && total > 0 && discount > 0 {
		maxAllowed := int(math.Round(float64(total) * maxCashierDiscPct / 100.0))
		if discount > maxAllowed {
			jsonResponse(w, map[string]string{"error": fmt.Sprintf("Diskon keranjang melebihi batas kasir (maks %.0f%%). Memerlukan persetujuan Admin/Manajer.", maxCashierDiscPct)}, 403)
			return
		}
	}
	infaq := req.Infaq
	if infaq < 0 {
		jsonResponse(w, map[string]string{"error": "Nominal infaq tidak boleh negatif"}, 400)
		return
	}
	if infaq > 0 {
		sqlTx.Exec(`INSERT INTO tx_items (tx_id,product_id,name,qty,price,discount,subtotal,notes,override_price,override_manager,override_reason) 
			VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
			txID, 0, "Infaq Kas Masjid", 1, infaq, 0, infaq, "Infaq Kas Masjid", 0, "", "")
	}

	// Dynamic PPN calculation from settings (0 by default = disabled)
	netSubtotal := total - discount
	if netSubtotal < 0 {
		netSubtotal = 0
	}
	tax := 0
	var ppnRateStr string
	if sqlTx.QueryRow("SELECT value FROM settings WHERE key='ppn_rate'").Scan(&ppnRateStr) == nil && strings.TrimSpace(ppnRateStr) != "" {
		if ppnRate, pErr := strconv.ParseFloat(strings.TrimSpace(ppnRateStr), 64); pErr == nil && ppnRate > 0 {
			tax = int(math.Round(float64(netSubtotal) * ppnRate / 100.0))
		}
	}
	grandTotal := netSubtotal + tax + infaq
	if grandTotal < 0 {
		grandTotal = 0
	}
	amountPaid := req.AmountPaid
	if amountPaid < 0 {
		jsonResponse(w, map[string]string{"error": "Nominal pembayaran tidak boleh negatif"}, 400)
		return
	}
	if amountPaid == 0 {
		amountPaid = grandTotal
	}
	paymentMethod := strings.ToUpper(strings.TrimSpace(req.Payment))
	if paymentMethod == "" {
		paymentMethod = "CASH"
	}
	if paymentMethod == "CASH" && amountPaid < grandTotal {
		jsonResponse(w, map[string]string{"error": fmt.Sprintf("Nominal uang tunai (Rp%d) kurang dari total belanja (Rp%d)", amountPaid, grandTotal)}, 400)
		return
	}
	change := amountPaid - grandTotal
	if change < 0 {
		change = 0
	}

	sqlTx.Exec("INSERT INTO transactions (tx_id,shift_id,total,discount,tax,grand_total,payment,amount_paid,change_amount,customer_name,member_id,cashier,notes,created_at,sync_status) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending')",
		txID, nullInt(req.ShiftID), total, discount, tax, grandTotal, paymentMethod, amountPaid, change,
		req.CustomerName, nullStr(req.MemberID), req.Cashier, req.Notes, createdAtWIB)

	if req.ShiftID > 0 {
		if paymentMethod == "CASH" {
			sqlTx.Exec("UPDATE shifts SET total_sales=total_sales+?, cash_sales=cash_sales+?, total_tx=total_tx+1, sync_status='pending' WHERE id=?", grandTotal, grandTotal, req.ShiftID)
		} else {
			sqlTx.Exec("UPDATE shifts SET total_sales=total_sales+?, total_tx=total_tx+1, sync_status='pending' WHERE id=?", grandTotal, req.ShiftID)
		}
	}
	if req.MemberID != "" {
		sqlTx.Exec("UPDATE members SET points=points+?, sync_status='pending' WHERE member_id=?", grandTotal/1000, req.MemberID)
	}

	txData := map[string]interface{}{
		"status": "ok", "id": txID, "tx_id": txID, "total": total, "discount": discount, "tax": tax, "infaq": infaq,
		"grand_total": grandTotal, "payment": paymentMethod,
		"amount_paid": amountPaid, "change": change, "change_amount": change, "items": items,
		"customer": req.CustomerName, "cashier": req.Cashier, "shift_id": req.ShiftID,
		"time": nowWIB().Format("15:04:05"), "date": nowWIB().Format("2006-01-02"),
	}

	if idempKey != "" {
		if rawResp, mErr := json.Marshal(txData); mErr == nil {
			expAt := nowWIB().Add(24 * time.Hour).Format("2006-01-02 15:04:05")
			sqlTx.Exec("INSERT OR REPLACE INTO idempotency_keys (key,action,response_json,status_code,created_at,expires_at) VALUES (?,?,?,?,?,?)",
				idempKey, "checkout", string(rawResp), 200, createdAtWIB, expAt)
		}
	}

	if err := sqlTx.Commit(); err != nil {
		logError("checkout commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal simpan transaksi"}, 500)
		return
	}
	for _, tok := range usedTokensToConsume {
		consumeOverrideToken(tok)
	}
	auditLog("checkout", "transaction", txID, req.Cashier, fmt.Sprintf("Total: %d, Payment: %s", grandTotal, paymentMethod))

	wsBroadcast(WSMessage{Type: "new_transaction", Data: txData})
	go TriggerSync()
	jsonResponse(w, txData, 200)
}

func nullInt(v int) interface{} {
	if v == 0 {
		return nil
	}
	return v
}

func nullStr(v string) interface{} {
	if v == "" {
		return nil
	}
	return v
}

// === Hold ===
func handleHold(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}
	var req HoldReq
	decodeJSON(w, r, &req)
	holdID := generateID("H", 6)
	res, _ := db.Exec("INSERT INTO holds (hold_id,items_json,customer_name) VALUES (?,?,?)", holdID, string(req.Items), req.CustomerName)
	lastID, _ := res.LastInsertId()
	jsonResponse(w, map[string]interface{}{"status": "ok", "id": lastID, "hold_id": holdID}, 200)
}

func handleGetHolds(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}
	rows, err := db.Query("SELECT id,hold_id,items_json,customer_name,created_at FROM holds ORDER BY created_at DESC")
	if err != nil {
		logError("handleGetHolds", err)
		jsonResponse(w, []map[string]interface{}{}, 200)
		return
	}
	defer rows.Close()
	var holds []map[string]interface{}
	for rows.Next() {
		var id int
		var holdID, itemsJSON, cust, created string
		rows.Scan(&id, &holdID, &itemsJSON, &cust, &created)
		var items interface{}
		json.Unmarshal([]byte(itemsJSON), &items)
		holds = append(holds, map[string]interface{}{"id": id, "hold_id": holdID, "items": items, "customer_name": cust, "created_at": created})
	}
	if holds == nil {
		holds = []map[string]interface{}{}
	}
	jsonResponse(w, holds, 200)
}

func handleDeleteHold(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	target := parts[len(parts)-1]
	if id, err := strconv.Atoi(target); err == nil && id > 0 {
		db.Exec("DELETE FROM holds WHERE id=?", id)
	} else if target != "" {
		db.Exec("DELETE FROM holds WHERE hold_id=?", target)
	}
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

// === Transactions ===
func handleGetTransactions(w http.ResponseWriter, r *http.Request) {
	limit := 100
	if l := r.URL.Query().Get("limit"); l != "" {
		if v, err := strconv.Atoi(l); err == nil {
			limit = v
		}
	}
	q := "SELECT id,tx_id,shift_id,total,discount,tax,grand_total,payment,amount_paid,change_amount,customer_name,cashier,notes,status,created_at FROM transactions WHERE 1=1"
	var args []interface{}
	if date := r.URL.Query().Get("date"); date != "" {
		q += " AND created_at LIKE ?"
		args = append(args, date+"%")
	}
	q += " ORDER BY created_at DESC LIMIT ?"
	args = append(args, limit)

	rows, err := db.Query(q, args...)
	if err != nil {
		logError("handleGetTransactions", err)
		jsonResponse(w, []map[string]interface{}{}, 200)
		return
	}
	var txList []Transaction
	for rows.Next() {
		var t Transaction
		rows.Scan(&t.ID, &t.TxID, &t.ShiftID, &t.Total, &t.Discount, &t.Tax, &t.GrandTotal, &t.Payment, &t.AmountPaid, &t.ChangeAmt, &t.Customer, &t.Cashier, &t.Notes, &t.Status, &t.CreatedAt)
		t.CreatedAt = normalizeSyncTimestamp(t.CreatedAt)
		txList = append(txList, t)
	}
	// Close rows before querying tx_items to avoid SQLite SetMaxOpenConns(1) deadlock
	rows.Close()

	var txs []map[string]interface{}
	for _, t := range txList {
		itemRows, itErr := db.Query("SELECT id,tx_id,product_id,name,qty,price,discount,subtotal,notes FROM tx_items WHERE tx_id=?", t.TxID)
		var items []TxItem
		if itErr == nil {
			for itemRows.Next() {
				var it TxItem
				itemRows.Scan(&it.ID, &it.TxID, &it.ProductID, &it.Name, &it.Qty, &it.Price, &it.Discount, &it.Subtotal, &it.Notes)
				items = append(items, it)
			}
			itemRows.Close()
		}
		txMap := map[string]interface{}{
			"id": t.ID, "tx_id": t.TxID, "shift_id": t.ShiftID, "total": t.Total,
			"discount": t.Discount, "tax": t.Tax, "grand_total": t.GrandTotal,
			"payment": t.Payment, "amount_paid": t.AmountPaid, "change_amount": t.ChangeAmt,
			"customer_name": t.Customer, "cashier": t.Cashier, "notes": t.Notes,
			"status": t.Status, "created_at": t.CreatedAt, "items": items,
		}
		txs = append(txs, txMap)
	}
	if txs == nil {
		txs = []map[string]interface{}{}
	}
	jsonResponse(w, txs, 200)
}

func handleVoidTransaction(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "") {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}
	cleanPath := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(cleanPath, "/")
	var txID string
	for i, p := range parts {
		if p == "transactions" && i+1 < len(parts) {
			txID = parts[i+1]
			break
		}
	}
	if txID == "" && len(parts) >= 2 {
		txID = parts[len(parts)-1]
		if txID == "void" && len(parts) >= 3 {
			txID = parts[len(parts)-2]
		}
	}

	actor := "admin"
	if _, sess := getSessionInfo(r); sess != nil && sess.username != "" {
		actor = sess.username
	}

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	// Begin transaction for reversal
	voidTx, err := db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelDefault})
	if err != nil {
		logError("handleVoidTransaction begin", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer voidTx.Rollback()

	// Read transaction details for reversal atomically
	var status, txPayment, origNotes string
	var txGrandTotal int
	var txMemberID sql.NullString
	var txShiftID sql.NullInt64
	err = voidTx.QueryRow("SELECT status, grand_total, member_id, payment, shift_id, COALESCE(notes, '') FROM transactions WHERE tx_id=?", txID).
		Scan(&status, &txGrandTotal, &txMemberID, &txPayment, &txShiftID, &origNotes)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Transaksi tidak ditemukan"}, 404)
		return
	}
	if status == "voided" {
		jsonResponse(w, map[string]interface{}{"status": "ok", "message": "Already voided (idempotent)"}, 200)
		return
	}

	// 1. Collect line items first, close rows before mutating inside SQLite tx
	voidRows, err := voidTx.Query("SELECT product_id, qty FROM tx_items WHERE tx_id=?", txID)
	if err != nil {
		logError("handleVoidTransaction query items", err)
		jsonResponse(w, map[string]string{"error": "Gagal membaca item transaksi"}, 500)
		return
	}
	var voidedItems []struct{ ProductID, Qty int }
	for voidRows.Next() {
		var item struct{ ProductID, Qty int }
		if err := voidRows.Scan(&item.ProductID, &item.Qty); err == nil && item.ProductID > 0 {
			voidedItems = append(voidedItems, item)
		}
	}
	voidRows.Close()

	// Check opname lock before reversing stock
	for _, item := range voidedItems {
		if isProductInOpenOpnameTx(voidTx, item.ProductID) {
			jsonResponse(w, map[string]string{"error": fmt.Sprintf("Tidak dapat void: produk ID %d sedang dalam sesi Stock Opname aktif", item.ProductID)}, 409)
			return
		}
	}

	// 2. Update status atomically with sync_status='pending' and preserved notes
	voidNote := "voided by " + actor
	if strings.TrimSpace(origNotes) != "" {
		voidNote = origNotes + " | " + voidNote
	}
	res, err := voidTx.Exec("UPDATE transactions SET status='voided', notes=?, sync_status='pending' WHERE tx_id=? AND status='completed'", voidNote, txID)
	if err != nil {
		logError("handleVoidTransaction update status", err)
		jsonResponse(w, map[string]string{"error": "Gagal memperbarui status transaksi"}, 500)
		return
	}
	if aff, _ := res.RowsAffected(); aff != 1 {
		jsonResponse(w, map[string]interface{}{"status": "ok", "message": "Already voided (idempotent)"}, 200)
		return
	}

	nowStr := now()

	// 3. Reverse physical product stock via inventory movements (virtual items product_id <= 0 skipped)
	for _, item := range voidedItems {
		var currentStock int
		if err := voidTx.QueryRow("SELECT stock FROM products WHERE id=?", item.ProductID).Scan(&currentStock); err != nil {
			continue
		}
		if _, err := voidTx.Exec("UPDATE products SET stock=stock+?, sync_status='pending' WHERE id=?", item.Qty, item.ProductID); err != nil {
			logError("handleVoidTransaction restore stock", err)
			jsonResponse(w, map[string]string{"error": "Gagal mengembalikan stok produk"}, 500)
			return
		}
		voidTx.Exec("INSERT INTO inventory_movements (product_id,movement_type,quantity,stock_before,stock_after,reference_type,reference_id,source,reason,user,created_at,sync_status) VALUES (?,?,?,?,?,?,?,?,?,?,?,'pending')",
			item.ProductID, "sale_reversal", item.Qty, currentStock, currentStock+item.Qty, "transaction", txID, "void", "Void reversal", actor, nowStr)
	}

	// 4. Reverse member points (clamped >= 0)
	if txMemberID.Valid && strings.TrimSpace(txMemberID.String) != "" {
		voidTx.Exec("UPDATE members SET points=MAX(0, points-?), sync_status='pending' WHERE (member_id=? OR CAST(id AS TEXT)=?)",
			txGrandTotal/1000, txMemberID.String, txMemberID.String)
	}

	// 5. Reverse cash/shift totals (recompute expected/discrepancy for closed shifts)
	if txShiftID.Valid && txShiftID.Int64 > 0 {
		voidTx.Exec("UPDATE shifts SET total_sales=MAX(0, total_sales-?), total_tx=MAX(0, total_tx-1), sync_status='pending' WHERE id=?", txGrandTotal, txShiftID.Int64)
		if strings.ToUpper(txPayment) == "CASH" {
			voidTx.Exec("UPDATE shifts SET cash_sales=MAX(0, cash_sales-?) WHERE id=?", txGrandTotal, txShiftID.Int64)
		}
		voidTx.Exec(`UPDATE shifts
			SET expected_cash = opening_cash + cash_sales + COALESCE(cash_in, 0) - cash_out,
			    cash_discrepancy = closing_cash - (opening_cash + cash_sales + COALESCE(cash_in, 0) - cash_out)
			WHERE id=? AND status='closed'`, txShiftID.Int64)
	}

	// 6. Reflect voided online order if txID matches an online_orders.order_no
	voidTx.Exec("UPDATE online_orders SET status='cancelled', payment_status='refunded', updated_at=?, sync_status='pending' WHERE order_no=? AND status!='cancelled'", nowStr, txID)

	// 7. Audit
	voidTx.Exec("INSERT INTO audit_log (action,entity,entity_id,user,details) VALUES (?,?,?,?,?)",
		"void", "transaction", txID, actor, fmt.Sprintf("Voided. Reversed stock for %d items, points %d, amount %d", len(voidedItems), txGrandTotal/1000, txGrandTotal))

	if err := voidTx.Commit(); err != nil {
		logError("handleVoidTransaction commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan pembatalan transaksi"}, 500)
		return
	}
	go TriggerSync()
	jsonResponse(w, map[string]interface{}{"status": "ok", "message": "Transaction voided with full reversal"}, 200)
}

func getGlobalLowStockThreshold() int {
	if db == nil {
		return 10
	}
	var val string
	err := db.QueryRow("SELECT value FROM settings WHERE key='low_stock_threshold'").Scan(&val)
	if err == nil {
		if t, err := strconv.Atoi(strings.TrimSpace(val)); err == nil && t >= 0 {
			return t
		}
	}
	return 10
}

func handleGetStats(w http.ResponseWriter, r *http.Request) {
	today := nowWIB().Format("2006-01-02")
	todayPattern := today + "%"

	var totalSales, totalTx, totalProfit, lowStock, memberCount int
	db.QueryRow("SELECT COALESCE(SUM(grand_total),0) FROM transactions WHERE created_at LIKE ? AND status='completed'", todayPattern).Scan(&totalSales)
	db.QueryRow("SELECT COUNT(*) FROM transactions WHERE created_at LIKE ? AND status='completed'", todayPattern).Scan(&totalTx)
	db.QueryRow("SELECT COALESCE(SUM(ti.subtotal - p.cost * ti.qty),0) FROM tx_items ti JOIN products p ON ti.product_id=p.id JOIN transactions t ON ti.tx_id=t.tx_id WHERE t.created_at LIKE ? AND t.status='completed'", todayPattern).Scan(&totalProfit)
	threshold := getGlobalLowStockThreshold()
	db.QueryRow("SELECT COUNT(*) FROM products WHERE active=1 AND stock <= (CASE WHEN COALESCE(min_stock,0) > 0 THEN min_stock ELSE ? END)", threshold).Scan(&lowStock)
	db.QueryRow("SELECT COUNT(*) FROM members WHERE active=1").Scan(&memberCount)

	type topProd struct {
		Name     string `json:"name"`
		TotalQty int    `json:"total_qty"`
		TotalRev int    `json:"total_rev"`
	}
	tpRows, tpErr := db.Query("SELECT p.name, SUM(ti.qty), SUM(ti.subtotal) FROM tx_items ti JOIN products p ON ti.product_id=p.id JOIN transactions t ON ti.tx_id=t.tx_id WHERE t.created_at LIKE ? AND t.status='completed' GROUP BY p.name ORDER BY SUM(ti.qty) DESC LIMIT 5", todayPattern)
	var topProducts []topProd
	if tpErr == nil {
		for tpRows.Next() {
			var tp topProd
			tpRows.Scan(&tp.Name, &tp.TotalQty, &tp.TotalRev)
			topProducts = append(topProducts, tp)
		}
		tpRows.Close()
	}
	if topProducts == nil {
		topProducts = []topProd{}
	}

	type recentTx struct {
		TxID       string `json:"tx_id"`
		GrandTotal int    `json:"grand_total"`
		Payment    string `json:"payment"`
		Cashier    string `json:"cashier"`
		CreatedAt  string `json:"created_at"`
	}
	rtRows, rtErr := db.Query("SELECT tx_id,grand_total,payment,cashier,created_at FROM transactions WHERE status='completed' ORDER BY created_at DESC LIMIT 10")
	var recentTxs []recentTx
	if rtErr == nil {
		for rtRows.Next() {
			var rt recentTx
			rtRows.Scan(&rt.TxID, &rt.GrandTotal, &rt.Payment, &rt.Cashier, &rt.CreatedAt)
			rt.CreatedAt = normalizeSyncTimestamp(rt.CreatedAt)
			recentTxs = append(recentTxs, rt)
		}
		rtRows.Close()
	}
	if recentTxs == nil {
		recentTxs = []recentTx{}
	}

	aRows, aErr := db.Query("SELECT id,shift_name,cashier,opening_cash,total_sales FROM shifts WHERE status='open'")
	var activeShifts []Shift
	if aErr == nil {
		for aRows.Next() {
			var s Shift
			aRows.Scan(&s.ID, &s.ShiftName, &s.Cashier, &s.OpeningCash, &s.TotalSales)
			activeShifts = append(activeShifts, s)
		}
		aRows.Close()
	}
	if activeShifts == nil {
		activeShifts = []Shift{}
	}

	jsonResponse(w, map[string]interface{}{
		"total_sales": totalSales, "total_tx": totalTx, "total_profit": totalProfit,
		"low_stock": lowStock, "member_count": memberCount,
		"top_products": topProducts, "recent_tx": recentTxs, "active_shifts": activeShifts,
	}, 200)
}

func handleWSBroadcast(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "POST only"}, 405)
		return
	}
	if !requireAuth(r, "") && !validateDisplayToken(r.Header.Get("X-Display-Token")) {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}
	var msg WSMessage
	if err := decodeJSON(w,r, &msg); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	wsBroadcast(msg)
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

func handleHealth(w http.ResponseWriter, r *http.Request) {
	dbStatus := "ok"
	if db == nil {
		dbStatus = "nil"
	} else if err := db.Ping(); err != nil {
		dbStatus = fmt.Sprintf("error: %v", err)
	}
	jsonResponse(w, map[string]string{
		"status":  "ok",
		"service": "pos-server-go",
		"version": AppVersion,
		"db":      dbStatus,
	}, 200)
}

// === E-Voucher ===
type EVoucherReq struct {
	Type    string `json:"type"`
	Product string `json:"product"`
	Number  string `json:"number"`
	Amount  int    `json:"amount"`
	Cashier string `json:"cashier"`
	ShiftID int    `json:"shift_id"`
}

func handleEVoucher(w http.ResponseWriter, r *http.Request) {
	var req EVoucherReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}
	req.Number = strings.TrimSpace(req.Number)
	if req.Amount <= 0 {
		jsonResponse(w, map[string]string{"error": "Nominal E-Voucher harus lebih besar dari 0"}, 400)
		return
	}
	if req.Number == "" {
		jsonResponse(w, map[string]string{"error": "Nomor tujuan wajib diisi"}, 400)
		return
	}

	shiftID := req.ShiftID
	if shiftID <= 0 {
		var sID int
		err := db.QueryRow("SELECT id FROM shifts WHERE status='open' AND (cashier=? OR cashier IN (SELECT username FROM users WHERE role='admin')) ORDER BY id DESC LIMIT 1", req.Cashier).Scan(&sID)
		if err != nil || sID <= 0 {
			jsonResponse(w, map[string]string{"error": "Shift kasir belum dibuka. Silakan buka shift terlebih dahulu."}, 400)
			return
		}
		shiftID = sID
	} else {
		var sStatus string
		if err := db.QueryRow("SELECT status FROM shifts WHERE id=?", shiftID).Scan(&sStatus); err != nil || sStatus != "open" {
			jsonResponse(w, map[string]string{"error": "Shift kasir tidak aktif atau sudah ditutup."}, 400)
			return
		}
	}

	txID := generateID("EV", 8)
	adminFee := 1500
	var feeStr string
	if err := db.QueryRow("SELECT value FROM settings WHERE key='etrans_admin_fee'").Scan(&feeStr); err == nil {
		if f, err := strconv.Atoi(feeStr); err == nil && f >= 0 {
			adminFee = f
		}
	}
	total := req.Amount + adminFee
	createdAtWIB := now()

	sqlTx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("handleEVoucher begin", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer sqlTx.Rollback()

	if _, err := sqlTx.Exec("INSERT INTO transactions (tx_id,shift_id,total,discount,tax,grand_total,payment,amount_paid,change_amount,customer_name,cashier,notes,created_at,sync_status) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,'pending')",
		txID, nullInt(shiftID), total, 0, 0, total, "CASH", total, 0,
		req.Number, req.Cashier, fmt.Sprintf("E-Voucher %s %s", req.Type, req.Product), createdAtWIB); err != nil {
		logError("handleEVoucher insert tx", err)
		jsonResponse(w, map[string]string{"error": "Gagal simpan transaksi E-Voucher"}, 500)
		return
	}

	desc := fmt.Sprintf("E-Trans %s %s (%s)", req.Type, req.Product, req.Number)
	if _, err := sqlTx.Exec("INSERT INTO tx_items (tx_id,product_id,name,qty,price,discount,subtotal,notes) VALUES (?,?,?,?,?,?,?,?)",
		txID, 0, desc, 1, total, 0, total, fmt.Sprintf("admin_fee:%d", adminFee)); err != nil {
		logError("handleEVoucher insert item", err)
		jsonResponse(w, map[string]string{"error": "Gagal simpan item E-Voucher"}, 500)
		return
	}

	if _, err := sqlTx.Exec("UPDATE shifts SET total_sales=total_sales+?, cash_sales=cash_sales+?, total_tx=total_tx+1, sync_status='pending' WHERE id=?", total, total, shiftID); err != nil {
		logError("handleEVoucher update shift", err)
		jsonResponse(w, map[string]string{"error": "Gagal update shift"}, 500)
		return
	}

	if err := sqlTx.Commit(); err != nil {
		logError("handleEVoucher commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan E-Voucher"}, 500)
		return
	}

	txData := map[string]interface{}{
		"id": txID, "tx_id": txID, "total": total, "grand_total": total,
		"payment": "CASH", "items": []map[string]interface{}{
			{"name": fmt.Sprintf("%s %s", req.Type, req.Product), "qty": 1, "price": req.Amount, "subtotal": req.Amount},
			{"name": "Admin Fee", "qty": 1, "price": adminFee, "subtotal": adminFee},
		},
		"time": nowWIB().Format("15:04:05"), "date": nowWIB().Format("2006-01-02"),
	}
	wsBroadcast(WSMessage{Type: "new_transaction", Data: txData})
	go TriggerSync()
	jsonResponse(w, txData, 200)
}

func handleGetEVouchers(w http.ResponseWriter, r *http.Request) {
	vouchers := []map[string]interface{}{
		{"type": "pulsa", "product": "Telkomsel 5K", "amount": 5000, "category": "Pulsa"},
		{"type": "pulsa", "product": "Telkomsel 10K", "amount": 10000, "category": "Pulsa"},
		{"type": "pulsa", "product": "Telkomsel 25K", "amount": 25000, "category": "Pulsa"},
		{"type": "pulsa", "product": "Indosat 5K", "amount": 5000, "category": "Pulsa"},
		{"type": "pulsa", "product": "Indosat 10K", "amount": 10000, "category": "Pulsa"},
		{"type": "pulsa", "product": "XL 5K", "amount": 5000, "category": "Pulsa"},
		{"type": "pulsa", "product": "XL 10K", "amount": 10000, "category": "Pulsa"},
		{"type": "data", "product": "Telkomsel 1GB", "amount": 15000, "category": "Data"},
		{"type": "data", "product": "Telkomsel 3GB", "amount": 35000, "category": "Data"},
		{"type": "data", "product": "Indosat 1GB", "amount": 10000, "category": "Data"},
		{"type": "data", "product": "XL 1GB", "amount": 12000, "category": "Data"},
		{"type": "pln", "product": "Token 20K", "amount": 20000, "category": "PLN"},
		{"type": "pln", "product": "Token 50K", "amount": 50000, "category": "PLN"},
		{"type": "pln", "product": "Token 100K", "amount": 100000, "category": "PLN"},
		{"type": "pln", "product": "Token 200K", "amount": 200000, "category": "PLN"},
	}
	jsonResponse(w, vouchers, 200)
}

// === E-Trans Reports & Analytics ===
type ETransItemReport struct {
	ID           int64  `json:"id"`
	TxID         string `json:"tx_id"`
	CreatedAt    string `json:"created_at"`
	Payment      string `json:"payment"`
	Cashier      string `json:"cashier"`
	CustomerName string `json:"customer_name"`
	RawName      string `json:"raw_name"`
	Product      string `json:"product"`
	TargetNumber string `json:"target_number"`
	Category     string `json:"category"` // PULSA, PLN, EMONEY, LAINNYA
	Qty          int    `json:"qty"`
	Nominal      int    `json:"nominal"`
	AdminFee     int    `json:"admin_fee"`
	Total        int    `json:"total"`
}

type ETransCategoryStat struct {
	Count int `json:"count"`
	GMV   int `json:"gmv"`
	Fee   int `json:"fee"`
}

type ETransSummaryReport struct {
	TotalTx           int                           `json:"total_tx"`
	TotalGMV          int                           `json:"total_gmv"`
	TotalAdminFee     int                           `json:"total_admin_fee"`
	TotalNominal      int                           `json:"total_nominal"`
	PopularCategory   string                        `json:"popular_category"`
	CategoryBreakdown map[string]ETransCategoryStat `json:"category_breakdown"`
	Cashiers          []string                      `json:"cashiers"`
	Items             []ETransItemReport            `json:"items"`
}

func handleGetETransReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}

	reqCat := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("category")))
	reqCashier := strings.TrimSpace(r.URL.Query().Get("cashier"))
	reqQ := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	adminFeePerTx := 1500
	var feeStr string
	if err := db.QueryRow("SELECT value FROM settings WHERE key='etrans_admin_fee'").Scan(&feeStr); err == nil {
		if f, err := strconv.Atoi(feeStr); err == nil && f >= 0 {
			adminFeePerTx = f
		}
	}

	var conds []string
	var args []interface{}

	conds = append(conds, "t.status = 'completed'")
	conds = append(conds, "(ti.name LIKE 'E-Trans%' OR ti.name LIKE 'E-Voucher%' OR t.notes LIKE 'E-Voucher%' OR t.tx_id LIKE 'EV%')")

	if startDate := r.URL.Query().Get("start_date"); startDate != "" {
		conds = append(conds, "t.created_at >= ?")
		args = append(args, startDate+" 00:00:00")
	}
	if endDate := r.URL.Query().Get("end_date"); endDate != "" {
		conds = append(conds, "t.created_at <= ?")
		args = append(args, endDate+" 23:59:59")
	}
	if date := r.URL.Query().Get("date"); date != "" {
		conds = append(conds, "t.created_at LIKE ?")
		args = append(args, date+"%")
	}
	if month := r.URL.Query().Get("month"); month != "" {
		conds = append(conds, "t.created_at LIKE ?")
		args = append(args, month+"%")
	}
	if reqCashier != "" && reqCashier != "all" {
		conds = append(conds, "t.cashier = ?")
		args = append(args, reqCashier)
	}

	query := `
		SELECT ti.id, ti.tx_id, ti.name, ti.qty, ti.price, ti.subtotal, COALESCE(ti.notes, ''), t.payment, t.cashier, t.customer_name, t.created_at
		FROM tx_items ti
		JOIN transactions t ON ti.tx_id = t.tx_id
		WHERE ` + strings.Join(conds, " AND ") + `
		ORDER BY t.created_at DESC`

	rows, err := db.Query(query, args...)
	if err != nil {
		logError("handleGetETransReport", err)
		jsonResponse(w, ETransSummaryReport{
			CategoryBreakdown: map[string]ETransCategoryStat{},
			Cashiers:          []string{},
			Items:             []ETransItemReport{},
		}, 200)
		return
	}
	defer rows.Close()

	reTarget := regexp.MustCompile(`\(([^)]+)\)`)

	var items []ETransItemReport
	cashierSet := make(map[string]bool)
	categoryBreakdown := map[string]ETransCategoryStat{
		"PULSA":   {Count: 0, GMV: 0, Fee: 0},
		"PLN":     {Count: 0, GMV: 0, Fee: 0},
		"EMONEY":  {Count: 0, GMV: 0, Fee: 0},
		"LAINNYA": {Count: 0, GMV: 0, Fee: 0},
	}

	totalGMV := 0
	totalAdminFee := 0
	totalNominal := 0

	for rows.Next() {
		var it ETransItemReport
		var rawName, itemNotes, payment, cashier, custName, createdAt string
		var id int64
		var qty, price, subtotal int

		if err := rows.Scan(&id, &it.TxID, &rawName, &qty, &price, &subtotal, &itemNotes, &payment, &cashier, &custName, &createdAt); err != nil {
			continue
		}

		it.ID = id
		it.RawName = rawName
		it.Qty = qty
		it.Total = subtotal
		it.Payment = payment
		it.Cashier = cashier
		it.CustomerName = custName
		it.CreatedAt = normalizeSyncTimestamp(createdAt)
		if cashier != "" {
			cashierSet[cashier] = true
		}

		// Extract target number & product
		targetNum := "-"
		prodName := rawName
		if m := reTarget.FindStringSubmatch(rawName); len(m) > 1 {
			targetNum = strings.TrimSpace(m[1])
			prodName = strings.TrimSpace(strings.Replace(rawName, m[0], "", 1))
		} else if custName != "" && custName != "Umum" && custName != "-" {
			targetNum = custName
		}
		it.TargetNumber = targetNum

		prodName = strings.TrimPrefix(prodName, "E-Trans ")
		prodName = strings.TrimPrefix(prodName, "E-Voucher ")
		prodName = strings.TrimSpace(prodName)
		it.Product = prodName

		// Classify category
		pLower := strings.ToLower(rawName)
		cat := "LAINNYA"
		if strings.Contains(pLower, "pln") || strings.Contains(pLower, "listrik") || strings.Contains(pLower, "token") {
			cat = "PLN"
		} else if strings.Contains(pLower, "dana") || strings.Contains(pLower, "gopay") || strings.Contains(pLower, "ovo") || strings.Contains(pLower, "shopee") || strings.Contains(pLower, "emoney") || strings.Contains(pLower, "e-money") || strings.Contains(pLower, "dompet") {
			cat = "EMONEY"
		} else if strings.Contains(pLower, "telkomsel") || strings.Contains(pLower, "indosat") || strings.Contains(pLower, "xl") || strings.Contains(pLower, "tri") || strings.Contains(pLower, "axis") || strings.Contains(pLower, "smartfren") || strings.Contains(pLower, "pulsa") || strings.Contains(pLower, "data") || strings.Contains(pLower, "paket") {
			cat = "PULSA"
		}
		it.Category = cat

		// Filter Category if specified
		if reqCat != "" && reqCat != "ALL" && cat != reqCat {
			continue
		}

		// Filter search query if specified
		if reqQ != "" {
			matchQ := strings.Contains(strings.ToLower(it.TargetNumber), reqQ) ||
				strings.Contains(strings.ToLower(it.TxID), reqQ) ||
				strings.Contains(strings.ToLower(it.Product), reqQ) ||
				strings.Contains(strings.ToLower(it.Cashier), reqQ)
			if !matchQ {
				continue
			}
		}

		// Calculate admin fee & nominal (prefer persisted per-item fee over current setting)
		itemAdminUnit := adminFeePerTx
		if idx := strings.Index(itemNotes, "admin_fee:"); idx != -1 {
			feePart := itemNotes[idx+len("admin_fee:"):]
			if sp := strings.IndexAny(feePart, " ,;|"); sp != -1 {
				feePart = feePart[:sp]
			}
			if parsed, pErr := strconv.Atoi(strings.TrimSpace(feePart)); pErr == nil && parsed >= 0 {
				itemAdminUnit = parsed
			}
		}
		itemFee := itemAdminUnit * qty
		itemNominal := subtotal - itemFee
		if itemNominal < 0 {
			itemNominal = subtotal
			itemFee = 0
		}
		it.AdminFee = itemFee
		it.Nominal = itemNominal

		// Aggregations
		totalGMV += subtotal
		totalAdminFee += itemFee
		totalNominal += itemNominal

		cStat := categoryBreakdown[cat]
		cStat.Count += qty
		cStat.GMV += subtotal
		cStat.Fee += itemFee
		categoryBreakdown[cat] = cStat

		items = append(items, it)
	}

	if items == nil {
		items = []ETransItemReport{}
	}

	popCat := "-"
	maxCount := 0
	catLabels := map[string]string{
		"PULSA":   "Pulsa & Paket Data",
		"PLN":     "Token Listrik PLN",
		"EMONEY":  "Dompet Digital (E-Money)",
		"LAINNYA": "Lainnya",
	}
	for catK, cStat := range categoryBreakdown {
		if cStat.Count > maxCount {
			maxCount = cStat.Count
			popCat = catLabels[catK]
		}
	}

	var cashierList []string
	for c := range cashierSet {
		cashierList = append(cashierList, c)
	}
	sort.Strings(cashierList)

	resp := ETransSummaryReport{
		TotalTx:           len(items),
		TotalGMV:          totalGMV,
		TotalAdminFee:     totalAdminFee,
		TotalNominal:      totalNominal,
		PopularCategory:   popCat,
		CategoryBreakdown: categoryBreakdown,
		Cashiers:          cashierList,
		Items:             items,
	}

	jsonResponse(w, resp, 200)
}

// === Receipt ===
func handleReceipt(w http.ResponseWriter, r *http.Request) {
	cleanPath := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 3 {
		jsonResponse(w, map[string]string{"error": "ID Transaksi tidak valid"}, 400)
		return
	}
	txID := parts[len(parts)-1]

	var t Transaction
	err := db.QueryRow("SELECT tx_id,total,discount,tax,grand_total,payment,amount_paid,change_amount,customer_name,cashier,created_at FROM transactions WHERE tx_id=?", txID).
		Scan(&t.TxID, &t.Total, &t.Discount, &t.Tax, &t.GrandTotal, &t.Payment, &t.AmountPaid, &t.ChangeAmt, &t.Customer, &t.Cashier, &t.CreatedAt)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Transaksi tidak ditemukan"}, 404)
		return
	}
	t.CreatedAt = normalizeSyncTimestamp(t.CreatedAt)

	rows, err := db.Query("SELECT name,qty,price,discount,subtotal FROM tx_items WHERE tx_id=?", txID)
	var items []TxItem
	if err == nil {
		for rows.Next() {
			var it TxItem
			rows.Scan(&it.Name, &it.Qty, &it.Price, &it.Discount, &it.Subtotal)
			items = append(items, it)
		}
		rows.Close()
	}
	if items == nil {
		items = []TxItem{}
	}

	storeName := "BMart"
	storeAddr := ""
	storePhone := ""
	receiptLogo := ""
	receiptFooter := "Terima kasih atas kunjungan Anda\nBarakallahu fiikum."
	db.QueryRow("SELECT value FROM settings WHERE key='store_name'").Scan(&storeName)
	db.QueryRow("SELECT value FROM settings WHERE key='store_address'").Scan(&storeAddr)
	db.QueryRow("SELECT value FROM settings WHERE key='store_phone'").Scan(&storePhone)
	db.QueryRow("SELECT value FROM settings WHERE key='receipt_logo_data'").Scan(&receiptLogo)
	db.QueryRow("SELECT value FROM settings WHERE key='receipt_footer'").Scan(&receiptFooter)
	if receiptLogo == "none" {
		receiptLogo = ""
	} else if receiptLogo == "" {
		receiptLogo = "/logo-bmart-thermal.png"
	}

	receipt := map[string]interface{}{
		"store_name": storeName, "address": storeAddr, "store_phone": storePhone,
		"logo_url": receiptLogo,
		"tx_id": t.TxID, "date": t.CreatedAt, "cashier": t.Cashier,
		"customer_name": t.Customer,
		"items": items, "subtotal": t.Total, "discount": t.Discount,
		"tax": t.Tax, "total": t.GrandTotal, "payment": t.Payment,
		"amount_paid": t.AmountPaid, "change": t.ChangeAmt,
		"footer": receiptFooter,
	}
	jsonResponse(w, receipt, 200)
}

// === Quick Access ===
func handleQuickAccess(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query(`
		SELECT p.id, p.name, p.price, p.promo_price, p.promo_active, p.stock, p.category,
			COALESCE(SUM(ti.qty),0) as total_sold
		FROM products p LEFT JOIN tx_items ti ON p.id = ti.product_id
		WHERE p.active=1 AND p.stock>0
		GROUP BY p.id ORDER BY total_sold DESC LIMIT 12
	`)
	if err != nil {
		logError("handleQuickAccess", err)
		jsonResponse(w, []map[string]interface{}{}, 200)
		return
	}
	defer rows.Close()
	var products []map[string]interface{}
	for rows.Next() {
		var id, price, promoPrice, promoActive, stock, totalSold int
		var name, category string
		rows.Scan(&id, &name, &price, &promoPrice, &promoActive, &stock, &category, &totalSold)
		effective := price
		if promoActive == 1 && promoPrice > 0 {
			effective = promoPrice
		}
		products = append(products, map[string]interface{}{
			"id": id, "name": name, "price": price, "effective_price": effective,
			"stock": stock, "category": category, "total_sold": totalSold,
		})
	}
	if products == nil {
		products = []map[string]interface{}{}
	}
	jsonResponse(w, products, 200)
}

// === Daily / Period Report ===
func handleDailyReport(w http.ResponseWriter, r *http.Request) {
	startDate := r.URL.Query().Get("start_date")
	endDate := r.URL.Query().Get("end_date")
	date := r.URL.Query().Get("date")
	month := r.URL.Query().Get("month")
	if month != "" && date == "" {
		date = month
	}

	var dateCond string
	var dateCondT string
	var args []interface{}
	isRange := false
	labelDate := date

	if startDate != "" && endDate != "" {
		isRange = (startDate != endDate)
		dateCond = "DATE(created_at) >= ? AND DATE(created_at) <= ?"
		dateCondT = "DATE(t.created_at) >= ? AND DATE(t.created_at) <= ?"
		args = []interface{}{startDate, endDate}
		labelDate = startDate + " s/d " + endDate
	} else if date != "" && len(date) == 7 { // Format: YYYY-MM
		isRange = true
		dateCond = "created_at LIKE ?"
		dateCondT = "t.created_at LIKE ?"
		args = []interface{}{date + "%"}
		labelDate = date
	} else {
		if date == "" {
			date = nowWIB().Format("2006-01-02")
		}
		dateCond = "created_at LIKE ?"
		dateCondT = "t.created_at LIKE ?"
		args = []interface{}{date + "%"}
		labelDate = date
	}

	var totalSales, totalTx, cashSales, qrisSales, tfSales, totalProfit, totalDiscount, totalTax, totalInfaq int
	db.QueryRow("SELECT COALESCE(SUM(grand_total),0), COUNT(*) FROM transactions WHERE "+dateCond+" AND status='completed'", args...).Scan(&totalSales, &totalTx)
	db.QueryRow("SELECT COALESCE(SUM(grand_total),0) FROM transactions WHERE "+dateCond+" AND payment='CASH' AND status='completed'", args...).Scan(&cashSales)
	db.QueryRow("SELECT COALESCE(SUM(grand_total),0) FROM transactions WHERE "+dateCond+" AND payment='QRIS' AND status='completed'", args...).Scan(&qrisSales)
	db.QueryRow("SELECT COALESCE(SUM(grand_total),0) FROM transactions WHERE "+dateCond+" AND payment='TRANSFER' AND status='completed'", args...).Scan(&tfSales)
	db.QueryRow("SELECT COALESCE(SUM(ti.subtotal - p.cost * ti.qty),0) FROM tx_items ti JOIN products p ON ti.product_id=p.id JOIN transactions t ON ti.tx_id=t.tx_id WHERE "+dateCondT+" AND t.status='completed'", args...).Scan(&totalProfit)
	db.QueryRow("SELECT COALESCE(SUM(discount),0) FROM transactions WHERE "+dateCond+" AND status='completed'", args...).Scan(&totalDiscount)
	db.QueryRow("SELECT COALESCE(SUM(tax),0) FROM transactions WHERE "+dateCond+" AND status='completed'", args...).Scan(&totalTax)
	db.QueryRow("SELECT COALESCE(SUM(ti.subtotal),0) FROM tx_items ti JOIN transactions t ON ti.tx_id=t.tx_id WHERE "+dateCondT+" AND t.status='completed' AND (ti.name='Infaq Kas Masjid' OR ti.notes='Infaq Kas Masjid')", args...).Scan(&totalInfaq)

	type itemReport struct {
		Name    string `json:"name"`
		Qty     int    `json:"qty"`
		Revenue int    `json:"revenue"`
	}
	irRows, irErr := db.Query("SELECT p.name, SUM(ti.qty), SUM(ti.subtotal) FROM tx_items ti JOIN products p ON ti.product_id=p.id JOIN transactions t ON ti.tx_id=t.tx_id WHERE "+dateCondT+" AND t.status='completed' GROUP BY p.name ORDER BY SUM(ti.qty) DESC LIMIT 10", args...)
	var topItems []itemReport
	if irErr == nil {
		for irRows.Next() {
			var ir itemReport
			irRows.Scan(&ir.Name, &ir.Qty, &ir.Revenue)
			topItems = append(topItems, ir)
		}
		irRows.Close()
	}
	if topItems == nil {
		topItems = []itemReport{}
	}

	type hourlyReport struct {
		Hour    string `json:"hour"`
		TxCount int    `json:"tx_count"`
		Sales   int    `json:"sales"`
	}
	var hrQuery string
	if isRange {
		hrQuery = "SELECT DATE(created_at), COUNT(*), SUM(grand_total) FROM transactions WHERE " + dateCond + " AND status='completed' GROUP BY DATE(created_at) ORDER BY DATE(created_at)"
	} else {
		hrQuery = "SELECT strftime('%H:00', created_at), COUNT(*), SUM(grand_total) FROM transactions WHERE " + dateCond + " AND status='completed' GROUP BY strftime('%H:00', created_at) ORDER BY strftime('%H:00', created_at)"
	}

	hrRows, hrErr := db.Query(hrQuery, args...)
	var hourly []hourlyReport
	if hrErr == nil {
		for hrRows.Next() {
			var hr hourlyReport
			hrRows.Scan(&hr.Hour, &hr.TxCount, &hr.Sales)
			hourly = append(hourly, hr)
		}
		hrRows.Close()
	}
	if hourly == nil {
		hourly = []hourlyReport{}
	}

	type lowStockItem struct {
		Name  string `json:"name"`
		Stock int    `json:"stock"`
	}
	threshold := getGlobalLowStockThreshold()
	lsRows, lsErr := db.Query("SELECT name, stock FROM products WHERE active=1 AND stock <= (CASE WHEN COALESCE(min_stock,0) > 0 THEN min_stock ELSE ? END) ORDER BY stock ASC", threshold)
	var lowStock []lowStockItem
	if lsErr == nil {
		for lsRows.Next() {
			var ls lowStockItem
			lsRows.Scan(&ls.Name, &ls.Stock)
			lowStock = append(lowStock, ls)
		}
		lsRows.Close()
	}
	if lowStock == nil {
		lowStock = []lowStockItem{}
	}

	jsonResponse(w, map[string]interface{}{
		"date": labelDate, "is_range": isRange, "start_date": startDate, "end_date": endDate,
		"total_sales": totalSales, "total_tx": totalTx,
		"cash_sales": cashSales, "qris_sales": qrisSales, "tf_sales": tfSales,
		"total_profit": totalProfit, "total_discount": totalDiscount, "total_tax": totalTax, "total_infaq": totalInfaq,
		"top_items": topItems, "hourly": hourly, "low_stock": lowStock,
	}, 200)
}

// === Stock Report ===
func handleStockReport(w http.ResponseWriter, r *http.Request) {
	rows, err := db.Query("SELECT id,sku,COALESCE(planogram,''),name,category,stock,cost,price,unit,barcode FROM products WHERE active=1 ORDER BY category, name")
	if err != nil {
		logError("handleStockReport", err)
		jsonResponse(w, []Product{}, 200)
		return
	}
	defer rows.Close()
	var products []Product
	for rows.Next() {
		var p Product
		rows.Scan(&p.ID, &p.SKU, &p.Planogram, &p.Name, &p.Category, &p.Stock, &p.Cost, &p.Price, &p.Unit, &p.Barcode)
		products = append(products, p)
	}
	if products == nil {
		products = []Product{}
	}
	jsonResponse(w, products, 200)
}

// === CSV Export: Shift Reports ===
func handleExportShiftsCSV(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	startDate := strings.TrimSpace(r.URL.Query().Get("start_date"))
	endDate := strings.TrimSpace(r.URL.Query().Get("end_date"))
	cashier := strings.TrimSpace(r.URL.Query().Get("cashier"))

	query := `SELECT s.id, s.shift_name, s.cashier, COALESCE(u.display_name, s.cashier), 
		s.opened_at, COALESCE(s.closed_at, ''), COALESCE(s.opening_cash, 0), COALESCE(s.closing_cash, 0), 
		COALESCE(s.expected_cash, 0), 
		CASE 
			WHEN s.status = 'open' THEN COALESCE((SELECT SUM(grand_total) FROM transactions WHERE shift_id=s.id AND payment='CASH' AND status='completed'), 0)
			ELSE COALESCE(s.cash_sales, 0)
		END,
		CASE 
			WHEN s.status = 'open' THEN COALESCE((SELECT SUM(amount) FROM cash_log WHERE shift_id=s.id AND type='cash_in'), 0)
			ELSE COALESCE(s.cash_in, 0)
		END,
		CASE 
			WHEN s.status = 'open' THEN COALESCE((SELECT SUM(amount) FROM cash_log WHERE shift_id=s.id AND (type='cash_drop' OR type='cash_out')), 0)
			ELSE COALESCE(s.cash_out, 0)
		END,
		COALESCE(s.cash_discrepancy, 0), COALESCE(s.total_sales, 0), COALESCE(s.total_tx, 0), s.status 
		FROM shifts s 
		LEFT JOIN users u ON s.cashier = u.username 
		WHERE 1=1`
	var args []interface{}

	if status != "" && status != "all" {
		query += " AND s.status = ?"
		args = append(args, status)
	}
	if startDate != "" {
		query += " AND s.opened_at >= ?"
		args = append(args, startDate)
	}
	if endDate != "" {
		if len(endDate) == 10 {
			endDate += " 23:59:59"
		}
		query += " AND s.opened_at <= ?"
		args = append(args, endDate)
	}
	if cashier != "" && cashier != "all" {
		query += " AND s.cashier = ?"
		args = append(args, cashier)
	}
	query += " ORDER BY s.opened_at DESC"

	rows, err := db.Query(query, args...)
	if err != nil {
		logError("handleExportShiftsCSV", err)
		http.Error(w, "Gagal mengambil data shift", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	filename := fmt.Sprintf("laporan_shift_%s.csv", nowWIB().Format("2006-01-02"))
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))

	// UTF-8 BOM for Excel compatibility
	w.Write([]byte{0xEF, 0xBB, 0xBF})

	writer := csv.NewWriter(w)
	defer writer.Flush()

	header := []string{
		"ID Shift",
		"Nama Shift",
		"Username Kasir",
		"Nama Kasir",
		"Waktu Buka",
		"Waktu Tutup",
		"Modal Awal (Rp)",
		"Penjualan Tunai (Rp)",
		"Penjualan Non-Tunai (Rp)",
		"Total Penjualan (Rp)",
		"Total Transaksi",
		"Kas Keluar (Rp)",
		"Kas Diharapkan (Rp)",
		"Kas Akhir Kasir (Rp)",
		"Selisih Kas (Rp)",
		"Status",
	}
	if err := writer.Write(header); err != nil {
		logError("handleExportShiftsCSV write header", err)
		return
	}

	for rows.Next() {
		var id, openingCash, closingCash, expectedCash, cashSales, cashIn, cashOut, discrepancy, totalSales, totalTx int
		var shiftName, cashierUser, cashierName, openedAt, closedAt, shiftStatus string

		if err := rows.Scan(&id, &shiftName, &cashierUser, &cashierName, &openedAt, &closedAt,
			&openingCash, &closingCash, &expectedCash, &cashSales, &cashIn, &cashOut, &discrepancy,
			&totalSales, &totalTx, &shiftStatus); err != nil {
			continue
		}

		if shiftStatus == "open" {
			expectedCash = openingCash + cashSales + cashIn - cashOut
		}

		nonCashSales := totalSales - cashSales
		if nonCashSales < 0 {
			nonCashSales = 0
		}

		record := []string{
			strconv.Itoa(id),
			shiftName,
			cashierUser,
			cashierName,
			openedAt,
			closedAt,
			strconv.Itoa(openingCash),
			strconv.Itoa(cashSales),
			strconv.Itoa(nonCashSales),
			strconv.Itoa(totalSales),
			strconv.Itoa(totalTx),
			strconv.Itoa(cashOut),
			strconv.Itoa(expectedCash),
			strconv.Itoa(closingCash),
			strconv.Itoa(discrepancy),
			shiftStatus,
		}
		_ = writer.Write(record)
	}
}

// === CSV Export: Inventory / Stock Reports ===
func handleExportInventoryCSV(w http.ResponseWriter, r *http.Request) {
	category := strings.TrimSpace(r.URL.Query().Get("category"))
	lowStockOnly := r.URL.Query().Get("low_stock") == "1" || strings.ToLower(r.URL.Query().Get("low_stock")) == "true"
	activeFilter := strings.TrimSpace(r.URL.Query().Get("active"))

	globalThreshold := getGlobalLowStockThreshold()

	query := `SELECT id, COALESCE(planogram, ''), COALESCE(barcode, ''), name, COALESCE(category, 'Umum'), 
		COALESCE(unit, 'pcs'), COALESCE(cost, 0), price, stock, 
		COALESCE(reserved_stock, 0), COALESCE(min_stock, 0), 
		COALESCE(promo_active, 0), COALESCE(promo_price, 0), active 
		FROM products 
		WHERE 1=1`
	var args []interface{}

	if activeFilter == "" || activeFilter == "1" {
		query += " AND active = 1"
	} else if activeFilter == "0" {
		query += " AND active = 0"
	}

	if category != "" && category != "all" {
		query += " AND category = ?"
		args = append(args, category)
	}

	if lowStockOnly {
		query += " AND stock <= (CASE WHEN COALESCE(min_stock, 0) > 0 THEN min_stock ELSE ? END)"
		args = append(args, globalThreshold)
	}

	query += " ORDER BY category ASC, name ASC"

	rows, err := db.Query(query, args...)
	if err != nil {
		logError("handleExportInventoryCSV", err)
		http.Error(w, "Gagal mengambil data inventori", http.StatusInternalServerError)
		return
	}
	defer rows.Close()

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	filename := fmt.Sprintf("laporan_inventori_%s.csv", nowWIB().Format("2006-01-02"))
	if lowStockOnly {
		filename = fmt.Sprintf("laporan_stok_menipis_%s.csv", nowWIB().Format("2006-01-02"))
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))

	// UTF-8 BOM for Excel compatibility
	w.Write([]byte{0xEF, 0xBB, 0xBF})

	writer := csv.NewWriter(w)
	defer writer.Flush()

	header := []string{
		"ID",
		"Planogram",
		"Barcode",
		"Nama Produk",
		"Kategori",
		"Satuan",
		"Harga Modal (Rp)",
		"Harga Jual (Rp)",
		"Stok Fisik",
		"Reserved Stok",
		"Stok Online",
		"Min Stok",
		"Status Stok",
		"Total Nilai Modal (Rp)",
		"Total Nilai Jual (Rp)",
		"Promo Aktif",
		"Harga Promo (Rp)",
		"Status Produk",
	}
	if err := writer.Write(header); err != nil {
		logError("handleExportInventoryCSV write header", err)
		return
	}

	for rows.Next() {
		var id, cost, price, stock, reservedStock, minStock, promoActive, promoPrice, active int
		var planogram, barcode, name, cat, unit string

		if err := rows.Scan(&id, &planogram, &barcode, &name, &cat, &unit, &cost, &price,
			&stock, &reservedStock, &minStock, &promoActive, &promoPrice, &active); err != nil {
			continue
		}

		onlineStock := stock - reservedStock - minStock
		if onlineStock < 0 {
			onlineStock = 0
		}

		effThreshold := minStock
		if effThreshold <= 0 {
			effThreshold = globalThreshold
		}

		stockStatus := "Normal"
		if stock <= 0 {
			stockStatus = "Habis"
		} else if stock <= effThreshold {
			stockStatus = "Menipis"
		}

		statusPromo := "Tidak"
		if promoActive == 1 {
			statusPromo = "Aktif"
		}

		statusProduk := "Aktif"
		if active == 0 {
			statusProduk = "Nonaktif"
		}

		totalCost := stock * cost
		totalPrice := stock * price

		record := []string{
			strconv.Itoa(id),
			planogram,
			barcode,
			name,
			cat,
			unit,
			strconv.Itoa(cost),
			strconv.Itoa(price),
			strconv.Itoa(stock),
			strconv.Itoa(reservedStock),
			strconv.Itoa(onlineStock),
			strconv.Itoa(minStock),
			stockStatus,
			strconv.Itoa(totalCost),
			strconv.Itoa(totalPrice),
			statusPromo,
			strconv.Itoa(promoPrice),
			statusProduk,
		}
		_ = writer.Write(record)
	}
}

// === Sales Trend ===
func handleSalesTrend(w http.ResponseWriter, r *http.Request) {
	type TrendPoint struct {
		Date    string `json:"date"`
		Sales   int    `json:"sales"`
		TxCount int    `json:"tx_count"`
	}

	trendMap := make(map[string]*TrendPoint)
	var dates []string
	now := nowWIB()
	for i := 6; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format("2006-01-02")
		dates = append(dates, d)
		trendMap[d] = &TrendPoint{Date: d, Sales: 0, TxCount: 0}
	}

	cutoffDate := now.AddDate(0, 0, -7).Format("2006-01-02")
	rows, err := db.Query(`
		SELECT DATE(created_at) as date, SUM(grand_total) as total, COUNT(*) as tx_count
		FROM transactions WHERE status='completed' AND created_at >= ?
		GROUP BY DATE(created_at) ORDER BY date
	`, cutoffDate)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var d string
			var s, c int
			rows.Scan(&d, &s, &c)
			if tp, exists := trendMap[d]; exists {
				tp.Sales = s
				tp.TxCount = c
			}
		}
	} else {
		logError("handleSalesTrend", err)
	}

	var trend []TrendPoint
	for _, d := range dates {
		trend = append(trend, *trendMap[d])
	}
	jsonResponse(w, trend, 200)
}

// === Payment Breakdown ===
func handlePaymentBreakdown(w http.ResponseWriter, r *http.Request) {
	today := nowWIB().Format("2006-01-02") + "%"
	type PayMethod struct {
		Method string `json:"method"`
		Count  int    `json:"count"`
		Total  int    `json:"total"`
	}
	rows, err := db.Query("SELECT payment, COUNT(*), SUM(grand_total) FROM transactions WHERE created_at LIKE ? AND status='completed' GROUP BY payment", today)
	if err != nil {
		logError("handlePaymentBreakdown", err)
		jsonResponse(w, []PayMethod{}, 200)
		return
	}
	defer rows.Close()
	var breakdown []PayMethod
	for rows.Next() {
		var pm PayMethod
		rows.Scan(&pm.Method, &pm.Count, &pm.Total)
		breakdown = append(breakdown, pm)
	}
	if breakdown == nil {
		breakdown = []PayMethod{}
	}
	jsonResponse(w, breakdown, 200)
}

// === Low Stock Alerts ===
func handleLowStock(w http.ResponseWriter, r *http.Request) {
	threshold := getGlobalLowStockThreshold()
	rows, err := db.Query(`SELECT id, sku, name, stock, category, COALESCE(min_stock, 0)
		FROM products 
		WHERE active = 1 AND stock <= (CASE WHEN COALESCE(min_stock, 0) > 0 THEN min_stock ELSE ? END) 
		ORDER BY stock ASC`, threshold)
	if err != nil {
		logError("handleLowStock", err)
		jsonResponse(w, []map[string]interface{}{}, 200)
		return
	}
	defer rows.Close()
	var products []map[string]interface{}
	for rows.Next() {
		var id, stock, minStock int
		var sku, name, category string
		if err := rows.Scan(&id, &sku, &name, &stock, &category, &minStock); err == nil {
			effThreshold := minStock
			if effThreshold <= 0 {
				effThreshold = threshold
			}
			products = append(products, map[string]interface{}{
				"id":        id,
				"sku":       sku,
				"name":      name,
				"stock":     stock,
				"category":  category,
				"min_stock": minStock,
				"threshold": effThreshold,
			})
		}
	}
	if products == nil {
		products = []map[string]interface{}{}
	}
	jsonResponse(w, products, 200)
}

func getActiveDBPath() string {
	dir := getDataDir()
	ymb := filepath.Join(dir, "ymb-mart.db")
	if _, err := os.Stat(ymb); err == nil {
		return ymb
	}
	replica := filepath.Join(dir, "pos_replica.db")
	if _, err := os.Stat(replica); err == nil {
		return replica
	}
	pos := filepath.Join(dir, "pos.db")
	if _, err := os.Stat(pos); err == nil {
		return pos
	}
	return ymb
}

// === Backup / Restore ===
func handleBackup(w http.ResponseWriter, r *http.Request) {
	filename := fmt.Sprintf("pos_backup_%s.db", time.Now().Format("20060102_150405"))

	// 1. If physical local database file exists on disk (offline/local PC mode), take a consistent snapshot
	dbPath := getActiveDBPath()
	if os.Getenv("VERCEL") != "1" {
		if fi, err := os.Stat(dbPath); err == nil && fi.Size() > 0 && db != nil {
			tmpSnap := filepath.Join(os.TempDir(), fmt.Sprintf("pos_snap_%d.db", time.Now().UnixNano()))
			defer os.Remove(tmpSnap)

			checkoutMu.Lock()
			_, vErr := db.Exec("VACUUM INTO ?", tmpSnap)
			if vErr != nil {
				_, _ = db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
			}
			checkoutMu.Unlock()

			w.Header().Set("Content-Disposition", "attachment; filename="+filename)
			w.Header().Set("Content-Type", "application/octet-stream")
			if vErr == nil {
				http.ServeFile(w, r, tmpSnap)
			} else {
				http.ServeFile(w, r, dbPath)
			}
			return
		}
	}

	// 2. In serverless cloud environment (Vercel with Turso Cloud, no local file on disk),
	// export the active database into a portable SQLite .db file.
	if db == nil {
		http.Error(w, "Database tidak terhubung", http.StatusInternalServerError)
		return
	}

	tmpFile := filepath.Join(os.TempDir(), fmt.Sprintf("pos_backup_%d.db", time.Now().UnixNano()))
	defer os.Remove(tmpFile)

	destDB, err := sql.Open("sqlite", tmpFile)
	if err != nil {
		logError("handleBackup open temp db", err)
		http.Error(w, "Gagal membuat file backup", http.StatusInternalServerError)
		return
	}
	defer destDB.Close()

	_, _ = destDB.Exec("PRAGMA foreign_keys = OFF")

	// Query schema objects from active database (tables & indices)
	rows, err := db.Query("SELECT type, name, sql FROM sqlite_master WHERE type IN ('table', 'index') AND name NOT LIKE 'sqlite_%' AND sql IS NOT NULL ORDER BY CASE WHEN type='table' THEN 1 ELSE 2 END")
	if err != nil {
		logError("handleBackup query sqlite_master", err)
		http.Error(w, "Gagal membaca skema database", http.StatusInternalServerError)
		return
	}

	type SchemaItem struct {
		Type string
		Name string
		SQL  string
	}
	var items []SchemaItem
	for rows.Next() {
		var it SchemaItem
		if err := rows.Scan(&it.Type, &it.Name, &it.SQL); err == nil {
			items = append(items, it)
		}
	}
	rows.Close()

	// Create tables
	for _, it := range items {
		if it.Type == "table" {
			if _, err := destDB.Exec(it.SQL); err != nil {
				logError("handleBackup create table "+it.Name, err)
			}
		}
	}

	// Copy data table by table (single-pass SELECT * per table)
	for _, it := range items {
		if it.Type != "table" {
			continue
		}
		table := it.Name
		tRows, err := db.Query(fmt.Sprintf("SELECT * FROM %s", table))
		if err != nil {
			continue
		}
		cols, err := tRows.Columns()
		if err != nil || len(cols) == 0 {
			tRows.Close()
			continue
		}

		placeholders := make([]string, len(cols))
		for i := range placeholders {
			placeholders[i] = "?"
		}
		insertSQL := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", table, strings.Join(cols, ","), strings.Join(placeholders, ","))

		tx, err := destDB.Begin()
		if err != nil {
			tRows.Close()
			continue
		}
		stmt, err := tx.Prepare(insertSQL)
		if err != nil {
			tRows.Close()
			_ = tx.Rollback()
			continue
		}

		for tRows.Next() {
			vals := make([]interface{}, len(cols))
			valPtrs := make([]interface{}, len(cols))
			for i := range vals {
				valPtrs[i] = &vals[i]
			}
			if err := tRows.Scan(valPtrs...); err == nil {
				stmt.Exec(vals...)
			}
		}
		stmt.Close()
		tRows.Close()
		_ = tx.Commit()
	}

	// Create indices
	for _, it := range items {
		if it.Type == "index" {
			_, _ = destDB.Exec(it.SQL)
		}
	}

	_, _ = destDB.Exec("PRAGMA foreign_keys = ON")

	// Close destDB before serving so all WAL pages are flushed and lock is released
	destDB.Close()

	w.Header().Set("Content-Disposition", "attachment; filename="+filename)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, tmpFile)
}

func handleRestore(w http.ResponseWriter, r *http.Request) {
	if os.Getenv("VERCEL") == "1" {
		jsonResponse(w, map[string]string{"error": "Restore file SQLite hanya didukung pada mode PC Kasir Lokal."}, 400)
		return
	}
	r.ParseMultipartForm(32 << 20) // 32MB max
	file, _, err := r.FormFile("file")
	if err != nil {
		jsonResponse(w, map[string]string{"error": "File tidak ditemukan"}, 400)
		return
	}
	defer file.Close()

	// Validate SQLite header (first 16 bytes must be "SQLite format 3\0")
	header := make([]byte, 16)
	n, err := file.Read(header)
	if err != nil || n < 16 || string(header[:15]) != "SQLite format 3" {
		jsonResponse(w, map[string]string{"error": "File bukan database SQLite yang valid"}, 400)
		return
	}
	// Seek back to start
	file.(io.Seeker).Seek(0, io.SeekStart)

	dbPath := getActiveDBPath()
	// Write to temp file first and verify SQLite integrity
	tmpPath := dbPath + ".restore_tmp"
	out, err := os.Create(tmpPath)
	if err != nil {
		logError("handleRestore create", err)
		jsonResponse(w, map[string]string{"error": "Gagal simpan file: " + err.Error()}, 500)
		return
	}
	if _, err := io.Copy(out, file); err != nil {
		out.Close()
		os.Remove(tmpPath)
		logError("handleRestore copy", err)
		jsonResponse(w, map[string]string{"error": "Gagal menulis file restore"}, 500)
		return
	}
	out.Close()

	checkDB, err := sql.Open("sqlite", tmpPath)
	if err != nil {
		os.Remove(tmpPath)
		jsonResponse(w, map[string]string{"error": "File SQLite tidak dapat dibuka"}, 400)
		return
	}
	var quickCheck string
	qErr := checkDB.QueryRow("PRAGMA quick_check").Scan(&quickCheck)
	checkDB.Close()
	if qErr != nil || strings.ToLower(strings.TrimSpace(quickCheck)) != "ok" {
		os.Remove(tmpPath)
		jsonResponse(w, map[string]string{"error": "File SQLite gagal verifikasi integritas (korup)"}, 400)
		return
	}

	// Pause sync worker and checkout mutations while swapping SQLite file
	syncMu.Lock()
	defer syncMu.Unlock()
	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	if db != nil {
		_ = db.Close()
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	preBackup := dbPath + ".pre_restore"
	_ = os.Remove(preBackup)
	if _, statErr := os.Stat(dbPath); statErr == nil {
		if err := os.Rename(dbPath, preBackup); err != nil {
			os.Remove(tmpPath)
			db, _ = sql.Open("sqlite", dbPath+"?_journal_mode=WAL&_busy_timeout=5000")
			if db != nil {
				db.Exec("PRAGMA journal_mode = WAL")
				db.Exec("PRAGMA busy_timeout = 5000")
				db.Exec("PRAGMA foreign_keys = ON")
			}
			logError("handleRestore move old db", err)
			jsonResponse(w, map[string]string{"error": "Gagal memindahkan database lama: " + err.Error()}, 500)
			return
		}
	}

	reopenDB := func() error {
		newDB, oErr := sql.Open("sqlite", dbPath+"?_journal_mode=WAL&_busy_timeout=5000")
		if oErr != nil {
			return oErr
		}
		newDB.SetMaxOpenConns(10)
		newDB.SetMaxIdleConns(5)
		newDB.Exec("PRAGMA journal_mode = WAL")
		newDB.Exec("PRAGMA busy_timeout = 5000")
		newDB.Exec("PRAGMA foreign_keys = ON")
		db = newDB
		return nil
	}

	if err := os.Rename(tmpPath, dbPath); err != nil {
		os.Remove(tmpPath)
		_ = os.Rename(preBackup, dbPath)
		_ = reopenDB()
		logError("handleRestore rename", err)
		jsonResponse(w, map[string]string{"error": "Gagal replace database: " + err.Error()}, 500)
		return
	}
	if err := reopenDB(); err != nil {
		_ = os.Remove(dbPath)
		_ = os.Rename(preBackup, dbPath)
		_ = reopenDB()
		logError("handleRestore reopen", err)
		jsonResponse(w, map[string]string{"error": "Database gagal dibuka ulang; rollback dilakukan"}, 500)
		return
	}
	_ = os.Remove(preBackup)

	jsonResponse(w, map[string]string{"status": "ok", "message": "Database berhasil direstore dan dimuat ulang."}, 200)
}

// === Settings ===
func handleGetSettings(w http.ResponseWriter, r *http.Request) {
	includeAds := r.URL.Query().Get("include_ads") == "1"
	settings := map[string]string{}
	q := "SELECT key, value FROM settings"
	if !includeAds {
		q = "SELECT key, value FROM settings WHERE key != 'ad_images'"
	}
	rows, err := db.Query(q)
	if err != nil {
		logError("handleGetSettings", err)
		jsonResponse(w, settings, 200)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		rows.Scan(&k, &v)
		kl := strings.ToLower(k)
		if k == "ai_webhook_secret" || strings.Contains(kl, "secret") || strings.Contains(kl, "token") || strings.Contains(kl, "password") {
			continue
		}
		settings[k] = v
	}
	jsonResponse(w, settings, 200)
}

func handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 15<<20) // 15MB limit for banner ads and settings
	var settings map[string]string
	if err := json.NewDecoder(r.Body).Decode(&settings); err != nil {
		logError("handleUpdateSettings", err)
		jsonResponse(w, map[string]string{"error": "Ukuran data terlalu besar atau format invalid"}, 400)
		return
	}
	for k, v := range settings {
		db.Exec("INSERT INTO settings (key, value, sync_status) VALUES (?, ?, 'pending') ON CONFLICT(key) DO UPDATE SET value=excluded.value, sync_status='pending'", k, v)
	}

	if cloudDB != nil {
		go func(s map[string]string) {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			for k, v := range s {
				if _, err := cloudDB.ExecContext(ctx, "INSERT INTO settings (key, value, sync_status) VALUES (?, ?, 'synced') ON CONFLICT(key) DO UPDATE SET value=excluded.value, sync_status='synced'", k, v); err == nil {
					db.Exec("UPDATE settings SET sync_status='synced' WHERE key=?", k)
				}
			}
			fmt.Println("[Sync] Settings pushed immediately to Turso Cloud")
		}(settings)
	}
	go TriggerSync()

	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

// === AI INTEGRATION ===

// Webhook receiver — AI agent bisa trigger action

// CSRF token getter
func handleGetCSRFToken(w http.ResponseWriter, r *http.Request) {
	// Get session to bind CSRF token to this session
	sessionToken := r.Header.Get("Authorization")
	if sessionToken == "" {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}
	if _, valid := validateSession(sessionToken); !valid {
		jsonResponse(w, map[string]string{"error": "Session expired"}, 401)
		return
	}
	token := generateCSRFToken(sessionToken)
	jsonResponse(w, map[string]string{"csrf_token": token}, 200)
}


func handleRestockCandidates(w http.ResponseWriter, r *http.Request) {
	var threshold int = getGlobalLowStockThreshold()
	hasExplicitThreshold := false
	thresholdStr := r.URL.Query().Get("threshold")
	if thresholdStr != "" {
		if t, err := strconv.Atoi(thresholdStr); err == nil && t > 0 {
			threshold = t
			hasExplicitThreshold = true
		}
	}
	if !hasExplicitThreshold {
		var aiThreshold string
		db.QueryRow("SELECT value FROM settings WHERE key='low_stock_threshold'").Scan(&aiThreshold)
		if strings.TrimSpace(aiThreshold) == "" {
			db.QueryRow("SELECT value FROM settings WHERE key='ai_stock_threshold'").Scan(&aiThreshold)
		}
		if t, err := strconv.Atoi(strings.TrimSpace(aiThreshold)); err == nil && t > 0 {
			threshold = t
		}
	}

	var rows *sql.Rows
	var err error
	if hasExplicitThreshold {
		rows, err = db.Query("SELECT id,sku,COALESCE(planogram,''),name,stock,category,price,cost,COALESCE(min_stock,0) FROM products WHERE active=1 AND stock<=? ORDER BY stock", threshold)
	} else {
		rows, err = db.Query("SELECT id,sku,COALESCE(planogram,''),name,stock,category,price,cost,COALESCE(min_stock,0) FROM products WHERE active=1 AND stock <= (CASE WHEN COALESCE(min_stock,0) > 0 THEN min_stock ELSE ? END) ORDER BY stock", threshold)
	}
	if err != nil {
		logError("handleRestockCandidates", err)
		jsonResponse(w, map[string]interface{}{"version": "1.0", "threshold": threshold, "candidates": []map[string]interface{}{}, "count": 0}, 200)
		return
	}
	defer rows.Close()
	var candidates []map[string]interface{}
	for rows.Next() {
		var id, stock, price, cost, minStock int
		var sku, planogram, name, category string
		rows.Scan(&id, &sku, &planogram, &name, &stock, &category, &price, &cost, &minStock)
		margin := 0
		if cost > 0 { margin = ((price - cost) * 100) / cost }
		candidates = append(candidates, map[string]interface{}{
			"product_id": id, "sku": sku, "planogram": planogram, "name": name,
			"stock": stock, "min_stock": minStock, "category": category,
			"price": price, "cost": cost, "margin_pct": margin,
		})
	}
	if candidates == nil {
		candidates = []map[string]interface{}{}
	}
	jsonResponse(w, map[string]interface{}{
		"version": "1.0",
		"threshold": threshold,
		"candidates": candidates,
		"count": len(candidates),
	}, 200)
}

func handleAIWebhook(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "POST only"}, 405)
		return
	}
	// Validate AI webhook secret (fail-closed if not configured)
	var aiSecret string
	db.QueryRow("SELECT value FROM settings WHERE key='ai_webhook_secret'").Scan(&aiSecret)
	aiSecret = strings.TrimSpace(aiSecret)
	if aiSecret == "" {
		jsonResponse(w, map[string]string{"error": "AI webhook secret belum dikonfigurasi"}, 503)
		return
	}
	authHeader := r.Header.Get("Authorization")
	expectedHeader := "Bearer " + aiSecret
	if subtle.ConstantTimeCompare([]byte(authHeader), []byte(expectedHeader)) != 1 {
		auditLog("webhook_rejected", "ai", "", "", "Invalid secret")
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}
	var req struct {
		Action string      `json:"action"`
		Data   interface{} `json:"data"`
		RequestID string    `json:"request_id"`
	}
	if err := decodeJSON(w,r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}

	switch req.Action {
	case "stock_adjustment":
		data, _ := json.Marshal(req.Data)
		var adj struct {
			ProductID    int    `json:"product_id"`
			Operation    string `json:"operation"`     // set, increase, decrease
			Quantity     int    `json:"quantity"`
			ExpectedStock int   `json:"expected_stock"`
			Source       string `json:"source"`        // ai, manual, supplier_receipt, stock_count
			Reason       string `json:"reason"`
		}
		json.Unmarshal(data, &adj)
		if adj.ProductID == 0 || adj.Operation == "" || adj.Quantity < 0 {
			jsonResponse(w, map[string]string{"error": "product_id, operation, and quantity required"}, 400)
			return
		}
		if adj.Operation != "set" && adj.Operation != "increase" && adj.Operation != "decrease" {
			jsonResponse(w, map[string]string{"error": "operation must be: set, increase, decrease"}, 400)
			return
		}
		// Check ai_mode
		var aiMode string
		db.QueryRow("SELECT value FROM settings WHERE key='ai_mode'").Scan(&aiMode)
		if aiMode == "suggest_only" {
			auditLog("ai_suggestion", "product", fmt.Sprintf("%d", adj.ProductID), "AI_AGENT",
				fmt.Sprintf("Suggested %s %d (suggest_only mode)", adj.Operation, adj.Quantity))
			jsonResponse(w, map[string]interface{}{"status": "ok", "applied": false, "message": "Suggestion logged (suggest_only mode)"}, 200)
			return
		}
		// Check max daily
		var maxDaily int
		maxDailyStr := ""
		db.QueryRow("SELECT value FROM settings WHERE key='ai_max_daily_updates'").Scan(&maxDailyStr)
		if maxDailyStr != "" { maxDaily, _ = strconv.Atoi(maxDailyStr) }
		if maxDaily > 0 {
			var todayCount int
			db.QueryRow("SELECT COUNT(*) FROM audit_log WHERE action='ai_stock_adjustment' AND DATE(created_at)=DATE('now')").Scan(&todayCount)
			if todayCount >= maxDaily {
				jsonResponse(w, map[string]interface{}{"status": "error", "applied": false, "message": fmt.Sprintf("Daily limit reached (%d/%d)", todayCount, maxDaily)}, 429)
				return
			}
		}
		// Idempotency table
		if req.RequestID != "" {
			var exists int
			db.QueryRow("SELECT COUNT(*) FROM idempotency_keys WHERE key=?", req.RequestID).Scan(&exists)
			if exists > 0 {
				jsonResponse(w, map[string]interface{}{"status": "ok", "applied": false, "message": "Already processed (idempotent)"}, 200)
				return
			}
		}
		// Guard: block AI stock adjustment during active Stock Opname
		if isProductInOpenOpname(adj.ProductID) {
			jsonResponse(w, map[string]interface{}{"status": "error", "applied": false, "message": "Produk sedang dalam sesi Stock Opname aktif"}, 409)
			return
		}
		// Optimistic concurrency
		var currentStock int
		err := db.QueryRow("SELECT stock FROM products WHERE id=?", adj.ProductID).Scan(&currentStock)
		if err != nil {
			jsonResponse(w, map[string]string{"error": "Product not found"}, 404)
			return
		}
		if adj.ExpectedStock > 0 && currentStock != adj.ExpectedStock {
			jsonResponse(w, map[string]interface{}{"status": "error", "applied": false,
				"message": fmt.Sprintf("Stock mismatch: expected %d, actual %d", adj.ExpectedStock, currentStock)}, 409)
			return
		}
		var newStock int
		switch adj.Operation {
		case "set":
			newStock = adj.Quantity
		case "increase":
			newStock = currentStock + adj.Quantity
		case "decrease":
			newStock = currentStock - adj.Quantity
			if newStock < 0 { newStock = 0 }
		}
		// Atomic: idempotency + stock update in same tx
		adjTx, _ := db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelDefault})
		defer adjTx.Rollback()
		adjTx.Exec("UPDATE products SET stock=? WHERE id=?", newStock, adj.ProductID)
		adjTx.Exec("INSERT INTO inventory_movements (product_id,movement_type,quantity,stock_before,stock_after,reference_type,source,reason,user) VALUES (?,?,?,?,?,?,?,?,?)",
			adj.ProductID, adj.Operation, adj.Quantity, currentStock, newStock, "ai_adjustment", adj.Source, adj.Reason, "AI_AGENT")
		// Audit
		auditLog("ai_stock_adjustment", "product", fmt.Sprintf("%d", adj.ProductID), "AI_AGENT",
			fmt.Sprintf("%s %d (before=%d after=%d) source=%s reason=%s request_id=%s",
				adj.Operation, adj.Quantity, currentStock, newStock, adj.Source, adj.Reason, req.RequestID))
		// Save idempotency key
		if req.RequestID != "" {
			resp, _ := json.Marshal(map[string]interface{}{"status": "ok", "applied": true})
			adjTx.Exec("INSERT INTO idempotency_keys (key,action,response_json,expires_at) VALUES (?,?,?,datetime('now'))",
				req.RequestID, "stock_adjustment", string(resp))
		}
		adjTx.Commit()
		jsonResponse(w, map[string]interface{}{"status": "ok", "applied": true, "message": "Stock adjusted"}, 200)

	case "restock_recommendation":
		// AI agent baca stok rendah berdasarkan min_stock per produk / threshold global
		threshold := getGlobalLowStockThreshold()
		rows, err := db.Query("SELECT id,sku,name,stock,category FROM products WHERE active=1 AND stock <= (CASE WHEN COALESCE(min_stock,0) > 0 THEN min_stock ELSE ? END) ORDER BY stock", threshold)
		if err != nil {
			logError("handleAIWebhook restock", err)
			jsonResponse(w, []map[string]interface{}{}, 200)
			return
		}
		defer rows.Close()
		var recommendations []map[string]interface{}
		for rows.Next() {
			var id, stock int
			var sku, name, category string
			rows.Scan(&id, &sku, &name, &stock, &category)
			recommendations = append(recommendations, map[string]interface{}{
				"product_id": id, "sku": sku, "name": name, "stock": stock, "category": category,
			})
		}
		if recommendations == nil {
			recommendations = []map[string]interface{}{}
		}
		jsonResponse(w, recommendations, 200)

	default:
		jsonResponse(w, map[string]string{"error": "Unknown action"}, 400)
	}
}

// Daily report — AI agent bisa baca untuk analisis
func handleAIReport(w http.ResponseWriter, r *http.Request) {
	date := r.URL.Query().Get("date")
	if date == "" {
		date = nowWIB().Format("2006-01-02")
	}

	// Total sales
	var totalSales, totalTx, totalTax int
	db.QueryRow("SELECT COALESCE(SUM(grand_total),0), COUNT(*), COALESCE(SUM(tax),0) FROM transactions WHERE status='completed' AND DATE(created_at)=?", date).Scan(&totalSales, &totalTx, &totalTax)

	// Sales per product
	type ProductSales struct {
		Name    string `json:"name"`
		Qty     int    `json:"qty"`
		Revenue int    `json:"revenue"`
	}
	rows, err := db.Query(`
		SELECT ti.name, SUM(ti.qty) as total_qty, SUM(ti.subtotal) as total_revenue
		FROM tx_items ti
		JOIN transactions t ON ti.tx_id = t.tx_id
		WHERE t.status='completed' AND DATE(t.created_at)=?
		GROUP BY ti.name ORDER BY total_revenue DESC
	`, date)
	var productSales []ProductSales
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var ps ProductSales
			rows.Scan(&ps.Name, &ps.Qty, &ps.Revenue)
			productSales = append(productSales, ps)
		}
	}
	if productSales == nil {
		productSales = []ProductSales{}
	}

	// Low stock items berdasarkan min_stock per produk / threshold global
	threshold := getGlobalLowStockThreshold()
	lowStockRows, lsErr := db.Query("SELECT id,sku,COALESCE(planogram,''),name,stock,category FROM products WHERE active=1 AND stock <= (CASE WHEN COALESCE(min_stock,0) > 0 THEN min_stock ELSE ? END) ORDER BY stock", threshold)
	var lowStock []map[string]interface{}
	if lsErr == nil {
		for lowStockRows.Next() {
			var id, stock int
			var sku, planogram, name, category string
			lowStockRows.Scan(&id, &sku, &planogram, &name, &stock, &category)
			lowStock = append(lowStock, map[string]interface{}{
				"product_id": id, "sku": sku, "planogram": planogram, "name": name, "stock": stock, "category": category,
			})
		}
		lowStockRows.Close()
	}
	if lowStock == nil {
		lowStock = []map[string]interface{}{}
	}

	// Member activity
	memberRows, mErr := db.Query(`
		SELECT m.name, m.member_id, COUNT(t.id) as tx_count, SUM(t.grand_total) as total_spent
		FROM transactions t
		JOIN members m ON (t.member_id = m.member_id OR CAST(t.member_id AS TEXT) = CAST(m.id AS TEXT))
		WHERE t.status='completed' AND DATE(t.created_at)=?
		GROUP BY m.id ORDER BY total_spent DESC LIMIT 10
	`, date)
	type MemberActivity struct {
		Name       string `json:"name"`
		MemberID   string `json:"member_id"`
		TxCount    int    `json:"tx_count"`
		TotalSpent int    `json:"total_spent"`
	}
	var memberActivity []MemberActivity
	if mErr == nil {
		for memberRows.Next() {
			var ma MemberActivity
			memberRows.Scan(&ma.Name, &ma.MemberID, &ma.TxCount, &ma.TotalSpent)
			memberActivity = append(memberActivity, ma)
		}
		memberRows.Close()
	}
	if memberActivity == nil {
		memberActivity = []MemberActivity{}
	}

	jsonResponse(w, map[string]interface{}{
		"date":            date,
		"total_sales":     totalSales,
		"total_tx":        totalTx,
		"total_tax":       totalTax,
		"product_sales":   productSales,
		"low_stock":       lowStock,
		"member_activity": memberActivity,
	}, 200)
}

// Settings for AI integration
func handleGetAISettings(w http.ResponseWriter, r *http.Request) {
	var settings map[string]string
	settings = make(map[string]string)
	rows, err := db.Query("SELECT key, value FROM settings WHERE key LIKE 'ai_%'")
	if err != nil {
		logError("handleGetAISettings", err)
		jsonResponse(w, settings, 200)
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		rows.Scan(&k, &v)
		// Mask secret — never return actual value
		if k == "ai_webhook_secret" {
			if len(v) > 4 {
				settings[k] = "****" + v[len(v)-4:]
			} else if v != "" {
				settings[k] = "****"
			} else {
				settings[k] = ""
			}
		} else {
			settings[k] = v
		}
	}
	jsonResponse(w, settings, 200)
}

func handleUpdateAISettings(w http.ResponseWriter, r *http.Request) {
	var req map[string]string
	if err := decodeJSON(w,r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid"}, 400)
		return
	}
	for k, v := range req {
		if len(k) > 3 && k[:3] == "ai_" {
			db.Exec("INSERT OR REPLACE INTO settings (key,value) VALUES (?,?)", k, v)
		}
	}
	jsonResponse(w, map[string]string{"status": "ok"}, 200)
}

// === SESSION MIDDLEWARE ===
func getSessionInfo(r *http.Request) (string, *session) {
	token := r.Header.Get("Authorization")
	if token == "" {
		token = r.URL.Query().Get("token")
	}
	if token == "" {
		return "", nil
	}
	token = normalizeSessionToken(token)
	sessionsMu.RLock()
	sess, exists := sessions[token]
	sessionsMu.RUnlock()
	if exists {
		if time.Now().After(sess.expiresAt) {
			deleteSession(token)
			return "", nil
		}
		return token, sess
	}
	if db != nil {
		var role, username, expStr string
		err := db.QueryRow("SELECT role, username, CAST(expires_at AS TEXT) FROM active_sessions WHERE token=?", token).Scan(&role, &username, &expStr)
		if err == nil {
			exp, parseErr := parseSessionExpiry(expStr)
			if parseErr == nil && time.Now().Before(exp) {
				s := &session{role: role, username: username, expiresAt: exp}
				sessionsMu.Lock()
				sessions[token] = s
				sessionsMu.Unlock()
				return token, s
			}
			deleteSession(token)
		}
	}
	return "", nil
}

func getSessionUser(r *http.Request) (string, string) {
	token, sess := getSessionInfo(r)
	if sess == nil {
		return "", ""
	}
	return token, sess.role
}

// === CHANGE PASSWORD ===
func handleChangePassword(w http.ResponseWriter, r *http.Request) {
	token, sess := getSessionInfo(r)
	if token == "" || sess == nil {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}
	var req struct {
		Username    string `json:"username"`
		OldPassword string `json:"old_password"`
		NewPassword string `json:"new_password"`
	}
	if err := decodeJSON(w,r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" {
		req.Username = sess.username
	}
	if req.Username != sess.username && sess.role != "admin" {
		jsonResponse(w, map[string]string{"error": "Anda hanya dapat mengubah password akun sendiri"}, 403)
		return
	}
	var currentHash, role string
	err := db.QueryRow("SELECT password, role FROM users WHERE username=?", req.Username).Scan(&currentHash, &role)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Pengguna tidak ditemukan"}, 404)
		return
	}
	if role == "kasir" {
		pinRegex := regexp.MustCompile(`^\d{6}$`)
		if !pinRegex.MatchString(req.NewPassword) {
			jsonResponse(w, map[string]string{"error": "PIN baru kasir harus tepat 6 angka (0-9)"}, 400)
			return
		}
	} else {
		if len(req.NewPassword) < 6 {
			jsonResponse(w, map[string]string{"error": "Password minimal 6 karakter"}, 400)
			return
		}
	}
	if err := bcrypt.CompareHashAndPassword([]byte(currentHash), []byte(req.OldPassword)); err != nil {
		jsonResponse(w, map[string]string{"error": "Password lama salah"}, 401)
		return
	}
	newHash, _ := bcrypt.GenerateFromPassword([]byte(req.NewPassword), 10)
	db.Exec("UPDATE users SET password=?, password_changed=1, sync_status='pending' WHERE username=?", string(newHash), req.Username)
	keepTok := ""
	if req.Username == sess.username {
		keepTok = token
	}
	revokeUserSessions(req.Username, keepTok)

	if cloudDB != nil {
		go func(u, h string) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, err := cloudDB.ExecContext(ctx, "UPDATE users SET password=?, password_changed=1 WHERE username=?", h, u)
			if err == nil {
				db.Exec("UPDATE users SET sync_status='synced' WHERE username=?", u)
				fmt.Printf("[Auth] Password change for %s pushed immediately to Turso Cloud\n", u)
			} else {
				fmt.Printf("[Auth] Failed to push password change to cloud immediately: %v\n", err)
			}
		}(req.Username, string(newHash))
	}
	go TriggerSync()

	auditLog("password_change", "user", req.Username, req.Username, "Password changed")
	jsonResponse(w, map[string]interface{}{"status": "ok", "message": "Password berhasil diubah"}, 200)
}


// === MEMBER TRANSACTION HISTORY ===
func handleMemberTransactions(w http.ResponseWriter, r *http.Request) {
	cleanPath := strings.Trim(r.URL.Path, "/")
	parts := strings.Split(cleanPath, "/")
	if len(parts) < 3 {
		jsonResponse(w, map[string]string{"error": "Member ID invalid"}, 400)
		return
	}
	memberID := parts[len(parts)-2]

	rows, err := db.Query(`SELECT t.tx_id, t.total, t.discount, t.tax, t.grand_total, t.payment, t.created_at
		FROM transactions t
		JOIN members m ON (t.member_id = m.member_id OR CAST(t.member_id AS TEXT) = CAST(m.id AS TEXT))
		WHERE m.member_id = ? AND t.status = 'completed'
		ORDER BY t.created_at DESC LIMIT 50`, memberID)
	if err != nil {
		logError("handleMemberTransactions", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()
	var txs []map[string]interface{}
	for rows.Next() {
		var txID, payment, createdAt string
		var total, discount, tax, grandTotal int
		rows.Scan(&txID, &total, &discount, &tax, &grandTotal, &payment, &createdAt)
		createdAt = normalizeSyncTimestamp(createdAt)
		txs = append(txs, map[string]interface{}{
			"tx_id": txID, "total": total, "discount": discount,
			"tax": tax, "grand_total": grandTotal,
			"payment": payment, "created_at": createdAt,
		})
	}
	if txs == nil {
		txs = []map[string]interface{}{}
	}
	jsonResponse(w, txs, 200)
}

// === STOCK ADJUSTMENT ===
func handleStockAdjustment(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "POST only"}, 405)
		return
	}
	var req struct {
		ProductID  int    `json:"product_id"`
		Quantity   int    `json:"quantity"`
		Type       string `json:"type"` // "in", "out", "adjust"
		Reason     string `json:"reason"`
		ShiftID    int    `json:"shift_id"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request"}, 400)
		return
	}
	if req.ProductID == 0 || req.Quantity <= 0 || req.Reason == "" {
		jsonResponse(w, map[string]string{"error": "product_id, quantity (>0), and reason required"}, 400)
		return
	}

	if isProductInOpenOpname(req.ProductID) {
		jsonResponse(w, map[string]string{"error": "Produk sedang dalam sesi Stock Opname aktif; penyesuaian stok manual diblokir"}, 409)
		return
	}

	var currentStock int
	err := db.QueryRow("SELECT stock FROM products WHERE id=? AND active=1", req.ProductID).Scan(&currentStock)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Product not found"}, 404)
		return
	}

	var newStock int
	var movementType string
	switch req.Type {
	case "in":
		newStock = currentStock + req.Quantity
		movementType = "stock_in"
	case "out":
		if currentStock < req.Quantity {
			jsonResponse(w, map[string]string{"error": "Insufficient stock"}, 400)
			return
		}
		newStock = currentStock - req.Quantity
		movementType = "stock_out"
	case "adjust":
		newStock = req.Quantity
		movementType = "adjustment"
	default:
		jsonResponse(w, map[string]string{"error": "type must be: in, out, adjust"}, 400)
		return
	}

	// Atomic transaction: stock update + inventory movement + audit log
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("handleStockAdjustment begin", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer tx.Rollback()

	_, err = tx.Exec("UPDATE products SET stock=?, sync_status='pending' WHERE id=?", newStock, req.ProductID)
	if err != nil {
		logError("handleStockAdjustment update stock", err)
		jsonResponse(w, map[string]string{"error": "Failed to update stock"}, 500)
		return
	}

	_, err = tx.Exec("INSERT INTO inventory_movements (product_id,movement_type,quantity,stock_before,stock_after,reference_type,source,reason,user,sync_status) VALUES (?,?,?,?,?,?,?,?,?,'pending')",
		req.ProductID, movementType, req.Quantity, currentStock, newStock, "manual", "admin", req.Reason, "admin")
	if err != nil {
		logError("handleStockAdjustment insert movement", err)
		jsonResponse(w, map[string]string{"error": "Failed to record movement"}, 500)
		return
	}

	_, err = tx.Exec("INSERT INTO audit_log (action,entity,entity_id,user,details) VALUES (?,?,?,?,?)",
		"stock_adjustment", "product", fmt.Sprintf("%d", req.ProductID), "admin",
		fmt.Sprintf("%s %d (before=%d after=%d) reason=%s", movementType, req.Quantity, currentStock, newStock, req.Reason))
	if err != nil {
		logError("handleStockAdjustment audit log", err)
		jsonResponse(w, map[string]string{"error": "Failed to log audit"}, 500)
		return
	}

	if err := tx.Commit(); err != nil {
		logError("handleStockAdjustment commit", err)
		jsonResponse(w, map[string]string{"error": "Failed to commit transaction"}, 500)
		return
	}

	go TriggerSync()

	jsonResponse(w, map[string]interface{}{"status": "ok", "product_id": req.ProductID, "before": currentStock, "after": newStock, "type": movementType}, 200)
}

// === INVENTORY MOVEMENTS ===
func handleProductMovements(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(r.URL.Path, "/")
	// /api/products/{id}/movements
	if len(parts) < 5 {
		jsonResponse(w, map[string]string{"error": "Invalid path"}, 400)
		return
	}
	productID := parts[3] // /api/products/{id}/movements -> parts[3] is the id

	rows, err := db.Query(`SELECT id, product_id, movement_type, quantity, stock_before, stock_after, 
		reference_type, reference_id, source, reason, user, created_at 
		FROM inventory_movements WHERE product_id=? ORDER BY created_at DESC LIMIT 50`, productID)
	if err != nil {
		logError("handleProductMovements", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()
	var movements []map[string]interface{}
	for rows.Next() {
		var id, pid, qty, stockBefore, stockAfter int
		var movementType, refType, refID, source, reason, user, createdAt string
		rows.Scan(&id, &pid, &movementType, &qty, &stockBefore, &stockAfter, &refType, &refID, &source, &reason, &user, &createdAt)
		movements = append(movements, map[string]interface{}{
			"id": id, "product_id": pid, "movement_type": movementType,
			"quantity": qty, "stock_before": stockBefore, "stock_after": stockAfter,
			"reference_type": refType, "reference_id": refID, "source": source,
			"reason": reason, "user": user, "created_at": createdAt,
		})
	}
	if movements == nil {
		movements = []map[string]interface{}{}
	}
	jsonResponse(w, movements, 200)
}

// === DISPLAY TOKEN ===
var displayTokens = struct {
	sync.RWMutex
	data map[string]time.Time
}{data: make(map[string]time.Time)}

func generateDisplayToken() string {
	token := generateID("DISP", 8)
	displayTokens.Lock()
	displayTokens.data[token] = time.Now().Add(24 * time.Hour)
	displayTokens.Unlock()
	return token
}

func validateDisplayToken(token string) bool {
	if token == "" { return false }
	displayTokens.RLock()
	exp, ok := displayTokens.data[token]
	displayTokens.RUnlock()
	if !ok { return false }
	if time.Now().After(exp) {
		displayTokens.Lock()
		delete(displayTokens.data, token)
		displayTokens.Unlock()
		return false
	}
	return true
}

func handleGenerateDisplayToken(w http.ResponseWriter, r *http.Request) {
	token := generateDisplayToken()
	jsonResponse(w, map[string]interface{}{"token": token, "expires_in": 86400}, 200)
}

// Stock Opname Handlers

func handleListStockOpname(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "admin") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}

	rows, err := db.Query(`
		SELECT s.id, s.created_at, COALESCE(s.opname_date, ''), COALESCE(s.notes, ''), s.created_by, s.status, s.closed_at,
		       COUNT(i.id) AS total_items,
		       COUNT(i.physical_qty) AS counted_items,
		       SUM(CASE WHEN i.difference IS NOT NULL AND i.difference != 0 THEN 1 ELSE 0 END) AS difference_items
		FROM stock_opname_sessions s
		LEFT JOIN stock_opname_items i ON s.id = i.session_id
		GROUP BY s.id
		ORDER BY s.created_at DESC
		LIMIT 50`)
	if err != nil {
		logError("handleListStockOpname", err)
		jsonResponse(w, []interface{}{}, 200)
		return
	}
	defer rows.Close()

	type SessionSummary struct {
		ID              int64   `json:"id"`
		CreatedAt       string  `json:"created_at"`
		OpnameDate      string  `json:"opname_date"`
		Notes           string  `json:"notes"`
		CreatedBy       string  `json:"created_by"`
		Status          string  `json:"status"`
		ClosedAt        *string `json:"closed_at,omitempty"`
		TotalItems      int     `json:"total_items"`
		CountedItems    int     `json:"counted_items"`
		RemainingItems  int     `json:"remaining_items"`
		DifferenceItems int     `json:"difference_items"`
	}

	var sessions []SessionSummary
	for rows.Next() {
		var s SessionSummary
		var createdAt, closedAt, opnameDate, notes, createdBy, status sql.NullString
		err := rows.Scan(&s.ID, &createdAt, &opnameDate, &notes, &createdBy, &status, &closedAt,
			&s.TotalItems, &s.CountedItems, &s.DifferenceItems)
		if err != nil {
			logError("handleListStockOpname scan", err)
			continue
		}
		if createdAt.Valid {
			s.CreatedAt = createdAt.String
		}
		if closedAt.Valid && closedAt.String != "" {
			cStr := closedAt.String
			s.ClosedAt = &cStr
		}
		if opnameDate.Valid && opnameDate.String != "" {
			s.OpnameDate = opnameDate.String
		} else if len(s.CreatedAt) >= 10 {
			s.OpnameDate = s.CreatedAt[:10]
		}
		if notes.Valid {
			s.Notes = notes.String
		}
		if createdBy.Valid {
			s.CreatedBy = createdBy.String
		}
		if status.Valid {
			s.Status = status.String
		}
		s.RemainingItems = s.TotalItems - s.CountedItems
		sessions = append(sessions, s)
	}

	if sessions == nil {
		sessions = []SessionSummary{}
	}
	jsonResponse(w, sessions, 200)
}

func handleCreateStockOpname(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "admin") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}

	username := getSessionUsername(r)

	type CreateStockOpnameReq struct {
		OpnameDate string `json:"opname_date"`
		Notes      string `json:"notes"`
	}
	var req CreateStockOpnameReq
	_ = json.NewDecoder(r.Body).Decode(&req)
	req.OpnameDate = strings.TrimSpace(req.OpnameDate)
	if req.OpnameDate == "" {
		req.OpnameDate = nowWIB().Format("2006-01-02")
	}

	var openCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM stock_opname_sessions WHERE status = 'open'").Scan(&openCount); err == nil && openCount > 0 {
		jsonResponse(w, map[string]string{"error": "Sudah ada sesi Stock Opname yang masih aktif. Selesaikan sesi tersebut terlebih dahulu."}, 409)
		return
	}

	result, err := db.Exec("INSERT INTO stock_opname_sessions (created_by, status, opname_date, notes, sync_status) VALUES (?, 'open', ?, ?, 'pending')", username, req.OpnameDate, req.Notes)
	if err != nil {
		logError("handleCreateStockOpname", err)
		jsonResponse(w, map[string]string{"error": "Failed to create session"}, 500)
		return
	}
	sessionID, _ := result.LastInsertId()

	// Insert all active products into session using atomic INSERT ... SELECT to prevent database locks
	_, err = db.Exec(`INSERT OR IGNORE INTO stock_opname_items (session_id, product_id, system_qty, sync_status)
		SELECT ?, id, stock, 'pending' FROM products WHERE active = 1`, sessionID)
	if err != nil {
		logError("handleCreateStockOpname insert items", err)
		jsonResponse(w, map[string]string{"error": "Failed to populate products into session"}, 500)
		return
	}

	auditLog("stock_opname", "session", fmt.Sprintf("%d", sessionID), username, "Created stock opname session for "+req.OpnameDate)
	wsBroadcast(WSMessage{Type: "opname_status_changed", Data: map[string]interface{}{"session_id": sessionID, "status": "open"}})
	go TriggerSync()
	jsonResponse(w, map[string]interface{}{"session_id": sessionID, "status": "open", "opname_date": req.OpnameDate}, 201)
}

func handleGetStockOpname(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "admin") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}

	// Extract session_id from URL path
	path := r.URL.Path
	parts := strings.Split(path, "/")
	if len(parts) < 4 {
		jsonResponse(w, map[string]string{"error": "Invalid session ID"}, 400)
		return
	}
	sessionID, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid session ID"}, 400)
		return
	}

	// Get session info
	var session StockOpnameSession
	var createdAt, createdBy, status, closedAt, opnameDate, notes sql.NullString
	err = db.QueryRow("SELECT id, created_at, created_by, status, closed_at, COALESCE(opname_date, ''), COALESCE(notes, '') FROM stock_opname_sessions WHERE id = ?", sessionID).
		Scan(&session.ID, &createdAt, &createdBy, &status, &closedAt, &opnameDate, &notes)
	if err != nil {
		logError("handleGetStockOpname get session", err)
		jsonResponse(w, map[string]string{"error": "Session not found"}, 404)
		return
	}
	if createdAt.Valid {
		session.CreatedAt = createdAt.String
	}
	if createdBy.Valid {
		session.CreatedBy = createdBy.String
	}
	if status.Valid {
		session.Status = status.String
	}
	if closedAt.Valid && closedAt.String != "" {
		cStr := closedAt.String
		session.ClosedAt = &cStr
	}
	if opnameDate.Valid && opnameDate.String != "" {
		session.OpnameDate = opnameDate.String
	} else if len(session.CreatedAt) >= 10 {
		session.OpnameDate = session.CreatedAt[:10]
	}
	if notes.Valid {
		session.Notes = notes.String
	}

	// Self-healing: if an open session has 0 items, auto-populate active products
	if session.Status == "open" {
		var cnt int
		db.QueryRow("SELECT COUNT(*) FROM stock_opname_items WHERE session_id = ?", sessionID).Scan(&cnt)
		if cnt == 0 {
			db.Exec(`INSERT OR IGNORE INTO stock_opname_items (session_id, product_id, system_qty)
				SELECT ?, id, stock FROM products WHERE active = 1`, sessionID)
		}
	}

	// Get session items with product info
	rows, err := db.Query(`
		SELECT soi.id, soi.session_id, soi.product_id, p.name, p.sku, COALESCE(p.planogram, ''), p.barcode, COALESCE(p.category, ''), COALESCE(p.unit, 'pcs'),
		       soi.system_qty, soi.physical_qty, soi.difference, soi.scanned_at, soi.user
		FROM stock_opname_items soi
		JOIN products p ON soi.product_id = p.id
		WHERE soi.session_id = ?
		ORDER BY p.name`, sessionID)
	if err != nil {
		logError("handleGetStockOpname", err)
		jsonResponse(w, map[string]string{"error": "Failed to load items"}, 500)
		return
	}
	defer rows.Close()

	type ItemWithProduct struct {
		ID          int64   `json:"id"`
		SessionID   int64   `json:"session_id"`
		ProductID   int64   `json:"product_id"`
		ProductName string  `json:"product_name"`
		ProductSKU  string  `json:"product_sku"`
		Planogram   string  `json:"planogram"`
		Barcode     string  `json:"barcode"`
		Category    string  `json:"category"`
		Unit        string  `json:"unit"`
		SystemQty   int64   `json:"system_qty"`
		PhysicalQty *int64  `json:"physical_qty"`
		Difference  *int64  `json:"difference"`
		ScannedAt   *string `json:"scanned_at,omitempty"`
		User        *string `json:"user,omitempty"`
	}

	items := make([]ItemWithProduct, 0)
	for rows.Next() {
		var item ItemWithProduct
		var scAt, usr sql.NullString
		err := rows.Scan(&item.ID, &item.SessionID, &item.ProductID, &item.ProductName,
			&item.ProductSKU, &item.Planogram, &item.Barcode, &item.Category, &item.Unit, &item.SystemQty, &item.PhysicalQty,
			&item.Difference, &scAt, &usr)
		if err != nil {
			logError("handleGetStockOpname scan item", err)
			continue
		}
		if scAt.Valid && scAt.String != "" {
			sVal := scAt.String
			item.ScannedAt = &sVal
		}
		if usr.Valid && usr.String != "" {
			uVal := usr.String
			item.User = &uVal
		}
		items = append(items, item)
	}

	jsonResponse(w, map[string]interface{}{
		"session": session,
		"items":   items,
	}, 200)
}


func handleSubmitStockOpname(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "admin") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}

	// Extract session_id from URL path
	path := r.URL.Path
	parts := strings.Split(path, "/")
	if len(parts) < 5 {
		jsonResponse(w, map[string]string{"error": "Invalid session ID"}, 400)
		return
	}
	sessionID, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid session ID"}, 400)
		return
	}

	// Check session exists and is open
	var status string
	err = db.QueryRow("SELECT status FROM stock_opname_sessions WHERE id = ?", sessionID).Scan(&status)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Session not found"}, 404)
		return
	}
	if status != "open" {
		jsonResponse(w, map[string]string{"error": "Session is not open"}, 400)
		return
	}

	// Parse request body
	var req struct {
		Items []struct {
			ProductID   int64 `json:"product_id"`
			PhysicalQty int64 `json:"physical_qty"`
		} `json:"items"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid request body"}, 400)
		return
	}

	if len(req.Items) == 0 {
		jsonResponse(w, map[string]string{"error": "No items provided"}, 400)
		return
	}

	// Get session user
	username := getSessionUsername(r)

	// Update each item
	for _, item := range req.Items {
		if item.PhysicalQty < 0 {
			jsonResponse(w, map[string]string{"error": fmt.Sprintf("Physical quantity cannot be negative for product %d", item.ProductID)}, 400)
			return
		}

		// Get system_qty for this product in this session
		var systemQty int64
		err := db.QueryRow("SELECT system_qty FROM stock_opname_items WHERE session_id = ? AND product_id = ?",
			sessionID, item.ProductID).Scan(&systemQty)
		if err != nil {
			jsonResponse(w, map[string]string{"error": fmt.Sprintf("Product %d not found in session", item.ProductID)}, 400)
			return
		}

		difference := item.PhysicalQty - systemQty
		nowStr := nowWIB().Format("2006-01-02 15:04:05")

		_, err = db.Exec(`UPDATE stock_opname_items 
			SET physical_qty = ?, difference = ?, scanned_at = ?, user = ?, sync_status = 'pending'
			WHERE session_id = ? AND product_id = ?`,
			item.PhysicalQty, difference, nowStr, username, sessionID, item.ProductID)
		if err != nil {
			logError("handleSubmitStockOpname update item", err)
			jsonResponse(w, map[string]string{"error": "Failed to update item"}, 500)
			return
		}
	}

	db.Exec("UPDATE stock_opname_sessions SET sync_status = 'pending' WHERE id = ?", sessionID)
	go TriggerSync()

	auditLog("stock_opname", "session", fmt.Sprintf("%d", sessionID), username,
		fmt.Sprintf("Submitted %d items for stock opname", len(req.Items)))
	jsonResponse(w, map[string]interface{}{"status": "ok", "items_updated": len(req.Items)}, 200)
}


func handleApplyStockOpname(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "admin") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}

	// Extract session_id from URL path
	path := r.URL.Path
	parts := strings.Split(path, "/")
	if len(parts) < 5 {
		jsonResponse(w, map[string]string{"error": "Invalid session ID"}, 400)
		return
	}
	sessionID, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Invalid session ID"}, 400)
		return
	}

	// Get session user
	username := getSessionUsername(r)

	// Check session exists
	var sessExists int
	err = db.QueryRow("SELECT COUNT(*) FROM stock_opname_sessions WHERE id = ?", sessionID).Scan(&sessExists)
	if err != nil || sessExists == 0 {
		jsonResponse(w, map[string]string{"error": "Session not found"}, 404)
		return
	}

	// P0.6: Check for incomplete session (items with physical_qty IS NULL)
	var uncCounted int
	err = db.QueryRow("SELECT COUNT(*) FROM stock_opname_items WHERE session_id = ? AND physical_qty IS NULL", sessionID).Scan(&uncCounted)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Session not found"}, 404)
		return
	}
	if uncCounted > 0 {
		jsonResponse(w, map[string]interface{}{
			"error":           "opname_incomplete",
			"message":         "Belum semua produk dihitung",
			"remaining_items": uncCounted,
		}, 400)
		return
	}

	// P0.5: Atomic idempotency guard — close session conditionally
	tx, err := db.Begin()
	if err != nil {
		logError("handleApplyStockOpname begin tx", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer tx.Rollback()

	// Conditional close: only succeeds if status is still open
	result, err := tx.Exec(
		"UPDATE stock_opname_sessions SET status = 'closed', closed_at = ?, sync_status = 'pending' WHERE id = ? AND status = 'open'",
		nowWIB().Format("2006-01-02 15:04:05"), sessionID)
	if err != nil {
		logError("handleApplyStockOpname close session", err)
		tx.Rollback()
		jsonResponse(w, map[string]string{"error": "Failed to close session"}, 500)
		return
	}
	affected, _ := result.RowsAffected()
	if affected == 0 {
		tx.Rollback()
		jsonResponse(w, map[string]string{"error": "Session already closed or not found"}, 409)
		return
	}

	// Get all items with differences
	rows, err := tx.Query(`SELECT product_id, system_qty, physical_qty, difference FROM stock_opname_items WHERE session_id = ? AND difference IS NOT NULL AND difference != 0`, sessionID)
	if err != nil {
		logError("handleApplyStockOpname query items", err)
		tx.Rollback()
		jsonResponse(w, map[string]string{"error": "Failed to load items"}, 500)
		return
	}
	defer rows.Close()

	type AdjustmentItem struct {
		ProductID   int64
		SystemQty   int64
		PhysicalQty int64
		Difference  int64
	}
	var adjustments []AdjustmentItem
	for rows.Next() {
		var item AdjustmentItem
		if err := rows.Scan(&item.ProductID, &item.SystemQty, &item.PhysicalQty, &item.Difference); err != nil {
			logError("handleApplyStockOpname scan", err)
			continue
		}
		adjustments = append(adjustments, item)
	}

	// Apply each adjustment (only for items with difference)
	rows.Close()
	var posDiff, negDiff int64
	for _, item := range adjustments {
		var currentStock, reservedStock int64
		err := tx.QueryRow("SELECT stock, COALESCE(reserved_stock, 0) FROM products WHERE id = ?", item.ProductID).Scan(&currentStock, &reservedStock)
		if err != nil {
			logError("handleApplyStockOpname get stock", err)
			tx.Rollback()
			jsonResponse(w, map[string]string{"error": fmt.Sprintf("Product %d not found", item.ProductID)}, 400)
			return
		}

		newStock := currentStock + item.Difference

		// P0.4: Guard against negative stock or dropping below online reserved_stock
		if newStock < 0 {
			tx.Rollback()
			jsonResponse(w, map[string]interface{}{
				"error":   "insufficient_stock",
				"message": fmt.Sprintf("Product %d: stok akan menjadi negatif (%d)", item.ProductID, newStock),
			}, 400)
			return
		}
		if newStock < reservedStock {
			tx.Rollback()
			jsonResponse(w, map[string]interface{}{
				"error":   "insufficient_stock",
				"message": fmt.Sprintf("Product %d: stok hasil opname (%d) lebih kecil dari stok reservasi online (%d)", item.ProductID, newStock, reservedStock),
			}, 400)
			return
		}

		_, err = tx.Exec("UPDATE products SET stock = ?, sync_status = 'pending' WHERE id = ?", newStock, item.ProductID)
		if err != nil {
			logError("handleApplyStockOpname update stock", err)
			tx.Rollback()
			jsonResponse(w, map[string]string{"error": "Failed to update stock"}, 500)
			return
		}

		// P0.5: Unique reference per product per session
		refID := fmt.Sprintf("opname:%d:%d", sessionID, item.ProductID)

		_, err = tx.Exec(`INSERT INTO inventory_movements (product_id, movement_type, quantity, stock_before, stock_after, reference_type, reference_id, source, reason, user, sync_status) VALUES (?, 'stock_adjustment', ?, ?, ?, 'stock_opname', ?, 'admin', ?, ?, 'pending')`,
			item.ProductID, item.Difference, currentStock, newStock, refID,
			fmt.Sprintf("Stock opname: %d -> %d", item.SystemQty, item.PhysicalQty), username)
		if err != nil {
			logError("handleApplyStockOpname insert movement", err)
			tx.Rollback()
			jsonResponse(w, map[string]string{"error": "Failed to record movement"}, 500)
			return
		}

		if item.Difference > 0 {
			posDiff += item.Difference
		} else {
			negDiff += item.Difference
		}
	}

	// Audit log
	var auditDetails string
	if len(adjustments) == 0 {
		auditDetails = "Semua stok fisik cocok (0 selisih), sesi ditutup"
	} else {
		auditDetails = fmt.Sprintf("Applied %d adjustments (+%d/-%d), session closed", len(adjustments), posDiff, negDiff)
	}
	_, err = tx.Exec(`INSERT INTO audit_log (action, entity, entity_id, user, details) VALUES ('stock_opname', 'stock_opname_session', ?, ?, ?)`,
		fmt.Sprintf("%d", sessionID), username, auditDetails)
	if err != nil {
		logError("handleApplyStockOpname audit log", err)
	}

	if err := tx.Commit(); err != nil {
		logError("handleApplyStockOpname commit", err)
		jsonResponse(w, map[string]string{"error": "Failed to commit transaction"}, 500)
		return
	}

	wsBroadcast(WSMessage{Type: "opname_status_changed", Data: map[string]interface{}{"session_id": sessionID, "status": "closed"}})
	go TriggerSync()

	jsonResponse(w, map[string]interface{}{
		"status":              "ok",
		"session_id":          sessionID,
		"adjusted_items":      len(adjustments),
		"positive_difference": posDiff,
		"negative_difference": negDiff,
		"session_status":      "closed",
	}, 200)
}

func handleGetSyncStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	status := GetSyncStatus()
	isVercel := os.Getenv("VERCEL") == "1"
	jsonResponse(w, map[string]interface{}{
		"status":               status.Mode,
		"is_online":            isVercel || status.IsOnline,
		"cloud_connected":      isVercel || status.IsOnline,
		"last_sync":            status.LastSync,
		"pending_count":        status.PendingCount,
		"is_syncing":           status.IsSyncing,
		"last_error":           status.LastError,
		"mode":                 status.Mode,
		"consecutive_failures": status.ConsecutiveFailures,
		"next_retry_in_sec":    status.NextRetryInSec,
	}, 200)
}

func handleTriggerSync(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if os.Getenv("VERCEL") == "1" {
		jsonResponse(w, map[string]interface{}{"status": "ok", "message": "Database Turso Cloud aktif langsung"}, 200)
		return
	}
	if err := DoSync(); err != nil {
		jsonResponse(w, map[string]interface{}{
			"status":  "error",
			"error":   err.Error(),
			"message": "Sinkronisasi gagal: " + err.Error(),
		}, 503)
		return
	}
	jsonResponse(w, map[string]interface{}{"status": "ok", "message": "Sinkronisasi cloud Turso selesai!"}, 200)
}

// === PRESENSI KASIR (QR SCAN SMARTPHONE) ===
type PresensiReq struct {
	Username   string `json:"username"`
	PIN        string `json:"pin"`
	Type       string `json:"type"` // "masuk" or "pulang"
	Notes      string `json:"notes"`
	DeviceInfo string `json:"device_info"`
	Token      string `json:"token"`
}

func computePresensiQRToken(window int64) string {
	mac := hmac.New(sha256.New, csrfSecret)
	mac.Write([]byte(fmt.Sprintf("ymb_presensi_%d", window)))
	tokenHash := hex.EncodeToString(mac.Sum(nil))[:16]
	return fmt.Sprintf("QR-%d-%s", window, tokenHash)
}

func validatePresensiQRToken(tok string) bool {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return false
	}
	window := time.Now().Unix() / 30
	for _, delta := range []int64{0, -1, 1} {
		expected := computePresensiQRToken(window + delta)
		if subtle.ConstantTimeCompare([]byte(tok), []byte(expected)) == 1 {
			return true
		}
	}
	return false
}

type AttendanceRecord struct {
	ID          int    `json:"id"`
	UserID      int    `json:"user_id"`
	Username    string `json:"username"`
	CashierName string `json:"cashier_name"`
	Type        string `json:"type"`
	Date        string `json:"date"`
	Time        string `json:"time"`
	Notes       string `json:"notes"`
	DeviceInfo  string `json:"device_info"`
	CreatedAt   string `json:"created_at"`
}

func handlePresensi(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		handleRecordPresensi(w, r)
		return
	} else if r.Method == http.MethodGet {
		handleGetPresensiList(w, r)
		return
	}
	http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
}

func handleRecordPresensi(w http.ResponseWriter, r *http.Request) {
	var req PresensiReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"status": "error", "message": "Format data tidak valid"}, 400)
		return
	}

	req.Username = strings.TrimSpace(req.Username)
	req.PIN = strings.TrimSpace(req.PIN)
	req.Type = strings.ToLower(strings.TrimSpace(req.Type))
	if req.Type != "masuk" && req.Type != "pulang" {
		req.Type = "masuk"
	}

	if req.Username == "" || req.PIN == "" {
		jsonResponse(w, map[string]string{"status": "error", "message": "ID Kasir dan PIN wajib diisi"}, 400)
		return
	}
	if !checkRateLimit("presensi:"+clientIP(r)+":"+strings.ToLower(req.Username), 15, 5*time.Minute) {
		jsonResponse(w, map[string]string{"status": "error", "message": "Terlalu banyak percobaan presensi. Silakan coba lagi beberapa menit lagi."}, 429)
		return
	}
	if !requireAuth(r, "") && !validatePresensiQRToken(req.Token) {
		jsonResponse(w, map[string]string{"status": "error", "message": "Token QR Presensi tidak valid atau kadaluarsa. Silakan scan ulang QR terbaru."}, 401)
		return
	}

	// Query user
	var user struct {
		ID          int
		Username    string
		Password    string
		DisplayName string
		Active      int
	}
	err := db.QueryRow("SELECT id, username, password, display_name, active FROM users WHERE LOWER(username) = LOWER(?)", req.Username).
		Scan(&user.ID, &user.Username, &user.Password, &user.DisplayName, &user.Active)
	if err != nil || user.Active != 1 {
		jsonResponse(w, map[string]string{"status": "error", "message": "Akun kasir tidak ditemukan atau status tidak aktif"}, 401)
		return
	}

	// Verify PIN
	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.PIN)); err != nil {
		jsonResponse(w, map[string]string{"status": "error", "message": "PIN yang Anda masukkan salah"}, 401)
		return
	}

	now := nowWIB()
	dateStr := now.Format("2006-01-02")
	timeStr := now.Format("15:04:05")
	createdAtStr := now.Format("2006-01-02 15:04:05")
	cashierName := user.DisplayName
	if cashierName == "" {
		cashierName = user.Username
	}

	presensiMu.Lock()
	defer presensiMu.Unlock()

	if req.Type == "masuk" {
		var existingTime string
		if qErr := db.QueryRow(
			"SELECT time FROM attendance WHERE date = ? AND type = 'masuk' AND (user_id = ? OR LOWER(username) = LOWER(?)) ORDER BY id ASC LIMIT 1",
			dateStr, user.ID, user.Username,
		).Scan(&existingTime); qErr == nil {
			jsonResponse(w, map[string]string{
				"status":  "error",
				"message": fmt.Sprintf("Anda sudah mencatat presensi MASUK hari ini pukul %s WIB.", existingTime),
			}, http.StatusConflict)
			return
		}
	} else {
		var existingMasukTime string
		if qErr := db.QueryRow(
			"SELECT time FROM attendance WHERE date = ? AND type = 'masuk' AND (user_id = ? OR LOWER(username) = LOWER(?)) ORDER BY id ASC LIMIT 1",
			dateStr, user.ID, user.Username,
		).Scan(&existingMasukTime); qErr != nil {
			jsonResponse(w, map[string]string{
				"status":  "error",
				"message": "Anda belum mencatat presensi MASUK hari ini. Silakan presensi Masuk terlebih dahulu.",
			}, http.StatusBadRequest)
			return
		}
		var existingPulangTime string
		if qErr := db.QueryRow(
			"SELECT time FROM attendance WHERE date = ? AND type = 'pulang' AND (user_id = ? OR LOWER(username) = LOWER(?)) ORDER BY id ASC LIMIT 1",
			dateStr, user.ID, user.Username,
		).Scan(&existingPulangTime); qErr == nil {
			jsonResponse(w, map[string]string{
				"status":  "error",
				"message": fmt.Sprintf("Anda sudah mencatat presensi PULANG hari ini pukul %s WIB.", existingPulangTime),
			}, http.StatusConflict)
			return
		}
	}

	res, err := db.Exec(`INSERT INTO attendance (user_id, username, cashier_name, type, date, time, notes, device_info, created_at, sync_status) 
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending')`,
		user.ID, user.Username, cashierName, req.Type, dateStr, timeStr, req.Notes, req.DeviceInfo, createdAtStr)
	if err != nil {
		logError("handleRecordPresensi", err)
		jsonResponse(w, map[string]string{"status": "error", "message": "Gagal menyimpan data presensi ke database"}, 500)
		return
	}

	newID, _ := res.LastInsertId()

	// Broadcast attendance event to all live displays (Presensi dynamic QR screen, POS screen, etc)
	wsBroadcast(WSMessage{
		Type: "attendance_recorded",
		Data: map[string]interface{}{
			"id":           newID,
			"cashier_name": cashierName,
			"username":     user.Username,
			"type":         req.Type,
			"date":         dateStr,
			"time":         timeStr,
			"notes":        req.Notes,
		},
	})

	// Async trigger cloud sync if online
	go DoSync()

	jsonResponse(w, map[string]interface{}{
		"status":       "ok",
		"id":           newID,
		"message":      "Presensi berhasil dicatat",
		"cashier_name": cashierName,
		"username":     user.Username,
		"type":         req.Type,
		"date":         dateStr,
		"time":         timeStr,
	}, 200)
}

func handleGetPresensiQRToken(w http.ResponseWriter, r *http.Request) {
	nowSec := time.Now().Unix()
	window := nowSec / 30
	secondsLeft := 30 - (nowSec % 30)
	token := computePresensiQRToken(window)

	var publicURL string
	db.QueryRow("SELECT value FROM settings WHERE key='public_presensi_url'").Scan(&publicURL)
	if publicURL == "" || strings.Contains(publicURL, "localhost") || strings.Contains(publicURL, "127.0.0.1") {
		publicURL = "http://" + r.Host
	}

	jsonResponse(w, map[string]interface{}{
		"status":       "ok",
		"token":        token,
		"expires_in":   secondsLeft,
		"rotation_sec": 30,
		"server_time":  nowWIB().Format("15:04:05"),
		"public_url":   publicURL,
	}, 200)
}

func handleGetPresensiToday(w http.ResponseWriter, r *http.Request) {
	todayStr := nowWIB().Format("2006-01-02")
	rows, err := db.Query(`SELECT id, user_id, username, cashier_name, type, date, time, notes, created_at 
		FROM attendance WHERE date = ? ORDER BY id DESC LIMIT 50`, todayStr)
	if err != nil {
		logError("handleGetPresensiToday", err)
		jsonResponse(w, map[string]interface{}{"list": []AttendanceRecord{}, "total": 0, "masuk": 0, "pulang": 0}, 200)
		return
	}
	defer rows.Close()

	isStaff := requireAuth(r, "")
	var list []AttendanceRecord
	for rows.Next() {
		var a AttendanceRecord
		var uID sql.NullInt64
		if err := rows.Scan(&a.ID, &uID, &a.Username, &a.CashierName, &a.Type, &a.Date, &a.Time, &a.Notes, &a.CreatedAt); err == nil {
			if isStaff {
				if uID.Valid {
					a.UserID = int(uID.Int64)
				}
			} else {
				a.UserID = 0
				a.Notes = ""
				a.DeviceInfo = ""
			}
			list = append(list, a)
		}
	}
	if list == nil {
		list = []AttendanceRecord{}
	}

	var totalToday, masukToday, pulangToday int
	db.QueryRow("SELECT COUNT(*) FROM attendance WHERE date = ?", todayStr).Scan(&totalToday)
	db.QueryRow("SELECT COUNT(*) FROM attendance WHERE date = ? AND type = 'masuk'", todayStr).Scan(&masukToday)
	db.QueryRow("SELECT COUNT(*) FROM attendance WHERE date = ? AND type = 'pulang'", todayStr).Scan(&pulangToday)

	jsonResponse(w, map[string]interface{}{
		"status": "ok",
		"date":   todayStr,
		"total":  totalToday,
		"masuk":  masukToday,
		"pulang": pulangToday,
		"list":   list,
	}, 200)
}

func handleGetPresensiList(w http.ResponseWriter, r *http.Request) {
	if !requireAuth(r, "admin") {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}

	dateParam := strings.TrimSpace(r.URL.Query().Get("date"))
	typeParam := strings.TrimSpace(r.URL.Query().Get("type"))
	userParam := strings.TrimSpace(r.URL.Query().Get("username"))

	query := "SELECT id, user_id, username, cashier_name, type, date, time, notes, device_info, created_at FROM attendance WHERE 1=1"
	var args []interface{}

	if dateParam != "" {
		query += " AND date = ?"
		args = append(args, dateParam)
	}
	if typeParam != "" && typeParam != "all" {
		query += " AND type = ?"
		args = append(args, typeParam)
	}
	if userParam != "" {
		query += " AND (LOWER(username) = LOWER(?) OR LOWER(cashier_name) = LOWER(?))"
		args = append(args, userParam, userParam)
	}

	query += " ORDER BY id DESC LIMIT 200"

	rows, err := db.Query(query, args...)
	if err != nil {
		logError("handleGetPresensiList", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	defer rows.Close()

	var list []AttendanceRecord
	for rows.Next() {
		var a AttendanceRecord
		var uID sql.NullInt64
		if err := rows.Scan(&a.ID, &uID, &a.Username, &a.CashierName, &a.Type, &a.Date, &a.Time, &a.Notes, &a.DeviceInfo, &a.CreatedAt); err == nil {
			if uID.Valid {
				a.UserID = int(uID.Int64)
			}
			list = append(list, a)
		}
	}
	if list == nil {
		list = []AttendanceRecord{}
	}

	// Stats for today
	todayStr := nowWIB().Format("2006-01-02")
	var totalToday, masukToday, pulangToday int
	db.QueryRow("SELECT COUNT(*) FROM attendance WHERE date = ?", todayStr).Scan(&totalToday)
	db.QueryRow("SELECT COUNT(*) FROM attendance WHERE date = ? AND type = 'masuk'", todayStr).Scan(&masukToday)
	db.QueryRow("SELECT COUNT(*) FROM attendance WHERE date = ? AND type = 'pulang'", todayStr).Scan(&pulangToday)

	jsonResponse(w, map[string]interface{}{
		"status":      "ok",
		"data":        list,
		"today_date":  todayStr,
		"total_today": totalToday,
		"masuk_today": masukToday,
		"pulang_today": pulangToday,
	}, 200)
}

// ==========================================
// Mobile App Online Orders & Stock Reservation
// ==========================================

type MobileOrderItemReq struct {
	ProductID   int    `json:"product_id"`
	Qty         int    `json:"qty"`
	ShopperNote string `json:"shopper_note"`
}

type MobileOrderReq struct {
	MemberID        string               `json:"member_id"`
	CustomerName    string               `json:"customer_name"`
	CustomerPhone   string               `json:"customer_phone"`
	FulfillmentType string               `json:"fulfillment_type"` // 'delivery' | 'pickup'
	AddressText     string               `json:"address_text"`
	DeliveryLat     float64              `json:"delivery_lat,omitempty"`
	DeliveryLng     float64              `json:"delivery_lng,omitempty"`
	InfaqAmount     int                  `json:"infaq_amount"`
	VoucherDiscount int                  `json:"voucher_discount"`
	DeliveryFee     int                  `json:"delivery_fee"`
	PaymentMethod   string               `json:"payment_method"`   // 'qris', 'va', 'cod'
	ShopperNotes    string               `json:"shopper_notes"`
	PushToken       string               `json:"push_token"`
	Items           []MobileOrderItemReq `json:"items"`
}

const (
	defaultStoreLat      = -6.4042  // Masjid Jami' Baiturrahman (Jl. Tole Iskandar KM. 3, Sukmajaya, Depok)
	defaultStoreLng      = 106.8415 // Masjid Jami' Baiturrahman
	defaultMaxDeliveryKm = 2.0      // Maksimal jangkauan kurir antar (km)
)

// haversineKm computes great-circle distance in kilometers between two GPS points.
func haversineKm(lat1, lng1, lat2, lng2 float64) float64 {
	const earthRadiusKm = 6371.0
	dLat := (lat2 - lat1) * math.Pi / 180.0
	dLng := (lng2 - lng1) * math.Pi / 180.0
	rLat1 := lat1 * math.Pi / 180.0
	rLat2 := lat2 * math.Pi / 180.0

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Cos(rLat1)*math.Cos(rLat2)*math.Sin(dLng/2)*math.Sin(dLng/2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
	return earthRadiusKm * c
}

// getStoreDeliveryConfig reads store GPS coordinates & max delivery radius from settings with safe fallbacks.
func getStoreDeliveryConfig() (lat, lng, maxKm float64) {
	lat, lng, maxKm = defaultStoreLat, defaultStoreLng, defaultMaxDeliveryKm
	if db == nil {
		return
	}
	rows, err := db.Query("SELECT key, value FROM settings WHERE key IN ('store_lat', 'store_lng', 'max_delivery_km')")
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			continue
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			continue
		}
		switch k {
		case "store_lat":
			if parsed >= -90 && parsed <= 90 && parsed != 0 {
				lat = parsed
			}
		case "store_lng":
			if parsed >= -180 && parsed <= 180 && parsed != 0 {
				lng = parsed
			}
		case "max_delivery_km":
			if parsed > 0 {
				maxKm = parsed
			}
		}
	}
	return
}

type MobileOrderPayReq struct {
	OrderNo           string `json:"order_no"`
	OrderID           string `json:"order_id"`
	StatusCode        string `json:"status_code"`
	GrossAmount       string `json:"gross_amount"`
	SignatureKey      string `json:"signature_key"`
	TransactionStatus string `json:"transaction_status"`
	PaymentMethod     string `json:"payment_method"`
}

func getPaymentWebhookSecret() string {
	if s := strings.TrimSpace(os.Getenv("PAYMENT_WEBHOOK_SECRET")); s != "" {
		return s
	}
	if s := strings.TrimSpace(os.Getenv("MIDTRANS_SERVER_KEY")); s != "" {
		return s
	}
	return ""
}

func verifyPaymentAuth(r *http.Request, rawBody []byte, req MobileOrderPayReq) bool {
	secret := getPaymentWebhookSecret()
	if secret == "" {
		return false
	}

	// 1. Direct Secret Token Header (X-Payment-Secret or X-Api-Key)
	clientSecret := r.Header.Get("X-Payment-Secret")
	if clientSecret == "" {
		clientSecret = r.Header.Get("X-Api-Key")
	}
	if clientSecret != "" && subtle.ConstantTimeCompare([]byte(clientSecret), []byte(secret)) == 1 {
		return true
	}

	// 2. Bearer Token Header (Authorization: Bearer <secret>)
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		token := strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		if subtle.ConstantTimeCompare([]byte(token), []byte(secret)) == 1 {
			return true
		}
	}

	// 3. HMAC-SHA256 Header (X-Signature or X-Hub-Signature-256)
	clientSig := strings.TrimSpace(r.Header.Get("X-Signature"))
	if clientSig == "" {
		clientSig = strings.TrimSpace(r.Header.Get("X-Hub-Signature-256"))
	}
	if strings.HasPrefix(clientSig, "sha256=") {
		clientSig = strings.TrimPrefix(clientSig, "sha256=")
	}
	if clientSig != "" && len(rawBody) > 0 {
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write(rawBody)
		expectedSig := hex.EncodeToString(mac.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(clientSig)), []byte(strings.ToLower(expectedSig))) == 1 {
			return true
		}
	}

	// 4. Midtrans SHA512 Signature Key (order_id + status_code + gross_amount + ServerKey)
	if req.SignatureKey != "" && req.OrderID != "" && req.StatusCode != "" && req.GrossAmount != "" {
		toHash := req.OrderID + req.StatusCode + req.GrossAmount + secret
		h := sha512.New()
		h.Write([]byte(toHash))
		expectedHash := hex.EncodeToString(h.Sum(nil))
		if subtle.ConstantTimeCompare([]byte(strings.ToLower(req.SignatureKey)), []byte(strings.ToLower(expectedHash))) == 1 {
			return true
		}
	}

	return false
}

var (
	lazyCleanupMu   sync.Mutex
	lastLazyCleanup time.Time
)

func parseExpiresAt(raw any) (time.Time, error) {
	switch v := raw.(type) {
	case time.Time:
		return v.UTC(), nil
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return time.Time{}, fmt.Errorf("empty expires_at")
		}
		if strings.Contains(s, "T") {
			if t, err := time.Parse(time.RFC3339, s); err == nil {
				return t.UTC(), nil
			}
			clean := strings.TrimSuffix(s, "Z")
			if t, err := time.Parse("2006-01-02T15:04:05", clean); err == nil {
				return t.UTC(), nil
			}
		}
		// Plain "YYYY-MM-DD HH:MM:SS" is stored in UTC by handleMobileCreateOrder.
		if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
			return t.UTC(), nil
		}
		return time.Time{}, fmt.Errorf("unparseable expires_at: %q", s)
	case []byte:
		return parseExpiresAt(string(v))
	default:
		return time.Time{}, fmt.Errorf("unsupported expires_at type %T", raw)
	}
}

func maybeCleanupExpiredOrders() {
	if db == nil {
		return
	}
	lazyCleanupMu.Lock()
	if time.Since(lastLazyCleanup) < 30*time.Second {
		lazyCleanupMu.Unlock()
		return
	}
	lastLazyCleanup = time.Now()
	lazyCleanupMu.Unlock()

	if _, err := CancelExpiredOrders(); err != nil {
		logError("maybeCleanupExpiredOrders", err)
	}
}

func cancelOnlineOrderInTx(sqlTx *sql.Tx, orderNo string, wasPaid bool, actor string, nowStr string) error {
	rows, err := sqlTx.Query("SELECT product_id, qty FROM online_order_items WHERE order_no = ?", orderNo)
	if err != nil {
		return err
	}
	type itemQty struct{ pid, qty int }
	var items []itemQty
	for rows.Next() {
		var it itemQty
		if err := rows.Scan(&it.pid, &it.qty); err == nil {
			items = append(items, it)
		}
	}
	rows.Close()

	if wasPaid {
		for _, it := range items {
			var curStock int
			if err := sqlTx.QueryRow("SELECT stock FROM products WHERE id = ?", it.pid).Scan(&curStock); err != nil {
				continue
			}
			if _, err := sqlTx.Exec("UPDATE products SET stock = stock + ?, sync_status = 'pending' WHERE id = ?", it.qty, it.pid); err != nil {
				return err
			}
			sqlTx.Exec(`INSERT INTO inventory_movements (product_id, movement_type, quantity, stock_before, stock_after, reference_type, reference_id, source, reason, user, created_at, sync_status)
				VALUES (?, 'online_cancel_reversal', ?, ?, ?, 'online_order', ?, 'online_cancel', 'Online Order Cancelled Refund', ?, ?, 'pending')`,
				it.pid, it.qty, curStock, curStock+it.qty, orderNo, actor, nowStr)
		}
		var txGrandTotal int
		var txMemberID sql.NullString
		var txShiftID sql.NullInt64
		var txPayment string
		if err := sqlTx.QueryRow("SELECT grand_total, member_id, shift_id, payment FROM transactions WHERE tx_id = ? AND status = 'completed'", orderNo).
			Scan(&txGrandTotal, &txMemberID, &txShiftID, &txPayment); err == nil {
			res, uErr := sqlTx.Exec("UPDATE transactions SET status = 'voided', notes = CASE WHEN COALESCE(notes,'')='' THEN 'cancelled online order' ELSE notes || ' | cancelled online order' END, sync_status = 'pending' WHERE tx_id = ? AND status = 'completed'", orderNo)
			if uErr == nil {
				if aff, _ := res.RowsAffected(); aff == 1 {
					if txMemberID.Valid && strings.TrimSpace(txMemberID.String) != "" {
						sqlTx.Exec("UPDATE members SET points = MAX(0, points - ?), sync_status = 'pending' WHERE member_id = ?", txGrandTotal/1000, txMemberID.String)
					}
					if txShiftID.Valid && txShiftID.Int64 > 0 {
						sqlTx.Exec("UPDATE shifts SET total_sales = MAX(0, total_sales - ?), total_tx = MAX(0, total_tx - 1), sync_status = 'pending' WHERE id = ?", txGrandTotal, txShiftID.Int64)
						if strings.ToUpper(txPayment) == "CASH" {
							sqlTx.Exec("UPDATE shifts SET cash_sales = MAX(0, cash_sales - ?) WHERE id = ?", txGrandTotal, txShiftID.Int64)
						}
					}
				}
			}
		}
		_, err = sqlTx.Exec("UPDATE online_orders SET status = 'cancelled', payment_status = 'refunded', updated_at = ?, sync_status = 'pending' WHERE order_no = ?", nowStr, orderNo)
		return err
	}

	for _, it := range items {
		if _, err := sqlTx.Exec("UPDATE products SET reserved_stock = MAX(0, COALESCE(reserved_stock, 0) - ?), sync_status = 'pending' WHERE id = ?", it.qty, it.pid); err != nil {
			return err
		}
	}
	_, err = sqlTx.Exec("UPDATE online_orders SET status = 'cancelled', payment_status = 'cancelled', updated_at = ?, sync_status = 'pending' WHERE order_no = ?", nowStr, orderNo)
	return err
}

func handleMobileCreateOrder(w http.ResponseWriter, r *http.Request) {
	maybeCleanupExpiredOrders()

	var req MobileOrderReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}

	if len(req.Items) == 0 {
		jsonResponse(w, map[string]string{"error": "Keranjang belanja kosong"}, 400)
		return
	}
	if req.InfaqAmount < 0 {
		jsonResponse(w, map[string]string{"error": "Nominal infaq tidak boleh negatif"}, 400)
		return
	}
	if req.VoucherDiscount < 0 {
		jsonResponse(w, map[string]string{"error": "Diskon voucher tidak valid"}, 400)
		return
	}
	if req.VoucherDiscount > 0 {
		jsonResponse(w, map[string]interface{}{
			"error": "Kode voucher belum tersedia atau tidak valid",
			"code":  "VOUCHER_NOT_SUPPORTED",
		}, 400)
		return
	}

	isStaffCaller, callerMID, callerPhone, callerOK := getMobileCaller(r)
	if callerOK && !isStaffCaller {
		req.MemberID = callerMID
		if strings.TrimSpace(req.CustomerPhone) == "" {
			req.CustomerPhone = callerPhone
		}
	} else if !callerOK {
		req.MemberID = ""
	}
	if strings.TrimSpace(req.CustomerPhone) != "" {
		req.CustomerPhone = normalizeMobilePhone(req.CustomerPhone)
	}

	fulfillmentType := strings.TrimSpace(strings.ToLower(req.FulfillmentType))
	if fulfillmentType == "" {
		fulfillmentType = "delivery"
	}

	var distanceKm float64
	if fulfillmentType == "delivery" {
		if req.DeliveryLat == 0 && req.DeliveryLng == 0 {
			jsonResponse(w, map[string]interface{}{
				"error": "Lokasi GPS pengantaran wajib diaktifkan untuk layanan antar. Silakan deteksi lokasi GPS Anda atau pilih Ambil di Toko (Pickup).",
				"code":  "GPS_REQUIRED",
			}, 400)
			return
		}
		if req.DeliveryLat < -90 || req.DeliveryLat > 90 || req.DeliveryLng < -180 || req.DeliveryLng > 180 {
			jsonResponse(w, map[string]interface{}{
				"error": "Koordinat GPS pengantaran tidak valid",
				"code":  "INVALID_COORDINATES",
			}, 400)
			return
		}
		storeLat, storeLng, maxKm := getStoreDeliveryConfig()
		distanceKm = haversineKm(storeLat, storeLng, req.DeliveryLat, req.DeliveryLng)
		if distanceKm > maxKm {
			roundedDist := math.Round(distanceKm*100) / 100
			jsonResponse(w, map[string]interface{}{
				"error":           fmt.Sprintf("Maaf, alamat Anda berjarak %.2f km (di luar jangkauan antar maksimal %.1f km dari BMart). Silakan pilih Ambil di Toko (Pickup).", roundedDist, maxKm),
				"code":            "OUT_OF_DELIVERY_RANGE",
				"distance_km":     roundedDist,
				"max_delivery_km": maxKm,
			}, 400)
			return
		}
	}

	// Generate Order ID YMB-YYYYMMDD-XXX
	now := nowWIB()
	orderNo := fmt.Sprintf("YMB-%s-%s", now.Format("20060102"), strings.ToUpper(generateID("", 2)))
	expiresAt := now.Add(15 * time.Minute)

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	sqlTx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("handleMobileCreateOrder begin", err)
		jsonResponse(w, map[string]string{"error": "Gagal memulai transaksi database"}, 500)
		return
	}
	defer sqlTx.Rollback()

	itemsSubtotal := 0
	type orderItemRecord struct {
		ProductID   int
		Name        string
		Price       int
		Qty         int
		Subtotal    int
		ShopperNote string
	}
	var reservedItems []orderItemRecord

	for _, it := range req.Items {
		if it.Qty <= 0 {
			jsonResponse(w, map[string]string{"error": "Jumlah produk harus lebih dari 0"}, 400)
			return
		}
		var p Product
		err := sqlTx.QueryRow("SELECT id, name, price, promo_price, promo_active, stock, COALESCE(reserved_stock, 0), min_stock FROM products WHERE id=? AND active=1", it.ProductID).
			Scan(&p.ID, &p.Name, &p.Price, &p.PromoPrice, &p.PromoActive, &p.Stock, &p.ReservedStock, &p.MinStock)
		if err != nil {
			jsonResponse(w, map[string]interface{}{
				"error":      fmt.Sprintf("Produk ID %d tidak ditemukan atau tidak aktif", it.ProductID),
				"product_id": it.ProductID,
			}, 404)
			return
		}

		// Guard: Check if product is locked in an active stock opname session
		var opnameCount int
		errOp := sqlTx.QueryRow(`SELECT COUNT(*) FROM stock_opname_items soi 
			JOIN stock_opname_sessions sos ON soi.session_id = sos.id 
			WHERE sos.status = 'open' AND soi.product_id = ?`, it.ProductID).Scan(&opnameCount)
		if errOp == nil && opnameCount > 0 {
			jsonResponse(w, map[string]interface{}{
				"error":      fmt.Sprintf("Produk %s sedang dalam proses Stock Opname dan tidak dapat dipesan", p.Name),
				"product_id": p.ID,
			}, 409)
			return
		}

		// ATOMIC RESERVATION CHECK
		// Online stock availability = stock - reserved_stock - min_stock >= it.Qty
		res, err := sqlTx.Exec(`UPDATE products 
			SET reserved_stock = COALESCE(reserved_stock, 0) + ?, sync_status = 'pending'
			WHERE id = ? AND (stock - COALESCE(reserved_stock, 0) - COALESCE(min_stock, 0)) >= ?`,
			it.Qty, it.ProductID, it.Qty)

		if err != nil {
			logError("handleMobileCreateOrder update reserved_stock", err)
			jsonResponse(w, map[string]string{"error": "Gagal mengalokasikan stok produk"}, 500)
			return
		}

		rowsAff, _ := res.RowsAffected()
		if rowsAff == 0 {
			// RACE CONDITION PREVENTED!
			availableOnline := p.Stock - p.ReservedStock - p.MinStock
			if availableOnline < 0 {
				availableOnline = 0
			}
			jsonResponse(w, map[string]interface{}{
				"error":            fmt.Sprintf("Stok %s tidak mencukupi untuk pemesanan online (sisa online: %d, diminta: %d)", p.Name, availableOnline, it.Qty),
				"product_id":       p.ID,
				"available_online": availableOnline,
			}, 409)
			return
		}

		effectivePrice := p.Price
		if p.PromoActive == 1 && p.PromoPrice > 0 {
			effectivePrice = p.PromoPrice
		}
		itemSub := effectivePrice * it.Qty
		itemsSubtotal += itemSub

		reservedItems = append(reservedItems, orderItemRecord{
			ProductID:   p.ID,
			Name:        p.Name,
			Price:       effectivePrice,
			Qty:         it.Qty,
			Subtotal:    itemSub,
			ShopperNote: it.ShopperNote,
		})
	}

	if len(reservedItems) == 0 {
		jsonResponse(w, map[string]string{"error": "Tidak ada produk valid yang dipesan"}, 400)
		return
	}

	// Free delivery (Rp 0)
	deliveryFee := 0

	voucherDiscount := 0
	infaqAmount := req.InfaqAmount
	grandTotal := itemsSubtotal + deliveryFee - voucherDiscount + infaqAmount
	if grandTotal < 0 {
		grandTotal = 0
	}

	paymentMethod := strings.ToLower(strings.TrimSpace(req.PaymentMethod))
	if paymentMethod == "" {
		paymentMethod = "qris"
	}
	if paymentMethod != "qris" {
		jsonResponse(w, map[string]string{
			"error": "Metode pembayaran hanya menerima QRIS (pembayaran tunai/COD dinonaktifkan).",
			"code":  "PAYMENT_METHOD_NOT_ALLOWED",
		}, 400)
		return
	}

	initialStatus := "pending_payment"
	initialPaymentStatus := "unpaid"

	// Resolve courier defaults from settings using sqlTx (avoid single-conn SQLite deadlock)
	driverName := "Kurir BMart"
	driverPhone := ""
	var cfgCourierName, cfgCourierPhone, cfgStorePhone string
	if sqlTx.QueryRow("SELECT value FROM settings WHERE key='courier_name'").Scan(&cfgCourierName) == nil && strings.TrimSpace(cfgCourierName) != "" {
		driverName = strings.TrimSpace(cfgCourierName)
	}
	if sqlTx.QueryRow("SELECT value FROM settings WHERE key='courier_phone'").Scan(&cfgCourierPhone) == nil && strings.TrimSpace(cfgCourierPhone) != "" {
		driverPhone = strings.TrimSpace(cfgCourierPhone)
	} else if sqlTx.QueryRow("SELECT value FROM settings WHERE key='store_phone'").Scan(&cfgStorePhone) == nil && strings.TrimSpace(cfgStorePhone) != "" {
		driverPhone = strings.TrimSpace(cfgStorePhone)
	}

	// Insert into online_orders
	orderRes, err := sqlTx.Exec(`INSERT INTO online_orders (
		order_no, member_id, customer_name, customer_phone, fulfillment_type, 
		address_text, delivery_lat, delivery_lng, status, items_subtotal, delivery_fee, discount_amount, 
		infaq_amount, total_amount, payment_method, payment_status, shopper_notes,
		driver_name, driver_phone, eta_minutes, expires_at, created_at, updated_at, sync_status, push_token
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 15, ?, ?, ?, 'pending', ?)`,
		orderNo, req.MemberID, req.CustomerName, req.CustomerPhone, fulfillmentType,
		req.AddressText, req.DeliveryLat, req.DeliveryLng, initialStatus, itemsSubtotal, deliveryFee, voucherDiscount,
		infaqAmount, grandTotal, paymentMethod, initialPaymentStatus, req.ShopperNotes,
		driverName, driverPhone,
		expiresAt.UTC().Format(time.RFC3339), now.Format("2006-01-02 15:04:05"), now.Format("2006-01-02 15:04:05"),
		req.PushToken,
	)
	if err != nil {
		logError("handleMobileCreateOrder insert order", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan pesanan online"}, 500)
		return
	}

	orderID, _ := orderRes.LastInsertId()

	if strings.TrimSpace(req.PushToken) != "" && strings.TrimSpace(req.CustomerPhone) != "" {
		sqlTx.Exec(`INSERT OR REPLACE INTO customer_push_tokens (customer_phone, push_token, device_name, updated_at) 
			VALUES (?, ?, 'Mobile App', ?)`,
			strings.TrimSpace(req.CustomerPhone), strings.TrimSpace(req.PushToken), now.Format("2006-01-02 15:04:05"))
	}

	// Insert into online_order_items
	for _, item := range reservedItems {
		_, err = sqlTx.Exec(`INSERT INTO online_order_items (order_id, order_no, product_id, product_name, price, qty, subtotal, shopper_note) 
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			orderID, orderNo, item.ProductID, item.Name, item.Price, item.Qty, item.Subtotal, item.ShopperNote)
		if err != nil {
			logError("handleMobileCreateOrder insert order item", err)
			jsonResponse(w, map[string]string{"error": "Gagal menyimpan item pesanan"}, 500)
			return
		}
	}

	if err := sqlTx.Commit(); err != nil {
		logError("handleMobileCreateOrder commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyelesaikan pemesanan"}, 500)
		return
	}

	go TriggerSync()

	// WebSocket broadcast to physical store cashiers
	wsBroadcast(WSMessage{
		Type: "NEW_ONLINE_ORDER",
		Data: map[string]interface{}{
			"order_no":       orderNo,
			"customer_name":  req.CustomerName,
			"customer_phone": req.CustomerPhone,
			"total_amount":   grandTotal,
			"status":         initialStatus,
			"payment_method": paymentMethod,
			"items_count":    len(reservedItems),
			"expires_at":     expiresAt.Format(time.RFC3339),
		},
	})

	orderToken := generateOrderToken(orderNo)
	jsonResponse(w, map[string]interface{}{
		"success":          true,
		"order_no":         orderNo,
		"order_id":         orderID,
		"order_token":      orderToken,
		"items_subtotal":   itemsSubtotal,
		"delivery_fee":     deliveryFee,
		"discount_amount":  voucherDiscount,
		"infaq_amount":     infaqAmount,
		"total_amount":     grandTotal,
		"distance_km":      math.Round(distanceKm*100) / 100,
		"fulfillment_type": fulfillmentType,
		"status":           initialStatus,
		"payment_status":   initialPaymentStatus,
		"payment_method":   paymentMethod,
		"expires_at":       expiresAt.Format(time.RFC3339),
		"message":          "Stok berhasil di-reserve. Selesaikan pembayaran dalam 15 menit.",
	}, 201)
}

func handleMobilePayOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", 405)
		return
	}

	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Gagal membaca body request"}, 400)
		return
	}

	var req MobileOrderPayReq
	if err := json.Unmarshal(rawBody, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format JSON tidak valid"}, 400)
		return
	}

	orderNo := strings.TrimSpace(req.OrderNo)
	if orderNo == "" {
		orderNo = strings.TrimSpace(req.OrderID)
	}
	if orderNo == "" {
		jsonResponse(w, map[string]string{"error": "order_no atau order_id wajib diisi"}, 400)
		return
	}

	// SECURITY: Verify HMAC signature or payment secret
	if !verifyPaymentAuth(r, rawBody, req) {
		logError("handleMobilePayOrder unauthorized", fmt.Errorf("akses ditolak untuk order %s dari IP %s", orderNo, r.RemoteAddr))
		jsonResponse(w, map[string]string{
			"error": "Akses ditolak: Verifikasi signature atau token autentikasi pembayaran tidak valid",
		}, 401)
		return
	}

	// Handle Gateway Cancel / Expire webhook events
	if req.TransactionStatus == "cancel" || req.TransactionStatus == "expire" || req.TransactionStatus == "deny" {
		checkoutMu.Lock()
		defer checkoutMu.Unlock()

		var currentStatus string
		if err := db.QueryRow("SELECT status FROM online_orders WHERE order_no = ?", orderNo).Scan(&currentStatus); err == nil && currentStatus == "pending_payment" {
			type releaseItem struct{ pid, qty int }
			var toRelease []releaseItem
			rows, _ := db.Query("SELECT product_id, qty FROM online_order_items WHERE order_no = ?", orderNo)
			if rows != nil {
				for rows.Next() {
					var it releaseItem
					if err := rows.Scan(&it.pid, &it.qty); err == nil {
						toRelease = append(toRelease, it)
					}
				}
				rows.Close()
			}
			for _, it := range toRelease {
				db.Exec("UPDATE products SET reserved_stock = MAX(0, COALESCE(reserved_stock, 0) - ?), sync_status = 'pending' WHERE id = ?", it.qty, it.pid)
			}
			now := nowWIB()
			db.Exec("UPDATE online_orders SET status = 'cancelled', payment_status = ?, updated_at = ?, sync_status = 'pending' WHERE order_no = ?",
				req.TransactionStatus, now.Format("2006-01-02 15:04:05"), orderNo)
			wsBroadcast(WSMessage{
				Type: "ONLINE_ORDER_CANCELLED",
				Data: map[string]interface{}{"order_no": orderNo, "status": "cancelled", "reason": req.TransactionStatus},
			})
		}
		jsonResponse(w, map[string]interface{}{
			"success":  true,
			"order_no": orderNo,
			"status":   "cancelled",
			"message":  "Status pesanan dibatalkan sesuai notifikasi gateway",
		}, 200)
		return
	}

	// If gateway status is pending (e.g. Midtrans pending payment notification), acknowledge without stock commit
	if req.TransactionStatus == "pending" {
		jsonResponse(w, map[string]interface{}{
			"success":  true,
			"order_no": orderNo,
			"status":   "pending_payment",
			"message":  "Menunggu penyelesaian pembayaran oleh pelanggan",
		}, 200)
		return
	}

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	sqlTx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("handleMobilePayOrder begin", err)
		jsonResponse(w, map[string]string{"error": "Gagal memulai transaksi"}, 500)
		return
	}
	defer sqlTx.Rollback()

	var orderID int
	var customerName, customerPhone, memberID, paymentMethod string
	var totalAmount, itemsSubtotal, discountAmount, infaqAmount int
	var status string
	var expiresAt sql.NullString
	err = sqlTx.QueryRow(`SELECT id, customer_name, customer_phone, COALESCE(member_id, ''), payment_method, total_amount, items_subtotal, discount_amount, COALESCE(infaq_amount, 0), status, expires_at 
		FROM online_orders WHERE order_no = ?`, orderNo).
		Scan(&orderID, &customerName, &customerPhone, &memberID, &paymentMethod, &totalAmount, &itemsSubtotal, &discountAmount, &infaqAmount, &status, &expiresAt)

	if err != nil {
		jsonResponse(w, map[string]string{"error": "Pesanan tidak ditemukan"}, 404)
		return
	}

	if status == "paid" || status == "processing" || status == "ready" || status == "delivering" || status == "completed" {
		jsonResponse(w, map[string]interface{}{
			"success":  true,
			"order_no": orderNo,
			"status":   status,
			"message":  "Pesanan sudah dibayar sebelumnya",
		}, 200)
		return
	}

	if status == "cancelled" {
		jsonResponse(w, map[string]string{"error": "Pesanan sudah dibatalkan atau kadaluarsa"}, 400)
		return
	}

	now := nowWIB()
	nowStr := now.Format("2006-01-02 15:04:05")
	// Check expiration if order was still pending_payment (UTC-consistent)
	if expiresAt.Valid && expiresAt.String != "" {
		expTime, parseErr := parseExpiresAt(expiresAt.String)
		if parseErr == nil && time.Now().UTC().After(expTime) {
			// Auto-cancel and release reserved stock
			rows, _ := sqlTx.Query("SELECT product_id, qty FROM online_order_items WHERE order_no = ?", orderNo)
			type relItem struct{ pid, qty int }
			var relItems []relItem
			if rows != nil {
				for rows.Next() {
					var it relItem
					if err := rows.Scan(&it.pid, &it.qty); err == nil {
						relItems = append(relItems, it)
					}
				}
				rows.Close()
			}
			for _, it := range relItems {
				sqlTx.Exec("UPDATE products SET reserved_stock = MAX(0, COALESCE(reserved_stock, 0) - ?), sync_status = 'pending' WHERE id = ?", it.qty, it.pid)
			}
			sqlTx.Exec("UPDATE online_orders SET status = 'cancelled', payment_status = 'expired', updated_at = ?, sync_status = 'pending' WHERE id = ?",
				nowStr, orderID)
			sqlTx.Commit()

			wsBroadcast(WSMessage{
				Type: "ONLINE_ORDER_CANCELLED",
				Data: map[string]interface{}{"order_no": orderNo, "status": "cancelled", "reason": "expired"},
			})

			jsonResponse(w, map[string]string{"error": "Pesanan telah kadaluarsa (melewati batas waktu 15 menit) dan alokasi stok telah dilepas"}, 400)
			return
		}
	}

	// Fetch items to deduct stock
	rows, err := sqlTx.Query(`SELECT product_id, product_name, price, qty, subtotal FROM online_order_items WHERE order_no = ?`, orderNo)
	if err != nil {
		logError("handleMobilePayOrder query items", err)
		jsonResponse(w, map[string]string{"error": "Gagal membaca item pesanan"}, 500)
		return
	}
	defer rows.Close()

	type paidItem struct {
		ProductID int
		Name      string
		Price     int
		Qty       int
		Subtotal  int
	}
	var items []paidItem
	for rows.Next() {
		var it paidItem
		if err := rows.Scan(&it.ProductID, &it.Name, &it.Price, &it.Qty, &it.Subtotal); err == nil {
			items = append(items, it)
		}
	}
	rows.Close()

	// Commit stock deductions: physical stock decreases (clamped >= 0), reserved stock decreases
	for _, it := range items {
		var currentStock int
		sqlTx.QueryRow("SELECT stock FROM products WHERE id = ?", it.ProductID).Scan(&currentStock)
		afterStock := currentStock - it.Qty
		if afterStock < 0 {
			afterStock = 0
		}

		sqlTx.Exec(`UPDATE products 
			SET stock = MAX(0, stock - ?), reserved_stock = MAX(0, COALESCE(reserved_stock, 0) - ?), sync_status = 'pending'
			WHERE id = ?`, it.Qty, it.Qty, it.ProductID)

		sqlTx.Exec(`INSERT INTO inventory_movements (product_id, movement_type, quantity, stock_before, stock_after, reference_type, reference_id, source, reason, user, created_at, sync_status)
			VALUES (?, 'online_sale', ?, ?, ?, 'online_order', ?, 'mobile_app', 'Online Order Payment Commit', 'Mobile App', ?, 'pending')`,
			it.ProductID, -it.Qty, currentStock, afterStock, orderNo, nowStr)

		sqlTx.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes)
			VALUES (?, ?, ?, ?, ?, 0, ?, 'Online Delivery')`,
			orderNo, it.ProductID, it.Name, it.Qty, it.Price, it.Subtotal)
	}
	if infaqAmount > 0 {
		sqlTx.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes)
			VALUES (?, 0, 'Infaq Kas Masjid', 1, ?, 0, ?, 'Infaq Kas Masjid')`,
			orderNo, infaqAmount, infaqAmount)
	}

	payLabel := strings.ToUpper(strings.TrimSpace(paymentMethod))
	if payLabel == "" {
		payLabel = "QRIS"
	}

	// Record in transactions table so it enters the physical store shift & sales report
	sqlTx.Exec(`INSERT OR IGNORE INTO transactions (tx_id, total, discount, tax, grand_total, payment, amount_paid, change_amount, customer_name, member_id, cashier, notes, status, created_at, sync_status)
		VALUES (?, ?, ?, 0, ?, ?, ?, 0, ?, ?, 'Online Mobile', 'Online Order App', 'completed', ?, 'pending')`,
		orderNo, itemsSubtotal, discountAmount, totalAmount, payLabel, totalAmount,
		customerName, nullStr(memberID), nowStr)

	// Credit member loyalty points for non-guest members
	if memberID != "" && !strings.HasPrefix(strings.ToUpper(memberID), "GUEST") && totalAmount >= 1000 {
		sqlTx.Exec("UPDATE members SET points = points + ?, sync_status = 'pending' WHERE member_id = ?", totalAmount/1000, memberID)
	}

	// Update online_orders status to paid
	sqlTx.Exec(`UPDATE online_orders 
		SET status = 'paid', payment_status = 'paid', updated_at = ?, sync_status = 'pending' WHERE id = ?`,
		nowStr, orderID)

	if err := sqlTx.Commit(); err != nil {
		logError("handleMobilePayOrder commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal memproses pembayaran"}, 500)
		return
	}

	TriggerSync()

	// WebSocket event to store cashiers
	wsBroadcast(WSMessage{
		Type: "ONLINE_ORDER_PAID",
		Data: map[string]interface{}{
			"order_no":      orderNo,
			"customer_name": customerName,
			"total_amount":  totalAmount,
			"status":        "paid",
		},
	})

	dispatchOrderStatusNotification(orderNo, "paid")

	jsonResponse(w, map[string]interface{}{
		"success":  true,
		"order_no": orderNo,
		"status":   "paid",
		"message":  "Pembayaran berhasil diverifikasi, pesanan diteruskan ke staf toko",
	}, 200)
}

func handleMobileCancelOrder(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OrderNo string `json:"order_no"`
	}
	if err := decodeJSON(w, r, &req); err != nil || strings.TrimSpace(req.OrderNo) == "" {
		jsonResponse(w, map[string]string{"error": "Order No wajib diisi"}, 400)
		return
	}
	orderNo := strings.TrimSpace(req.OrderNo)

	isStaff, callerMID, callerPhone, callerOK := getMobileCaller(r)
	orderTokOK := validateOrderToken(r.Header.Get("X-Order-Token"), orderNo)
	actor := "buyer"
	if isStaff {
		if _, sess := getSessionInfo(r); sess != nil && sess.username != "" {
			actor = sess.username
		} else {
			actor = "staff"
		}
	} else if !callerOK && !orderTokOK {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	sqlTx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("handleMobileCancelOrder begin", err)
		jsonResponse(w, map[string]string{"error": "Gagal memulai transaksi"}, 500)
		return
	}
	defer sqlTx.Rollback()

	var orderID int
	var status, payStatus, ordMemberID, ordPhone string
	err = sqlTx.QueryRow("SELECT id, status, COALESCE(payment_status, 'unpaid'), COALESCE(member_id, ''), COALESCE(customer_phone, '') FROM online_orders WHERE order_no = ?", orderNo).
		Scan(&orderID, &status, &payStatus, &ordMemberID, &ordPhone)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Pesanan tidak ditemukan"}, 404)
		return
	}

	if !isStaff && !orderTokOK {
		if ordMemberID != callerMID && normalizeMobilePhone(ordPhone) != callerPhone {
			jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
			return
		}
	}

	if status == "cancelled" || status == "completed" {
		jsonResponse(w, map[string]string{"error": fmt.Sprintf("Pesanan dengan status '%s' tidak dapat dibatalkan", status)}, 400)
		return
	}
	if status != "pending_payment" && !isStaff {
		jsonResponse(w, map[string]string{"error": fmt.Sprintf("Pesanan dengan status '%s' hanya dapat dibatalkan oleh kasir/admin toko", status)}, 403)
		return
	}

	nowStr := nowWIB().Format("2006-01-02 15:04:05")
	if err := cancelOnlineOrderInTx(sqlTx, orderNo, payStatus == "paid", actor, nowStr); err != nil {
		logError("handleMobileCancelOrder cancel", err)
		jsonResponse(w, map[string]string{"error": "Gagal membatalkan pesanan"}, 500)
		return
	}

	if err := sqlTx.Commit(); err != nil {
		logError("handleMobileCancelOrder commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan pembatalan pesanan"}, 500)
		return
	}

	go TriggerSync()
	wsBroadcast(WSMessage{
		Type: "ONLINE_ORDER_CANCELLED",
		Data: map[string]interface{}{
			"order_no": orderNo,
			"status":   "cancelled",
		},
	})
	wsBroadcast(WSMessage{
		Type: "ONLINE_ORDER_UPDATED",
		Data: map[string]interface{}{
			"order_no": orderNo,
			"status":   "cancelled",
		},
	})

	dispatchOrderStatusNotification(orderNo, "cancelled")

	jsonResponse(w, map[string]interface{}{
		"success":  true,
		"order_no": orderNo,
		"status":   "cancelled",
		"message":  "Pesanan dibatalkan dan alokasi stok telah dikembalikan",
	}, 200)
}

func handleMobileGetOrders(w http.ResponseWriter, r *http.Request) {
	maybeCleanupExpiredOrders()
	orderNo := strings.TrimSpace(r.URL.Query().Get("order_no"))
	phone := strings.TrimSpace(r.URL.Query().Get("phone"))
	memberID := strings.TrimSpace(r.URL.Query().Get("member_id"))

	isStaff, callerMID, callerPhone, callerOK := getMobileCaller(r)
	orderTokOK := orderNo != "" && validateOrderToken(r.Header.Get("X-Order-Token"), orderNo)
	if !callerOK && !orderTokOK {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}

	query := `SELECT id, order_no, member_id, customer_name, customer_phone, fulfillment_type, 
		address_text, COALESCE(delivery_lat, 0), COALESCE(delivery_lng, 0), status, items_subtotal, delivery_fee, discount_amount, infaq_amount, 
		total_amount, payment_method, payment_status, shopper_notes, driver_name, driver_phone, 
		eta_minutes, expires_at, created_at FROM online_orders WHERE 1=1`
	var args []interface{}

	if isStaff {
		if orderNo != "" {
			query += " AND order_no = ?"
			args = append(args, orderNo)
		} else if phone != "" && memberID != "" {
			norm := normalizeMobilePhone(phone)
			query += " AND (member_id = ? OR REPLACE(REPLACE(REPLACE(customer_phone, '-', ''), ' ', ''), '+62', '0') = ?)"
			args = append(args, memberID, norm)
		} else if phone != "" {
			norm := normalizeMobilePhone(phone)
			query += " AND REPLACE(REPLACE(REPLACE(customer_phone, '-', ''), ' ', ''), '+62', '0') = ?"
			args = append(args, norm)
		} else if memberID != "" {
			query += " AND member_id = ?"
			args = append(args, memberID)
		}
	} else if orderTokOK && !callerOK {
		query += " AND order_no = ?"
		args = append(args, orderNo)
	} else {
		if orderNo != "" {
			var ordMem, ordPh string
			if err := db.QueryRow("SELECT COALESCE(member_id, ''), COALESCE(customer_phone, '') FROM online_orders WHERE order_no = ?", orderNo).Scan(&ordMem, &ordPh); err != nil {
				jsonResponse(w, []map[string]interface{}{}, 200)
				return
			}
			if !orderTokOK && ordMem != callerMID && normalizeMobilePhone(ordPh) != callerPhone {
				jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
				return
			}
			query += " AND order_no = ?"
			args = append(args, orderNo)
		} else {
			query += " AND (member_id = ? OR REPLACE(REPLACE(REPLACE(customer_phone, '-', ''), ' ', ''), '+62', '0') = ?)"
			args = append(args, callerMID, callerPhone)
		}
	}

	query += " ORDER BY id DESC LIMIT 50"

	rows, err := db.Query(query, args...)
	if err != nil {
		logError("handleMobileGetOrders", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	type orderRow struct {
		id, itemsSubtotal, deliveryFee, discountAmount, infaqAmount, totalAmount, etaMinutes int
		ordNo, memID, custName, custPhone, fulfill, addr, status, payMethod, payStatus, shopperNotes, driverName, driverPhone string
		delivLat, delivLng float64
		expiresAt, createdAt sql.NullString
	}
	var orderRows []orderRow
	for rows.Next() {
		var o orderRow
		rows.Scan(&o.id, &o.ordNo, &o.memID, &o.custName, &o.custPhone, &o.fulfill, &o.addr, &o.delivLat, &o.delivLng, &o.status,
			&o.itemsSubtotal, &o.deliveryFee, &o.discountAmount, &o.infaqAmount, &o.totalAmount,
			&o.payMethod, &o.payStatus, &o.shopperNotes, &o.driverName, &o.driverPhone, &o.etaMinutes,
			&o.expiresAt, &o.createdAt)
		orderRows = append(orderRows, o)
	}
	// Close rows before querying online_order_items to avoid SQLite SetMaxOpenConns(1) deadlock
	rows.Close()

	var orders []map[string]interface{}
	for _, o := range orderRows {
		// Fetch items for this order
		var items []map[string]interface{}
		itemRows, iErr := db.Query("SELECT product_id, product_name, price, qty, subtotal, shopper_note FROM online_order_items WHERE order_no = ?", o.ordNo)
		if iErr == nil {
			for itemRows.Next() {
				var pid, price, qty, subtotal int
				var pName, sNote string
				if err := itemRows.Scan(&pid, &pName, &price, &qty, &subtotal, &sNote); err == nil {
					items = append(items, map[string]interface{}{
						"product_id":   pid,
						"product_name": pName,
						"price":        price,
						"qty":          qty,
						"subtotal":     subtotal,
						"shopper_note": sNote,
					})
				}
			}
			itemRows.Close()
		}

		orders = append(orders, map[string]interface{}{
			"id":               o.id,
			"order_no":         o.ordNo,
			"member_id":        o.memID,
			"customer_name":    o.custName,
			"customer_phone":   o.custPhone,
			"fulfillment_type": o.fulfill,
			"address_text":     o.addr,
			"delivery_lat":     o.delivLat,
			"delivery_lng":     o.delivLng,
			"status":           o.status,
			"items_subtotal":   o.itemsSubtotal,
			"delivery_fee":     o.deliveryFee,
			"discount_amount":  o.discountAmount,
			"infaq_amount":     o.infaqAmount,
			"total_amount":     o.totalAmount,
			"payment_method":   o.payMethod,
			"payment_status":   o.payStatus,
			"shopper_notes":    o.shopperNotes,
			"driver_name":      o.driverName,
			"driver_phone":     o.driverPhone,
			"eta_minutes":      o.etaMinutes,
			"expires_at":       o.expiresAt.String,
			"created_at":       o.createdAt.String,
			"items":            items,
		})
	}

	if orders == nil {
		orders = []map[string]interface{}{}
	}
	jsonResponse(w, orders, 200)
}

func handleMobileUpdateOrderStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", 405)
		return
	}
	var req struct {
		OrderNo string `json:"order_no"`
		Status  string `json:"status"`
	}
	if err := decodeJSON(w, r, &req); err != nil || strings.TrimSpace(req.OrderNo) == "" || strings.TrimSpace(req.Status) == "" {
		jsonResponse(w, map[string]string{"error": "order_no dan status wajib diisi"}, 400)
		return
	}
	orderNo := strings.TrimSpace(req.OrderNo)
	nextStatus := strings.TrimSpace(req.Status)

	validStatuses := map[string]bool{
		"pending_payment":       true,
		"awaiting_verification": true,
		"paid":                  true,
		"processing":            true,
		"ready":                 true,
		"delivering":            true,
		"completed":             true,
		"cancelled":             true,
	}
	if !validStatuses[nextStatus] {
		jsonResponse(w, map[string]string{"error": "Status tidak valid"}, 400)
		return
	}

	allowedTransitions := map[string]map[string]bool{
		"pending_payment":       {"awaiting_verification": true, "cancelled": true},
		"awaiting_verification": {"cancelled": true},
		"paid":                  {"processing": true, "ready": true, "delivering": true, "completed": true, "cancelled": true},
		"processing":            {"ready": true, "delivering": true, "completed": true, "cancelled": true},
		"ready":                 {"completed": true, "cancelled": true},
		"delivering":            {"completed": true, "cancelled": true},
	}

	actor := "staff"
	if _, sess := getSessionInfo(r); sess != nil && sess.username != "" {
		actor = sess.username
	}

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	sqlTx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("handleMobileUpdateOrderStatus begin", err)
		jsonResponse(w, map[string]string{"error": "Gagal memulai transaksi"}, 500)
		return
	}
	defer sqlTx.Rollback()

	var currentStatus, payStatus string
	if err := sqlTx.QueryRow("SELECT status, COALESCE(payment_status, 'unpaid') FROM online_orders WHERE order_no = ?", orderNo).
		Scan(&currentStatus, &payStatus); err != nil {
		jsonResponse(w, map[string]string{"error": "Pesanan tidak ditemukan"}, 404)
		return
	}

	if currentStatus == nextStatus {
		jsonResponse(w, map[string]interface{}{
			"success":  true,
			"order_no": orderNo,
			"status":   currentStatus,
			"message":  "Status pesanan sudah sesuai",
		}, 200)
		return
	}
	if currentStatus == "completed" || currentStatus == "cancelled" {
		jsonResponse(w, map[string]string{"error": fmt.Sprintf("Pesanan dengan status '%s' sudah final dan tidak dapat diubah", currentStatus)}, 400)
		return
	}
	if !allowedTransitions[currentStatus][nextStatus] {
		msg := fmt.Sprintf("Transisi status dari '%s' ke '%s' tidak diperbolehkan", currentStatus, nextStatus)
		if (currentStatus == "pending_payment" || currentStatus == "awaiting_verification") && (nextStatus == "paid" || nextStatus == "completed" || nextStatus == "processing" || nextStatus == "ready" || nextStatus == "delivering") {
			msg = "Konfirmasi pembayaran terlebih dahulu sebelum memproses atau menyelesaikan pesanan."
		}
		jsonResponse(w, map[string]string{"error": msg}, 400)
		return
	}

	nowStr := nowWIB().Format("2006-01-02 15:04:05")
	if nextStatus == "cancelled" {
		if err := cancelOnlineOrderInTx(sqlTx, orderNo, payStatus == "paid", actor, nowStr); err != nil {
			logError("handleMobileUpdateOrderStatus cancel", err)
			jsonResponse(w, map[string]string{"error": "Gagal membatalkan pesanan"}, 500)
			return
		}
	} else {
		if _, err := sqlTx.Exec("UPDATE online_orders SET status = ?, updated_at = ?, sync_status = 'pending' WHERE order_no = ?",
			nextStatus, nowStr, orderNo); err != nil {
			logError("handleMobileUpdateOrderStatus update", err)
			jsonResponse(w, map[string]string{"error": "Gagal update status pesanan"}, 500)
			return
		}
	}

	if err := sqlTx.Commit(); err != nil {
		logError("handleMobileUpdateOrderStatus commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan perubahan status"}, 500)
		return
	}

	go TriggerSync()
	wsBroadcast(WSMessage{
		Type: "ONLINE_ORDER_UPDATED",
		Data: map[string]interface{}{
			"order_no": orderNo,
			"status":   nextStatus,
		},
	})
	dispatchOrderStatusNotification(orderNo, nextStatus)

	jsonResponse(w, map[string]interface{}{
		"success":  true,
		"order_no": orderNo,
		"status":   nextStatus,
		"message":  "Status pesanan online berhasil diperbarui",
	}, 200)
}

// handleMobileConfirmTransfer is called by the buyer after scanning the merchant QRIS (e.g., ShopeePay QRIS).
// It moves the order to awaiting_verification so the cashier can verify incoming payment in Shopee Partner.
func handleMobileConfirmTransfer(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", 405)
		return
	}
	var req struct {
		OrderNo string `json:"order_no"`
	}
	if err := decodeJSON(w, r, &req); err != nil || strings.TrimSpace(req.OrderNo) == "" {
		jsonResponse(w, map[string]string{"error": "order_no wajib diisi"}, 400)
		return
	}
	orderNo := strings.TrimSpace(req.OrderNo)

	isStaff, callerMID, callerPhone, callerOK := getMobileCaller(r)
	orderTokOK := validateOrderToken(r.Header.Get("X-Order-Token"), orderNo)
	if !isStaff && !callerOK && !orderTokOK {
		jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
		return
	}

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	var currentStatus, ordMemberID, ordPhone string
	var expiresAt sql.NullString
	err := db.QueryRow("SELECT status, expires_at, COALESCE(member_id, ''), COALESCE(customer_phone, '') FROM online_orders WHERE order_no = ?", orderNo).
		Scan(&currentStatus, &expiresAt, &ordMemberID, &ordPhone)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Pesanan tidak ditemukan"}, 404)
		return
	}
	if !isStaff && !orderTokOK {
		if ordMemberID != callerMID && normalizeMobilePhone(ordPhone) != callerPhone {
			jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
			return
		}
	}
	if currentStatus == "cancelled" {
		jsonResponse(w, map[string]string{"error": "Pesanan sudah dibatalkan atau kadaluarsa"}, 400)
		return
	}
	if currentStatus == "paid" || currentStatus == "processing" || currentStatus == "ready" || currentStatus == "delivering" || currentStatus == "completed" {
		jsonResponse(w, map[string]interface{}{
			"success":  true,
			"order_no": orderNo,
			"status":   currentStatus,
			"message":  "Pembayaran pesanan ini sudah terkonfirmasi",
		}, 200)
		return
	}

	nowStr := nowWIB().Format("2006-01-02 15:04:05")
	if currentStatus == "pending_payment" && expiresAt.Valid && strings.TrimSpace(expiresAt.String) != "" {
		if expTime, pErr := parseExpiresAt(expiresAt.String); pErr == nil && time.Now().UTC().After(expTime) {
			if tx, txErr := db.BeginTx(context.Background(), nil); txErr == nil {
				_ = cancelOnlineOrderInTx(tx, orderNo, false, "system_expiry", nowStr)
				tx.Exec("UPDATE online_orders SET payment_status = 'expired' WHERE order_no = ?", orderNo)
				_ = tx.Commit()
				go TriggerSync()
			}
			wsBroadcast(WSMessage{
				Type: "ONLINE_ORDER_CANCELLED",
				Data: map[string]interface{}{"order_no": orderNo, "status": "cancelled", "reason": "expired"},
			})
			jsonResponse(w, map[string]string{"error": "Pesanan telah kadaluarsa (melewati batas waktu 15 menit)"}, 400)
			return
		}
	}

	_, err = db.Exec(`UPDATE online_orders
		SET status = 'awaiting_verification', payment_status = 'awaiting_verification', updated_at = ?, sync_status = 'pending'
		WHERE order_no = ?`, nowStr, orderNo)
	if err != nil {
		logError("handleMobileConfirmTransfer", err)
		jsonResponse(w, map[string]string{"error": "Gagal memperbarui status konfirmasi"}, 500)
		return
	}

	go TriggerSync()
	wsBroadcast(WSMessage{
		Type: "ONLINE_ORDER_AWAITING_VERIFICATION",
		Data: map[string]interface{}{
			"order_no": orderNo,
			"status":   "awaiting_verification",
		},
	})

	jsonResponse(w, map[string]interface{}{
		"success":        true,
		"order_no":       orderNo,
		"status":         "awaiting_verification",
		"payment_status": "awaiting_verification",
		"message":        "Konfirmasi terkirim! Kasir sedang memverifikasi pembayaran masuk di QRIS Shopee Merchant.",
	}, 200)
}

// handleAdminConfirmOnlinePayment is called by authenticated POS Kasir/Admin after verifying Shopee QRIS payment.
func handleAdminConfirmOnlinePayment(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		http.Error(w, "Method not allowed", 405)
		return
	}
	var req struct {
		OrderNo string `json:"order_no"`
	}
	if err := decodeJSON(w, r, &req); err != nil || strings.TrimSpace(req.OrderNo) == "" {
		jsonResponse(w, map[string]string{"error": "order_no wajib diisi"}, 400)
		return
	}
	orderNo := strings.TrimSpace(req.OrderNo)

	actor := "Online Mobile"
	if _, sess := getSessionInfo(r); sess != nil && sess.username != "" {
		actor = sess.username
	}

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	sqlTx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		logError("handleAdminConfirmOnlinePayment begin", err)
		jsonResponse(w, map[string]string{"error": "Gagal memulai transaksi"}, 500)
		return
	}
	defer sqlTx.Rollback()

	var orderID, itemsSubtotal, discountAmount, infaqAmount, totalAmount int
	var customerName, memberID, paymentMethod, status, payStatus string
	err = sqlTx.QueryRow(`SELECT id, customer_name, COALESCE(member_id, ''), COALESCE(payment_method, 'qris'),
		items_subtotal, discount_amount, COALESCE(infaq_amount, 0), total_amount, status, COALESCE(payment_status, 'unpaid')
		FROM online_orders WHERE order_no = ?`, orderNo).
		Scan(&orderID, &customerName, &memberID, &paymentMethod, &itemsSubtotal, &discountAmount, &infaqAmount, &totalAmount, &status, &payStatus)
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Pesanan tidak ditemukan"}, 404)
		return
	}
	if status == "cancelled" {
		jsonResponse(w, map[string]string{"error": "Pesanan sudah dibatalkan"}, 400)
		return
	}
	if payStatus == "paid" {
		jsonResponse(w, map[string]interface{}{
			"success":        true,
			"order_no":       orderNo,
			"status":         status,
			"payment_status": "paid",
			"message":        "Pembayaran sudah dikonfirmasi sebelumnya",
		}, 200)
		return
	}

	nextStatus := "paid"
	if status == "delivering" || status == "ready" || status == "completed" {
		nextStatus = status
	}
	nowStr := nowWIB().Format("2006-01-02 15:04:05")
	updOrderRes, err := sqlTx.Exec(`UPDATE online_orders
		SET status = ?, payment_status = 'paid', updated_at = ?, sync_status = 'pending'
		WHERE order_no = ? AND COALESCE(payment_status, 'unpaid') != 'paid'`, nextStatus, nowStr, orderNo)
	if err != nil {
		logError("handleAdminConfirmOnlinePayment update order", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan konfirmasi pembayaran"}, 500)
		return
	}
	if aff, _ := updOrderRes.RowsAffected(); aff != 1 {
		jsonResponse(w, map[string]interface{}{
			"success":        true,
			"order_no":       orderNo,
			"status":         status,
			"payment_status": "paid",
			"message":        "Pembayaran sudah dikonfirmasi sebelumnya",
		}, 200)
		return
	}

	// Read all items & close rows before mutating inside tx
	rows, err := sqlTx.Query("SELECT product_id, product_name, price, qty, subtotal FROM online_order_items WHERE order_no = ?", orderNo)
	if err != nil {
		logError("handleAdminConfirmOnlinePayment query items", err)
		jsonResponse(w, map[string]string{"error": "Gagal membaca item pesanan"}, 500)
		return
	}
	type orderItem struct {
		pid, price, qty, subtotal int
		name                      string
	}
	var items []orderItem
	for rows.Next() {
		var it orderItem
		if rows.Scan(&it.pid, &it.name, &it.price, &it.qty, &it.subtotal) == nil {
			items = append(items, it)
		}
	}
	rows.Close()

	// Deduct stock, release reserved_stock, write inventory_movements & tx_items
	for _, it := range items {
		var currentStock int
		sqlTx.QueryRow("SELECT stock FROM products WHERE id = ?", it.pid).Scan(&currentStock)
		afterStock := currentStock - it.qty
		if afterStock < 0 {
			afterStock = 0
		}
		_, err = sqlTx.Exec(`UPDATE products
			SET stock = MAX(0, stock - ?), reserved_stock = MAX(0, COALESCE(reserved_stock, 0) - ?), sync_status = 'pending'
			WHERE id = ?`, it.qty, it.qty, it.pid)
		if err != nil {
			logError("handleAdminConfirmOnlinePayment deduct stock", err)
			jsonResponse(w, map[string]string{"error": "Gagal memotong stok produk"}, 500)
			return
		}
		sqlTx.Exec(`INSERT INTO inventory_movements (product_id, movement_type, quantity, stock_before, stock_after, reference_type, reference_id, source, reason, user, created_at, sync_status)
			VALUES (?, 'online_sale', ?, ?, ?, 'online_order', ?, 'mobile_app', 'Online Order QRIS Verified', ?, ?, 'pending')`,
			it.pid, -it.qty, currentStock, afterStock, orderNo, actor, nowStr)
		sqlTx.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes)
			VALUES (?, ?, ?, ?, ?, 0, ?, 'Online Order')`,
			orderNo, it.pid, it.name, it.qty, it.price, it.subtotal)
	}
	if infaqAmount > 0 {
		sqlTx.Exec(`INSERT INTO tx_items (tx_id, product_id, name, qty, price, discount, subtotal, notes)
			VALUES (?, 0, 'Infaq Kas Masjid', 1, ?, 0, ?, 'Infaq Kas Masjid')`,
			orderNo, infaqAmount, infaqAmount)
	}

	var activeShiftID int
	sqlTx.QueryRow("SELECT id FROM shifts WHERE status='open' ORDER BY id DESC LIMIT 1").Scan(&activeShiftID)

	payLabel := strings.ToUpper(strings.TrimSpace(paymentMethod))
	if payLabel == "" {
		payLabel = "QRIS"
	}

	sqlTx.Exec(`INSERT OR IGNORE INTO transactions (tx_id, shift_id, total, discount, tax, grand_total, payment, amount_paid, change_amount, customer_name, member_id, cashier, notes, status, created_at, sync_status)
		VALUES (?, ?, ?, ?, 0, ?, ?, ?, 0, ?, ?, ?, 'Online Order QRIS', 'completed', ?, 'pending')`,
		orderNo, nullInt(activeShiftID), itemsSubtotal, discountAmount, totalAmount, payLabel, totalAmount,
		customerName, nullStr(memberID), actor, nowStr)

	if activeShiftID > 0 {
		sqlTx.Exec("UPDATE shifts SET total_sales = total_sales + ?, total_tx = total_tx + 1, sync_status = 'pending' WHERE id = ?", totalAmount, activeShiftID)
	}
	if memberID != "" && !strings.HasPrefix(strings.ToUpper(memberID), "GUEST") && totalAmount >= 1000 {
		sqlTx.Exec("UPDATE members SET points = points + ?, sync_status = 'pending' WHERE member_id = ?", totalAmount/1000, memberID)
	}
	sqlTx.Exec("INSERT INTO audit_log (action, entity, entity_id, user, details) VALUES ('confirm_online_payment', 'online_order', ?, ?, ?)",
		orderNo, actor, fmt.Sprintf("Verified %s payment Rp%d (%d items)", payLabel, totalAmount, len(items)))

	if err := sqlTx.Commit(); err != nil {
		logError("handleAdminConfirmOnlinePayment commit", err)
		jsonResponse(w, map[string]string{"error": "Gagal commit konfirmasi pembayaran"}, 500)
		return
	}

	go TriggerSync()
	wsBroadcast(WSMessage{
		Type: "ONLINE_ORDER_UPDATED",
		Data: map[string]interface{}{
			"order_no":       orderNo,
			"status":         nextStatus,
			"payment_status": "paid",
		},
	})
	wsBroadcast(WSMessage{
		Type: "ONLINE_ORDER_PAID",
		Data: map[string]interface{}{
			"order_no":      orderNo,
			"customer_name": customerName,
			"total_amount":  totalAmount,
			"status":        nextStatus,
		},
	})
	dispatchOrderStatusNotification(orderNo, nextStatus)

	jsonResponse(w, map[string]interface{}{
		"success":        true,
		"order_no":       orderNo,
		"status":         nextStatus,
		"payment_status": "paid",
		"message":        "Pembayaran QRIS berhasil dikonfirmasi lunas, stok dipotong & tercatat di laporan penjualan!",
	}, 200)
}

// === Customer Addresses Management (Mobile App Integration) ===

type CustomerAddressReq struct {
	ID            int     `json:"id,omitempty"`
	MemberID      string  `json:"member_id"`
	Phone         string  `json:"phone"`
	Label         string  `json:"label"`
	RecipientName string  `json:"recipient_name"`
	AddressLine   string  `json:"address_line"`
	BenchmarkNote string  `json:"benchmark_note"`
	Latitude      float64 `json:"latitude"`
	Longitude     float64 `json:"longitude"`
	IsPrimary     bool    `json:"is_primary"`
}

func handleMobileGetAddresses(w http.ResponseWriter, r *http.Request) {
	isStaff, callerMID, callerPhone, ok := getMobileCaller(r)
	if !ok {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}

	phone := strings.TrimSpace(r.URL.Query().Get("phone"))
	memberID := strings.TrimSpace(r.URL.Query().Get("member_id"))

	query := `SELECT id, COALESCE(member_id, ''), phone, COALESCE(label, 'Rumah'), 
		recipient_name, address_line, COALESCE(benchmark_note, ''), 
		COALESCE(latitude, 0), COALESCE(longitude, 0), is_primary, created_at, updated_at 
		FROM customer_addresses WHERE 1=1`
	var args []interface{}

	if isStaff {
		if phone == "" && memberID == "" {
			jsonResponse(w, map[string]string{"error": "parameter phone atau member_id wajib diisi"}, 400)
			return
		}
		if phone != "" && memberID != "" {
			norm := normalizeMobilePhone(phone)
			query += " AND (member_id = ? OR REPLACE(REPLACE(REPLACE(phone, '-', ''), ' ', ''), '+62', '0') = ?)"
			args = append(args, memberID, norm)
		} else if phone != "" {
			norm := normalizeMobilePhone(phone)
			query += " AND REPLACE(REPLACE(REPLACE(phone, '-', ''), ' ', ''), '+62', '0') = ?"
			args = append(args, norm)
		} else {
			query += " AND member_id = ?"
			args = append(args, memberID)
		}
	} else {
		query += " AND (member_id = ? OR REPLACE(REPLACE(REPLACE(phone, '-', ''), ' ', ''), '+62', '0') = ?)"
		args = append(args, callerMID, callerPhone)
	}

	query += " ORDER BY is_primary DESC, id DESC"

	rows, err := db.Query(query, args...)
	if err != nil {
		logError("handleMobileGetAddresses", err)
		jsonResponse(w, map[string]string{"error": "Gagal membaca database alamat"}, 500)
		return
	}
	defer rows.Close()

	var addresses []map[string]interface{}
	for rows.Next() {
		var id, isPrimary int
		var memID, ph, lbl, rName, aLine, bNote, cAt, uAt string
		var lat, lng float64
		if err := rows.Scan(&id, &memID, &ph, &lbl, &rName, &aLine, &bNote, &lat, &lng, &isPrimary, &cAt, &uAt); err == nil {
			addresses = append(addresses, map[string]interface{}{
				"id":             fmt.Sprintf("addr-%d", id),
				"db_id":          id,
				"member_id":      memID,
				"phone":          ph,
				"label":          lbl,
				"recipient_name": rName,
				"recipientName":  rName,
				"address_line":   aLine,
				"addressLine":    aLine,
				"benchmark_note": bNote,
				"benchmarkNote":  bNote,
				"latitude":       lat,
				"longitude":      lng,
				"is_primary":     isPrimary == 1,
				"isPrimary":      isPrimary == 1,
				"created_at":     cAt,
				"updated_at":     uAt,
			})
		}
	}

	if addresses == nil {
		addresses = []map[string]interface{}{}
	}
	jsonResponse(w, addresses, 200)
}

func handleMobileSaveAddress(w http.ResponseWriter, r *http.Request) {
	isStaff, callerMID, callerPhone, ok := getMobileCaller(r)
	if !ok {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}

	var req CustomerAddressReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format JSON tidak valid"}, 400)
		return
	}

	req.Phone = normalizeMobilePhone(req.Phone)
	req.RecipientName = strings.TrimSpace(req.RecipientName)
	req.AddressLine = strings.TrimSpace(req.AddressLine)
	if !isStaff {
		req.MemberID = callerMID
		if req.Phone == "" {
			req.Phone = callerPhone
		}
	}

	if req.Phone == "" || req.RecipientName == "" || req.AddressLine == "" {
		jsonResponse(w, map[string]string{"error": "phone, recipient_name, dan address_line wajib diisi"}, 400)
		return
	}

	if req.Label == "" {
		req.Label = "Rumah"
	}

	now := nowWIB()
	nowStr := now.Format("2006-01-02 15:04:05")
	isPrimaryInt := 0
	if req.IsPrimary {
		isPrimaryInt = 1
	}

	if req.ID > 0 {
		if !isStaff {
			var exMID, exPh string
			if err := db.QueryRow("SELECT COALESCE(member_id, ''), COALESCE(phone, '') FROM customer_addresses WHERE id = ?", req.ID).Scan(&exMID, &exPh); err != nil {
				jsonResponse(w, map[string]string{"error": "Alamat tidak ditemukan"}, 404)
				return
			}
			if exMID != callerMID && normalizeMobilePhone(exPh) != callerPhone {
				jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
				return
			}
		}
		if isPrimaryInt == 1 {
			db.Exec("UPDATE customer_addresses SET is_primary = 0, sync_status = 'pending' WHERE phone = ?", req.Phone)
		}
		_, err := db.Exec(`UPDATE customer_addresses SET 
			member_id = ?, phone = ?, label = ?, recipient_name = ?, address_line = ?, 
			benchmark_note = ?, latitude = ?, longitude = ?, is_primary = ?, updated_at = ?, sync_status = 'pending'
			WHERE id = ?`,
			req.MemberID, req.Phone, req.Label, req.RecipientName, req.AddressLine,
			req.BenchmarkNote, req.Latitude, req.Longitude, isPrimaryInt, nowStr, req.ID)
		if err != nil {
			logError("handleMobileSaveAddress update", err)
			jsonResponse(w, map[string]string{"error": "Gagal update alamat"}, 500)
			return
		}
		TriggerSync()
		jsonResponse(w, map[string]interface{}{
			"success": true,
			"id":      fmt.Sprintf("addr-%d", req.ID),
			"db_id":   req.ID,
			"message": "Alamat pengiriman berhasil diperbarui",
		}, 200)
	} else {
		if isPrimaryInt == 1 {
			db.Exec("UPDATE customer_addresses SET is_primary = 0, sync_status = 'pending' WHERE phone = ?", req.Phone)
		}
		res, err := db.Exec(`INSERT INTO customer_addresses (
			member_id, phone, label, recipient_name, address_line, 
			benchmark_note, latitude, longitude, is_primary, created_at, updated_at, sync_status
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending')`,
			req.MemberID, req.Phone, req.Label, req.RecipientName, req.AddressLine,
			req.BenchmarkNote, req.Latitude, req.Longitude, isPrimaryInt, nowStr, nowStr)
		if err != nil {
			logError("handleMobileSaveAddress insert", err)
			jsonResponse(w, map[string]string{"error": "Gagal menyimpan alamat baru"}, 500)
			return
		}
		newID, _ := res.LastInsertId()
		TriggerSync()
		jsonResponse(w, map[string]interface{}{
			"success": true,
			"id":      fmt.Sprintf("addr-%d", newID),
			"db_id":   newID,
			"message": "Alamat pengiriman berhasil disimpan",
		}, 201)
	}
}

func handleMobileDeleteAddress(w http.ResponseWriter, r *http.Request) {
	isStaff, callerMID, callerPhone, ok := getMobileCaller(r)
	if !ok {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}

	idStr := r.URL.Query().Get("id")
	if strings.HasPrefix(idStr, "addr-") {
		idStr = strings.TrimPrefix(idStr, "addr-")
	}
	id, err := strconv.Atoi(idStr)
	if err != nil || id <= 0 {
		jsonResponse(w, map[string]string{"error": "id alamat tidak valid"}, 400)
		return
	}

	if !isStaff {
		var exMID, exPh string
		if err := db.QueryRow("SELECT COALESCE(member_id, ''), COALESCE(phone, '') FROM customer_addresses WHERE id = ?", id).Scan(&exMID, &exPh); err != nil {
			jsonResponse(w, map[string]string{"error": "Alamat tidak ditemukan"}, 404)
			return
		}
		if exMID != callerMID && normalizeMobilePhone(exPh) != callerPhone {
			jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
			return
		}
	}

	res, err := db.Exec("DELETE FROM customer_addresses WHERE id = ?", id)
	if err != nil {
		logError("handleMobileDeleteAddress", err)
		jsonResponse(w, map[string]string{"error": "Gagal menghapus alamat"}, 500)
		return
	}
	rowsAff, _ := res.RowsAffected()
	if rowsAff == 0 {
		jsonResponse(w, map[string]string{"error": "Alamat tidak ditemukan"}, 404)
		return
	}

	TriggerSync()
	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "Alamat berhasil dihapus",
	}, 200)
}

// CancelExpiredOrders cancels stale pending_payment online orders past expires_at,
// atomically releases reserved_stock, sets sync_status='pending', and broadcasts WS event.
func CancelExpiredOrders() (int, error) {
	if db == nil {
		return 0, nil
	}

	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	nowUTC := time.Now().UTC()
	nowWIBStr := nowWIB().Format("2006-01-02 15:04:05")

	rows, err := db.Query(`SELECT id, order_no, expires_at FROM online_orders 
		WHERE status = 'pending_payment' AND expires_at IS NOT NULL AND expires_at != ''`)
	if err != nil {
		log.Printf("[CancelExpiredOrders] query error: %v", err)
		return 0, err
	}

	type expiredRecord struct {
		id      int
		orderNo string
	}
	var expiredList []expiredRecord

	for rows.Next() {
		var (
			id      int
			orderNo string
			expVal  any
		)
		if err := rows.Scan(&id, &orderNo, &expVal); err != nil {
			log.Printf("[CancelExpiredOrders] scan error: %v", err)
			continue
		}
		expTime, pErr := parseExpiresAt(expVal)
		if pErr != nil {
			log.Printf("[CancelExpiredOrders] parse error for %s: %v", orderNo, pErr)
			continue
		}
		if nowUTC.After(expTime) {
			expiredList = append(expiredList, expiredRecord{id: id, orderNo: orderNo})
		}
	}
	rows.Close()

	if len(expiredList) == 0 {
		return 0, nil
	}

	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	cancelledCount := 0
	var cancelledOrders []string
	for _, exp := range expiredList {
		res, uErr := tx.Exec(`UPDATE online_orders 
			SET status = 'cancelled', payment_status = 'expired', updated_at = ?, sync_status = 'pending' 
			WHERE id = ? AND status = 'pending_payment'`, nowWIBStr, exp.id)
		if uErr != nil {
			continue
		}
		if aff, _ := res.RowsAffected(); aff != 1 {
			continue
		}

		itemRows, err := tx.Query(`SELECT product_id, qty FROM online_order_items WHERE order_no = ?`, exp.orderNo)
		type itemQty struct{ pid, qty int }
		var items []itemQty
		if err == nil {
			for itemRows.Next() {
				var it itemQty
				if err := itemRows.Scan(&it.pid, &it.qty); err == nil {
					items = append(items, it)
				}
			}
			itemRows.Close()
		}
		for _, it := range items {
			tx.Exec(`UPDATE products 
				SET reserved_stock = MAX(0, COALESCE(reserved_stock, 0) - ?), sync_status = 'pending' 
				WHERE id = ?`, it.qty, it.pid)
		}

		cancelledOrders = append(cancelledOrders, exp.orderNo)
		cancelledCount++
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}

	for _, orderNo := range cancelledOrders {
		wsBroadcast(WSMessage{
			Type: "ONLINE_ORDER_CANCELLED",
			Data: map[string]interface{}{
				"order_no": orderNo,
				"status":   "cancelled",
				"reason":   "Batas waktu pembayaran telah habis (15 menit)",
			},
		})
		wsBroadcast(WSMessage{
			Type: "ONLINE_ORDER_UPDATED",
			Data: map[string]interface{}{
				"order_no": orderNo,
				"status":   "cancelled",
			},
		})
		dispatchOrderStatusNotification(orderNo, "cancelled")
	}

	if cancelledCount > 0 {
		go TriggerSync()
	}

	return cancelledCount, nil
}

func handleCleanupExpiredOrders(w http.ResponseWriter, r *http.Request) {
	count, err := CancelExpiredOrders()
	if err != nil {
		jsonResponse(w, map[string]string{"error": err.Error()}, 500)
		return
	}
	jsonResponse(w, map[string]interface{}{
		"status":          "ok",
		"cancelled_count": count,
		"message":         fmt.Sprintf("Berhasil membatalkan %d pesanan kedaluwarsa", count),
	}, 200)
}

// === Push Notifications (Expo Push API) ===

var (
	expoPushAPIURL       = "https://exp.host/--/api/v2/push/send"
	expoPushClient       = &http.Client{Timeout: 6 * time.Second}
	expoPushVercelClient = &http.Client{Timeout: 2 * time.Second}
)

func dispatchOrderStatusNotification(orderNo, newStatus string) {
	if os.Getenv("VERCEL") == "1" {
		notifyOrderStatusChange(orderNo, newStatus)
		return
	}
	go notifyOrderStatusChange(orderNo, newStatus)
}

type ExpoPushMessage struct {
	To        string                 `json:"to"`
	Title     string                 `json:"title"`
	Body      string                 `json:"body"`
	Data      map[string]interface{} `json:"data,omitempty"`
	Sound     string                 `json:"sound,omitempty"`
	Priority  string                 `json:"priority,omitempty"`
	ChannelID string                 `json:"channelId,omitempty"`
}

func formatRupiahInt(amount int) string {
	s := strconv.Itoa(amount)
	n := len(s)
	if n <= 3 {
		return s
	}
	var res []byte
	rem := n % 3
	if rem > 0 {
		res = append(res, s[:rem]...)
	}
	for i := rem; i < n; i += 3 {
		if len(res) > 0 {
			res = append(res, '.')
		}
		res = append(res, s[i:i+3]...)
	}
	return string(res)
}

func sendExpoPushNotification(messages []ExpoPushMessage) error {
	if len(messages) == 0 {
		return nil
	}

	var valid []ExpoPushMessage
	for _, m := range messages {
		token := strings.TrimSpace(m.To)
		if token != "" && (strings.HasPrefix(token, "ExponentPushToken[") || strings.HasPrefix(token, "ExpoPushToken[") || strings.HasPrefix(token, "test-push-token-")) {
			valid = append(valid, m)
		}
	}
	if len(valid) == 0 {
		return nil
	}

	payload, err := json.Marshal(valid)
	if err != nil {
		logError("sendExpoPushNotification marshal", err)
		return err
	}

	req, err := http.NewRequest("POST", expoPushAPIURL, bytes.NewBuffer(payload))
	if err != nil {
		logError("sendExpoPushNotification new request", err)
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Encoding", "gzip, deflate")

	client := expoPushClient
	if os.Getenv("VERCEL") == "1" {
		client = expoPushVercelClient
	}
	resp, err := client.Do(req)
	if err != nil {
		logError("sendExpoPushNotification do", err)
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(resp.Body)
		log.Printf("[Push] Expo API error status %d: %s\n", resp.StatusCode, string(b))
		return fmt.Errorf("expo API status %d", resp.StatusCode)
	}
	return nil
}

func notifyOrderStatusChange(orderNo, newStatus string) {
	if db == nil || strings.TrimSpace(orderNo) == "" {
		return
	}

	var customerName, customerPhone, fulfillmentType, driverName, orderPushToken string
	var totalAmount int

	err := db.QueryRow(`SELECT customer_name, customer_phone, fulfillment_type, total_amount, driver_name, COALESCE(push_token, '') 
		FROM online_orders WHERE order_no = ?`, orderNo).
		Scan(&customerName, &customerPhone, &fulfillmentType, &totalAmount, &driverName, &orderPushToken)
	if err != nil {
		return
	}

	tokensMap := make(map[string]bool)
	if orderPushToken != "" {
		tokensMap[orderPushToken] = true
	}

	if customerPhone != "" {
		rows, err := db.Query("SELECT push_token FROM customer_push_tokens WHERE customer_phone = ?", customerPhone)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var t string
				if err := rows.Scan(&t); err == nil && t != "" {
					tokensMap[t] = true
				}
			}
		}
	}

	if len(tokensMap) == 0 {
		return
	}

	var title, body string
	switch newStatus {
	case "paid":
		title = "Pembayaran Dikonfirmasi ✅"
		body = fmt.Sprintf("Pesanan #%s sebesar Rp%s telah dikonfirmasi dan segera disiapkan toko.", orderNo, formatRupiahInt(totalAmount))
	case "processing":
		title = "Pesanan Sedang Disiapkan 🍳"
		body = fmt.Sprintf("Pesanan #%s sedang dikemas oleh staf BMart.", orderNo)
	case "ready":
		if fulfillmentType == "pickup" {
			title = "Pesanan Siap Diambil! 🏪"
			body = fmt.Sprintf("Pesanan #%s sudah siap. Silakan ambil di kasir BMart.", orderNo)
		} else {
			title = "Pesanan Siap Dikirim! 🛵"
			body = fmt.Sprintf("Pesanan #%s sudah siap dan sedang menunggu kurir (%s).", orderNo, driverName)
		}
	case "delivering":
		title = "Pesanan Sedang Diantar 🛵"
		body = fmt.Sprintf("Pesanan #%s sedang dalam perjalanan menuju alamat Anda (%s).", orderNo, driverName)
	case "completed":
		title = "Pesanan Selesai 🎉"
		body = fmt.Sprintf("Pesanan #%s telah selesai. Terima kasih telah berbelanja di BMart!", orderNo)
	case "cancelled":
		title = "Pesanan Dibatalkan ❌"
		body = fmt.Sprintf("Pesanan #%s telah dibatalkan. Hubungi toko jika ada kendala.", orderNo)
	default:
		title = fmt.Sprintf("Status Pesanan #%s Diperbarui", orderNo)
		body = fmt.Sprintf("Status pesanan Anda saat ini: %s.", newStatus)
	}

	var messages []ExpoPushMessage
	for tok := range tokensMap {
		messages = append(messages, ExpoPushMessage{
			To:        tok,
			Title:     title,
			Body:      body,
			Data:      map[string]interface{}{"order_no": orderNo, "status": newStatus},
			Sound:     "default",
			Priority:  "high",
			ChannelID: "orders",
		})
	}

	_ = sendExpoPushNotification(messages)
}

func handleMobileRegisterPushToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}
	isStaff, _, callerPhone, ok := getMobileCaller(r)
	if !ok {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}
	var req struct {
		CustomerPhone string `json:"customer_phone"`
		PushToken     string `json:"push_token"`
		DeviceName    string `json:"device_name"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}

	phone := normalizeMobilePhone(req.CustomerPhone)
	if !isStaff {
		phone = callerPhone
	}
	pushToken := strings.TrimSpace(req.PushToken)
	if pushToken == "" {
		jsonResponse(w, map[string]string{"error": "Push token wajib diisi"}, 400)
		return
	}
	deviceName := strings.TrimSpace(req.DeviceName)
	if deviceName == "" {
		deviceName = "Mobile Device"
	}

	now := nowWIB().Format("2006-01-02 15:04:05")
	_, err := db.Exec(`INSERT OR REPLACE INTO customer_push_tokens (customer_phone, push_token, device_name, updated_at)
		VALUES (?, ?, ?, ?)`, phone, pushToken, deviceName, now)
	if err != nil {
		logError("handleMobileRegisterPushToken insert", err)
		jsonResponse(w, map[string]string{"error": "Gagal menyimpan push token"}, 500)
		return
	}

	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "Push token berhasil didaftarkan",
	}, 200)
}

// === Direct ESC/POS Thermal Printer Handlers ===
func handleListPrinters(w http.ResponseWriter, r *http.Request) {
	supported := isDirectPrinterSupported()
	printers, defaultPrinter, err := ListWindowsPrinters()
	if err != nil {
		logError("handleListPrinters", err)
	}
	selectedPrinter := ""
	_ = db.QueryRow("SELECT value FROM settings WHERE key='thermal_printer_name'").Scan(&selectedPrinter)
	jsonResponse(w, map[string]interface{}{
		"supported":        supported,
		"printers":         printers,
		"default_printer":  defaultPrinter,
		"selected_printer": strings.TrimSpace(selectedPrinter),
	}, 200)
}

func handleDirectPrintReceipt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		TxID        string `json:"tx_id"`
		PrinterName string `json:"printer_name"`
		OpenDrawer  *bool  `json:"open_drawer"`
	}
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]interface{}{"error": "Request tidak valid", "fallback_browser": true}, 400)
		return
	}
	txID := strings.TrimSpace(req.TxID)
	if txID == "" {
		jsonResponse(w, map[string]interface{}{"error": "ID Transaksi wajib diisi", "fallback_browser": true}, 400)
		return
	}

	printerName := strings.TrimSpace(req.PrinterName)
	if printerName == "" {
		_ = db.QueryRow("SELECT value FROM settings WHERE key='thermal_printer_name'").Scan(&printerName)
		printerName = strings.TrimSpace(printerName)
	}
	if !isDirectPrinterSupported() || printerName == "" {
		jsonResponse(w, map[string]interface{}{
			"error":            "Printer thermal langsung belum dipilih",
			"fallback_browser": true,
		}, 400)
		return
	}

	var t Transaction
	var memberID sql.NullString
	err := db.QueryRow(`SELECT tx_id, total, discount, tax, grand_total, payment, amount_paid, change_amount,
		COALESCE(customer_name, ''), member_id, COALESCE(cashier, ''), COALESCE(status, 'completed'), created_at
		FROM transactions WHERE tx_id=?`, txID).
		Scan(&t.TxID, &t.Total, &t.Discount, &t.Tax, &t.GrandTotal, &t.Payment, &t.AmountPaid, &t.ChangeAmt,
			&t.Customer, &memberID, &t.Cashier, &t.Status, &t.CreatedAt)
	if err != nil {
		jsonResponse(w, map[string]interface{}{"error": "Transaksi tidak ditemukan", "fallback_browser": false}, 404)
		return
	}

	var items []ESCPOSItem
	infaq := 0
	itemRows, itErr := db.Query("SELECT name, qty, price, discount, subtotal, COALESCE(notes, '') FROM tx_items WHERE tx_id=?", txID)
	if itErr == nil {
		for itemRows.Next() {
			var name, notes string
			var qty, price, disc, subtotal int
			if itemRows.Scan(&name, &qty, &price, &disc, &subtotal, &notes) == nil {
				if name == "Infaq Kas Masjid" || notes == "Infaq Kas Masjid" {
					infaq += subtotal
					continue
				}
				items = append(items, ESCPOSItem{
					Name:     name,
					Qty:      qty,
					Price:    price,
					Discount: disc,
					Subtotal: subtotal,
				})
			}
		}
		itemRows.Close()
	}

	memberName := ""
	memberTier := ""
	if memberID.Valid && strings.TrimSpace(memberID.String) != "" {
		_ = db.QueryRow("SELECT name, COALESCE(tier, '') FROM members WHERE member_id=? OR CAST(id AS TEXT)=?",
			memberID.String, memberID.String).Scan(&memberName, &memberTier)
	}

	storeName := "BMart"
	storeAddr := ""
	storePhone := ""
	receiptLogo := ""
	receiptFooter := "Terima kasih atas kunjungan Anda\nBarakallahu fiikum."
	autoOpenDrawer := "cash"
	_ = db.QueryRow("SELECT value FROM settings WHERE key='store_name'").Scan(&storeName)
	_ = db.QueryRow("SELECT value FROM settings WHERE key='store_address'").Scan(&storeAddr)
	_ = db.QueryRow("SELECT value FROM settings WHERE key='store_phone'").Scan(&storePhone)
	_ = db.QueryRow("SELECT value FROM settings WHERE key='receipt_logo_data'").Scan(&receiptLogo)
	_ = db.QueryRow("SELECT value FROM settings WHERE key='receipt_footer'").Scan(&receiptFooter)
	_ = db.QueryRow("SELECT value FROM settings WHERE key='thermal_auto_open_drawer'").Scan(&autoOpenDrawer)

	mode := strings.ToLower(strings.TrimSpace(autoOpenDrawer))
	openDrawer := false
	if req.OpenDrawer != nil {
		openDrawer = *req.OpenDrawer
	} else if mode == "off" || mode == "false" {
		openDrawer = false
	} else if mode == "all" {
		openDrawer = true
	} else {
		openDrawer = strings.EqualFold(strings.TrimSpace(t.Payment), "CASH") || strings.TrimSpace(t.Payment) == ""
	}

	segments := BuildReceiptESCPOSSegments(ESCPOSReceiptData{
		StoreName:      storeName,
		StoreSubtitle:  "Masjid Jami' Baiturrahman",
		StoreAddress:   storeAddr,
		StorePhone:     storePhone,
		LogoData:       receiptLogo,
		TxID:           t.TxID,
		CreatedAt:      normalizeSyncTimestamp(t.CreatedAt),
		Cashier:        t.Cashier,
		CustomerName:   t.Customer,
		MemberName:     memberName,
		MemberTier:     memberTier,
		Status:         t.Status,
		Items:          items,
		Subtotal:       t.Total,
		Discount:       t.Discount,
		Infaq:          infaq,
		Tax:            t.Tax,
		GrandTotal:     t.GrandTotal,
		PaymentMethod:  t.Payment,
		AmountPaid:     t.AmountPaid,
		ChangeAmount:   t.ChangeAmt,
		Footer:         receiptFooter,
		OpenCashDrawer: openDrawer,
	})

	if err := WriteRawSegmentsToWindowsPrinter(printerName, "BMart-"+txID, segments); err != nil {
		logError("handleDirectPrintReceipt", err)
		jsonResponse(w, map[string]interface{}{
			"error":            err.Error(),
			"fallback_browser": true,
		}, 500)
		return
	}

	totalBytes := 0
	for _, seg := range segments {
		totalBytes += len(seg.Data)
	}
	jsonResponse(w, map[string]interface{}{
		"status":        "ok",
		"printer":       printerName,
		"bytes":         totalBytes,
		"segments":      len(segments),
		"drawer_opened": openDrawer,
	}, 200)
}

func handleDirectPrintTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrinterName     string `json:"printer_name"`
		ReceiptLogoData string `json:"receipt_logo_data"`
	}
	decodeJSON(w, r, &req)

	printerName := strings.TrimSpace(req.PrinterName)
	if printerName == "" {
		_ = db.QueryRow("SELECT value FROM settings WHERE key='thermal_printer_name'").Scan(&printerName)
		printerName = strings.TrimSpace(printerName)
	}
	if !isDirectPrinterSupported() || printerName == "" {
		jsonResponse(w, map[string]interface{}{
			"error": "Printer thermal langsung belum dipilih atau server bukan Windows desktop",
		}, 400)
		return
	}

	storeName := "BMart"
	storeAddr := ""
	storePhone := ""
	logoData := req.ReceiptLogoData
	_ = db.QueryRow("SELECT value FROM settings WHERE key='store_name'").Scan(&storeName)
	_ = db.QueryRow("SELECT value FROM settings WHERE key='store_address'").Scan(&storeAddr)
	_ = db.QueryRow("SELECT value FROM settings WHERE key='store_phone'").Scan(&storePhone)
	if logoData == "" {
		_ = db.QueryRow("SELECT value FROM settings WHERE key='receipt_logo_data'").Scan(&logoData)
	}

	segments := BuildTestReceiptESCPOSSegments(storeName, storeAddr, storePhone, logoData, printerName)
	if err := WriteRawSegmentsToWindowsPrinter(printerName, "BMart-Test-ESCPOS", segments); err != nil {
		logError("handleDirectPrintTest", err)
		jsonResponse(w, map[string]interface{}{"error": err.Error()}, 500)
		return
	}

	totalBytes := 0
	for _, seg := range segments {
		totalBytes += len(seg.Data)
	}
	jsonResponse(w, map[string]interface{}{
		"status":   "ok",
		"printer":  printerName,
		"bytes":    totalBytes,
		"segments": len(segments),
	}, 200)
}

func handleDirectOpenDrawer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrinterName string `json:"printer_name"`
	}
	decodeJSON(w, r, &req)

	printerName := strings.TrimSpace(req.PrinterName)
	if printerName == "" {
		_ = db.QueryRow("SELECT value FROM settings WHERE key='thermal_printer_name'").Scan(&printerName)
		printerName = strings.TrimSpace(printerName)
	}
	if !isDirectPrinterSupported() || printerName == "" {
		jsonResponse(w, map[string]interface{}{
			"error": "Printer thermal langsung belum dipilih atau server bukan Windows desktop",
		}, 400)
		return
	}

	kickBytes := BuildCashDrawerKickESCPOS()
	if err := WriteRawToWindowsPrinter(printerName, "BMart-Open-Drawer", kickBytes); err != nil {
		logError("handleDirectOpenDrawer", err)
		jsonResponse(w, map[string]interface{}{"error": err.Error()}, 500)
		return
	}

	jsonResponse(w, map[string]interface{}{
		"status":  "ok",
		"printer": printerName,
	}, 200)
}



