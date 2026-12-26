package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type MobileRegisterReq struct {
	Name     string `json:"name"`
	Phone    string `json:"phone"`
	Pin      string `json:"pin"`
	Email    string `json:"email,omitempty"`
	MemberID string `json:"member_id,omitempty"`
}

type MobileLoginReq struct {
	Phone string `json:"phone"`
	Pin   string `json:"pin"`
}

func mobileAuthSecret() []byte {
	if s := strings.TrimSpace(os.Getenv("MOBILE_AUTH_SECRET")); s != "" {
		return []byte(s)
	}
	sum := sha256.Sum256(append([]byte("ymb-mobile-auth:"), csrfSecret...))
	return sum[:]
}

type mobileTokenPayload struct {
	MID string `json:"mid"`
	PH  string `json:"ph"`
	Exp int64  `json:"exp"`
}

func generateMobileToken(memberID, phone string) string {
	payload := mobileTokenPayload{
		MID: strings.TrimSpace(memberID),
		PH:  normalizeMobilePhone(phone),
		Exp: time.Now().Add(30 * 24 * time.Hour).Unix(),
	}
	raw, _ := json.Marshal(payload)
	enc := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, mobileAuthSecret())
	mac.Write([]byte("mb1." + enc))
	sig := hex.EncodeToString(mac.Sum(nil))
	return "mb1." + enc + "." + sig
}

func validateMobileToken(rawHeader string) (memberID, phone string, ok bool) {
	tok := normalizeSessionToken(rawHeader)
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] != "mb1" {
		return "", "", false
	}
	mac := hmac.New(sha256.New, mobileAuthSecret())
	mac.Write([]byte("mb1." + parts[1]))
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[2]), []byte(expectedSig)) {
		return "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", "", false
	}
	var payload mobileTokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", "", false
	}
	if payload.MID == "" || time.Now().Unix() >= payload.Exp {
		return "", "", false
	}
	return payload.MID, normalizeMobilePhone(payload.PH), true
}

type orderTokenPayload struct {
	OrderNo string `json:"ono"`
	Exp     int64  `json:"exp"`
}

func generateOrderToken(orderNo string) string {
	payload := orderTokenPayload{
		OrderNo: strings.TrimSpace(orderNo),
		Exp:     time.Now().Add(24 * time.Hour).Unix(),
	}
	raw, _ := json.Marshal(payload)
	enc := base64.RawURLEncoding.EncodeToString(raw)
	mac := hmac.New(sha256.New, mobileAuthSecret())
	mac.Write([]byte("ot1." + enc))
	sig := hex.EncodeToString(mac.Sum(nil))
	return "ot1." + enc + "." + sig
}

func validateOrderToken(tok, orderNo string) bool {
	tok = strings.TrimSpace(tok)
	orderNo = strings.TrimSpace(orderNo)
	if tok == "" || orderNo == "" {
		return false
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 || parts[0] != "ot1" {
		return false
	}
	mac := hmac.New(sha256.New, mobileAuthSecret())
	mac.Write([]byte("ot1." + parts[1]))
	expectedSig := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(parts[2]), []byte(expectedSig)) {
		return false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var payload orderTokenPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return false
	}
	return payload.OrderNo == orderNo && time.Now().Unix() < payload.Exp
}

func getMobileCaller(r *http.Request) (isStaff bool, memberID string, phone string, ok bool) {
	auth := r.Header.Get("Authorization")
	if auth == "" {
		return false, "", "", false
	}
	if _, valid := validateSession(auth); valid {
		return true, "", "", true
	}
	if mid, ph, valid := validateMobileToken(auth); valid {
		return false, mid, ph, true
	}
	return false, "", "", false
}

