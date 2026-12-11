package main

import (
	"database/sql"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

type MobileRegisterReq struct {
	Name  string `json:"name"`
	Phone string `json:"phone"`
	Pin   string `json:"pin"`
	Email string `json:"email,omitempty"`
}

type MobileLoginReq struct {
	Phone string `json:"phone"`
	Pin   string `json:"pin"`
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
		// Existing POS member without mobile PIN yet -> activate mobile account & preserve points
		finalName := name
		if finalName == "" {
			finalName = existingName
		}
		finalEmail := email
		if finalEmail == "" {
			finalEmail = existingEmail
		}
		_, err = db.Exec(`UPDATE members SET name=?, phone=?, email=?, pin_hash=? WHERE id=?`,
			finalName, phone, finalEmail, pinHash, existingID)
		if err != nil {
			logError("handleMobileAuthRegister activate existing member", err)
			jsonResponse(w, map[string]string{"error": "Gagal mengaktifkan akun member"}, 500)
			return
		}
		jsonResponse(w, map[string]interface{}{
			"success": true,
			"message": "Akun member kasir Anda berhasil diaktifkan di aplikasi!",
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
	_, err = db.Exec(`INSERT INTO members (member_id, name, phone, email, pin_hash, points, tier, active, created_at)
		VALUES (?, ?, ?, ?, ?, 0, 'basic', 1, ?)`,
		memberID, name, phone, email, pinHash, createdAt)
	if err != nil {
		logError("handleMobileAuthRegister insert", err)
		jsonResponse(w, map[string]string{"error": "Gagal mendaftarkan member baru"}, 500)
		return
	}

	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "Pendaftaran member Baiturrahman Mart berhasil!",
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

	jsonResponse(w, map[string]interface{}{
		"success": true,
		"message": "Berhasil masuk!",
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
	memberID := strings.TrimSpace(r.URL.Query().Get("member_id"))
	rawPhone := strings.TrimSpace(r.URL.Query().Get("phone"))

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