func verifyLegacyMemberClaim(reqName, reqMemberID, existingName, existingMemberID string) bool {
	if rm := strings.TrimSpace(reqMemberID); rm != "" && strings.EqualFold(rm, strings.TrimSpace(existingMemberID)) {
		return true
	}
	rn := strings.ToLower(strings.TrimSpace(reqName))
	en := strings.ToLower(strings.TrimSpace(existingName))
	if rn == "" || en == "" {
		return false
	}
	if rn == en {
		return true
	}
	// Allow matching significant name word (>= 3 chars) so e.g. "Fatimah" matches "Bu Fatimah"
	reqWords := strings.Fields(rn)
	exWords := strings.Fields(en)
	exSet := make(map[string]bool, len(exWords))
	for _, w := range exWords {
		if len(w) >= 3 {
			exSet[w] = true
		}
	}
	for _, w := range reqWords {
		if len(w) >= 3 && exSet[w] {
			return true
		}
	}
	return false
}

var nonDigitRe = regexp.MustCompile(`[^0-9]`)

func normalizeMobilePhone(raw string) string {
	digits := nonDigitRe.ReplaceAllString(strings.TrimSpace(raw), "")
	if digits == "" {
		return ""
	}
	if strings.HasPrefix(digits, "62") && len(digits) >= 10 {
		digits = "0" + digits[2:]
	} else if !strings.HasPrefix(digits, "0") {
		digits = "0" + digits
	}
	return digits
}

func isValidPin(pin string) bool {
	pin = strings.TrimSpace(pin)
	if len(pin) < 4 || len(pin) > 6 {
		return false
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func formatMemberTier(tier string) string {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case "platinum":
		return "PLATINUM"
	case "gold", "vip gold":
		return "VIP GOLD"
	case "silver":
		return "SILVER"
	default:
		return "REGULER"
	}
}

func findMemberByPhone(normalizedPhone string) (id int, memberID, name, phone, email, pinHash, tier, createdAt string, points int, err error) {
	// Match both exact normalized phone and legacy formatted phones (e.g., 0812-3456-7890)
	err = db.QueryRow(`SELECT id, member_id, name, phone, COALESCE(email, ''), COALESCE(pin_hash, ''), points, COALESCE(tier, 'basic'), COALESCE(created_at, '')
		FROM members
		WHERE active = 1 AND (
			phone = ?
			OR REPLACE(REPLACE(REPLACE(phone, '-', ''), ' ', ''), '+', '') = ?
			OR REPLACE(REPLACE(REPLACE(phone, '-', ''), ' ', ''), '+62', '0') = ?
		)
		ORDER BY id ASC LIMIT 1`,
		normalizedPhone, normalizedPhone, normalizedPhone,
	).Scan(&id, &memberID, &name, &phone, &email, &pinHash, &points, &tier, &createdAt)
	return
}

func handleMobileAuthRegister(w http.ResponseWriter, r *http.Request) {
	var req MobileRegisterReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}

	name := strings.TrimSpace(req.Name)
	phone := normalizeMobilePhone(req.Phone)
	pin := strings.TrimSpace(req.Pin)
	email := strings.TrimSpace(req.Email)

	if len(name) < 2 {
		jsonResponse(w, map[string]string{"error": "Nama lengkap minimal 2 karakter"}, 400)
		return
	}
	if len(phone) < 9 || len(phone) > 15 {
		jsonResponse(w, map[string]string{"error": "Nomor WhatsApp/HP tidak valid (9-15 digit)"}, 400)
		return
	}
	if !isValidPin(pin) {
		jsonResponse(w, map[string]string{"error": "PIN harus berupa 4 sampai 6 digit angka"}, 400)
		return
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.DefaultCost)
	if err != nil {
		logError("handleMobileAuthRegister bcrypt", err)
		jsonResponse(w, map[string]string{"error": "Gagal memproses PIN"}, 500)
		return
	}
	pinHash := string(hashBytes)

	// Check if phone already registered
	existingID, existingMemberID, existingName, _, existingEmail, existingPinHash, existingTier, existingCreatedAt, existingPoints, err := findMemberByPhone(phone)
	if err == nil {
		if existingPinHash != "" {
			jsonResponse(w, map[string]interface{}{
				"error": "Nomor HP ini sudah terdaftar sebagai member. Silakan masuk menggunakan PIN Anda.",
				"code":  "ALREADY_REGISTERED",
			}, 409)
			return
		}
		// Existing POS member without mobile PIN yet -> verify identity before activating
		if !verifyLegacyMemberClaim(name, req.MemberID, existingName, existingMemberID) {
			jsonResponse(w, map[string]interface{}{
				"error": "Untuk mengaktifkan akun member kasir lama, masukkan Nama Lengkap atau ID Member yang sesuai data kasir.",
				"code":  "MEMBER_VERIFICATION_FAILED",
			}, 403)
			return
		}
		finalName := name
		if finalName == "" {
			finalName = existingName
		}
		finalEmail := email
		if finalEmail == "" {
			finalEmail = existingEmail
		}
		_, err = db.Exec(`UPDATE members SET name=?, phone=?, email=?, pin_hash=?, sync_status='pending' WHERE id=?`,
			finalName, phone, finalEmail, pinHash, existingID)
		if err != nil {
			logError("handleMobileAuthRegister activate existing member", err)
			jsonResponse(w, map[string]string{"error": "Gagal mengaktifkan akun member"}, 500)
			return
		}
		go TriggerSync()
		token := generateMobileToken(existingMemberID, phone)
		jsonResponse(w, map[string]interface{}{
			"success": true,
			"message": "Akun member kasir Anda berhasil diaktifkan di aplikasi!",
			"token":   token,
			"member": map[string]interface{}{
				"member_id":   existingMemberID,
				"name":        finalName,
				"phone":       phone,
				"email":       finalEmail,
				"points":      existingPoints,
				"tier":        formatMemberTier(existingTier),
				"joined_date": existingCreatedAt,
			},
		}, 201)
		return
	} else if err != sql.ErrNoRows {
		logError("handleMobileAuthRegister lookup", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}

	// Create brand new member
	memberID := fmt.Sprintf("YMB-%s", strings.ToUpper(generateID("", 4)))
	createdAt := now()
	_, err = db.Exec(`INSERT INTO members (member_id, name, phone, email, pin_hash, points, tier, active, created_at, sync_status)
		VALUES (?, ?, ?, ?, ?, 0, 'basic', 1, ?, 'pending')`,
		memberID, name, phone, email, pinHash, createdAt)
	if err != nil {
		logError("handleMobileAuthRegister insert", err)
		jsonResponse(w, map[string]string{"error": "Gagal mendaftarkan member baru"}, 500)
		return
	}
	go TriggerSync()

	token := generateMobileToken(memberID, phone)
	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "Pendaftaran member Baiturrahman Mart berhasil!",
		"token":   token,
		"member": map[string]interface{}{
			"member_id":   memberID,
			"name":        name,
			"phone":       phone,
			"email":       email,
			"points":      0,
			"tier":        "REGULER",
			"joined_date": createdAt,
		},
	}, 201)
}

func handleMobileAuthLogin(w http.ResponseWriter, r *http.Request) {
	var req MobileLoginReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}

	phone := normalizeMobilePhone(req.Phone)
	pin := strings.TrimSpace(req.Pin)
	if !checkRateLimit("mobile_login:"+clientIP(r)+":"+phone, 10, 5*time.Minute) {
		jsonResponse(w, map[string]string{"error": "Terlalu banyak percobaan login. Silakan coba lagi beberapa menit lagi."}, 429)
		return
	}
	if len(phone) < 9 {
		jsonResponse(w, map[string]string{"error": "Masukkan nomor WhatsApp/HP yang valid"}, 400)
		return
	}
	if !isValidPin(pin) {
		jsonResponse(w, map[string]string{"error": "PIN harus 4 sampai 6 digit angka"}, 400)
		return
	}

	_, memberID, name, dbPhone, email, pinHash, tier, createdAt, points, err := findMemberByPhone(phone)
	if err == sql.ErrNoRows {
		jsonResponse(w, map[string]interface{}{
			"error": "Nomor HP belum terdaftar. Silakan pilih tab Daftar untuk membuat akun member.",
			"code":  "NOT_FOUND",
		}, 401)
		return
	}
	if err != nil {
		logError("handleMobileAuthLogin lookup", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}

	if pinHash == "" {
		jsonResponse(w, map[string]interface{}{
			"error": "Nomor Anda sudah terdaftar di kasir tetapi belum punya PIN aplikasi. Silakan pilih tab Daftar untuk membuat PIN.",
			"code":  "PIN_NOT_SET",
		}, 403)
		return
	}

	if err := bcrypt.CompareHashAndPassword([]byte(pinHash), []byte(pin)); err != nil {
		jsonResponse(w, map[string]interface{}{
			"error": "PIN salah. Silakan periksa kembali PIN Anda.",
			"code":  "INVALID_PIN",
		}, 401)
		return
	}

	token := generateMobileToken(memberID, dbPhone)
	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "Berhasil masuk!",
		"token":   token,
		"member": map[string]interface{}{
			"member_id":   memberID,
			"name":        name,
			"phone":       dbPhone,
			"email":       email,
			"points":      points,
			"tier":        formatMemberTier(tier),
			"joined_date": createdAt,
		},
	}, 200)
}

func handleMobileAuthProfile(w http.ResponseWriter, r *http.Request) {
	isStaff, callerMID, callerPhone, ok := getMobileCaller(r)
	if !ok {
		jsonResponse(w, map[string]string{"error": "Login required"}, 401)
		return
	}

	memberID := strings.TrimSpace(r.URL.Query().Get("member_id"))
	rawPhone := strings.TrimSpace(r.URL.Query().Get("phone"))

	if !isStaff {
		if memberID != "" && memberID != callerMID {
			jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
			return
		}
		if rawPhone != "" && normalizeMobilePhone(rawPhone) != callerPhone {
			jsonResponse(w, map[string]string{"error": "Forbidden"}, 403)
			return
		}
		memberID = callerMID
	}

	var (
		dbMemberID, name, phone, email, tier, createdAt string
		points                                          int
		err                                             error
	)

	if memberID != "" {
		err = db.QueryRow(`SELECT member_id, name, phone, COALESCE(email, ''), points, COALESCE(tier, 'basic'), COALESCE(created_at, '')
			FROM members WHERE member_id = ? AND active = 1`, memberID).
			Scan(&dbMemberID, &name, &phone, &email, &points, &tier, &createdAt)
	} else if rawPhone != "" {
		norm := normalizeMobilePhone(rawPhone)
		_, dbMemberID, name, phone, email, _, tier, createdAt, points, err = findMemberByPhone(norm)
	} else {
		jsonResponse(w, map[string]string{"error": "Parameter member_id atau phone wajib diisi"}, 400)
		return
	}

	if err == sql.ErrNoRows {
		jsonResponse(w, map[string]string{"error": "Member tidak ditemukan"}, 404)
		return
	}
	if err != nil {
		logError("handleMobileAuthProfile", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}

	jsonResponse(w, map[string]interface{}{
		"success": true,
		"member": map[string]interface{}{
			"member_id":   dbMemberID,
			"name":        name,
			"phone":       phone,
			"email":       email,
			"points":      points,
			"tier":        formatMemberTier(tier),
			"joined_date": createdAt,
		},
	}, 200)
}

type MobileUpdateProfileReq struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

func handleMobileAuthUpdateProfile(w http.ResponseWriter, r *http.Request) {
	isStaff, callerMID, _, ok := getMobileCaller(r)
	if !ok || (isStaff && callerMID == "") {
		jsonResponse(w, map[string]string{"error": "Login member diperlukan"}, 401)
		return
	}

	var req MobileUpdateProfileReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}

	name := strings.TrimSpace(req.Name)
	email := strings.TrimSpace(req.Email)
	if len(name) < 2 {
		jsonResponse(w, map[string]string{"error": "Nama lengkap minimal 2 karakter"}, 400)
		return
	}

	res, err := db.Exec(`UPDATE members SET name=?, email=?, sync_status='pending' WHERE member_id=? AND active=1`,
		name, email, callerMID)
	if err != nil {
		logError("handleMobileAuthUpdateProfile", err)
		jsonResponse(w, map[string]string{"error": "Gagal memperbarui profil"}, 500)
		return
	}
	if aff, _ := res.RowsAffected(); aff == 0 {
		jsonResponse(w, map[string]string{"error": "Member tidak ditemukan"}, 404)
		return
	}

	go TriggerSync()

	var dbMemberID, dbName, dbPhone, dbEmail, tier, createdAt string
	var points int
	if err := db.QueryRow(`SELECT member_id, name, phone, COALESCE(email,''), points, COALESCE(tier,'basic'), COALESCE(created_at,'')
		FROM members WHERE member_id=? AND active=1`, callerMID).
		Scan(&dbMemberID, &dbName, &dbPhone, &dbEmail, &points, &tier, &createdAt); err != nil {
		logError("handleMobileAuthUpdateProfile reload", err)
		jsonResponse(w, map[string]string{"error": "Profil diperbarui namun gagal memuat ulang data"}, 500)
		return
	}

	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "Profil berhasil diperbarui",
		"member": map[string]interface{}{
			"member_id":   dbMemberID,
			"name":        dbName,
			"phone":       dbPhone,
			"email":       dbEmail,
			"points":      points,
			"tier":        formatMemberTier(tier),
			"joined_date": createdAt,
		},
	}, 200)
}

type MobileChangePinReq struct {
	OldPin string `json:"old_pin"`
	NewPin string `json:"new_pin"`
}

func handleMobileAuthChangePIN(w http.ResponseWriter, r *http.Request) {
	isStaff, callerMID, _, ok := getMobileCaller(r)
	if !ok || (isStaff && callerMID == "") {
		jsonResponse(w, map[string]string{"error": "Login member diperlukan"}, 401)
		return
	}

	if !checkRateLimit("mobile_change_pin:"+clientIP(r)+":"+callerMID, 5, time.Minute) {
		jsonResponse(w, map[string]string{"error": "Terlalu banyak percobaan ubah PIN. Tunggu 1 menit."}, 429)
		return
	}

	var req MobileChangePinReq
	if err := decodeJSON(w, r, &req); err != nil {
		jsonResponse(w, map[string]string{"error": "Format request tidak valid"}, 400)
		return
	}

	oldPin := strings.TrimSpace(req.OldPin)
	newPin := strings.TrimSpace(req.NewPin)
	if !isValidPin(oldPin) || !isValidPin(newPin) {
		jsonResponse(w, map[string]string{"error": "PIN lama dan PIN baru harus berupa 4–6 digit angka"}, 400)
		return
	}

	var currentHash string
	err := db.QueryRow(`SELECT COALESCE(pin_hash,'') FROM members WHERE member_id=? AND active=1`, callerMID).Scan(&currentHash)
	if err == sql.ErrNoRows {
		jsonResponse(w, map[string]string{"error": "Member tidak ditemukan"}, 404)
		return
	}
	if err != nil {
		logError("handleMobileAuthChangePIN lookup", err)
		jsonResponse(w, map[string]string{"error": "Database error"}, 500)
		return
	}
	if currentHash == "" || bcrypt.CompareHashAndPassword([]byte(currentHash), []byte(oldPin)) != nil {
		jsonResponse(w, map[string]interface{}{
			"error": "PIN lama tidak sesuai",
			"code":  "INVALID_PIN",
		}, 401)
		return
	}

	hashBytes, err := bcrypt.GenerateFromPassword([]byte(newPin), bcrypt.DefaultCost)
	if err != nil {
		logError("handleMobileAuthChangePIN bcrypt", err)
		jsonResponse(w, map[string]string{"error": "Gagal memproses PIN baru"}, 500)
		return
	}

	if _, err := db.Exec(`UPDATE members SET pin_hash=?, sync_status='pending' WHERE member_id=? AND active=1`, string(hashBytes), callerMID); err != nil {
		logError("handleMobileAuthChangePIN update", err)
		jsonResponse(w, map[string]string{"error": "Gagal memperbarui PIN"}, 500)
		return
	}

	go TriggerSync()
	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "PIN berhasil diperbarui",
	}, 200)
}
