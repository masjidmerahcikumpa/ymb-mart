package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestCompareVersions(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"2.2.0", "2.2.0", 0},
		{"v2.2.0", "2.2.0", 0},
		{"2.2.0", "2.2.1", -1},
		{"2.2.2", "2.2.10", -1},
		{"2.3.0", "2.2.99", 1},
		{"2.2.1-beta", "2.2.2", -1},
		{"3.0.0", "2.99.99", 1},
	}
	for _, tc := range cases {
		if got := compareVersions(tc.a, tc.b); got != tc.want {
			t.Errorf("compareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestIsAllowedUpdateHost(t *testing.T) {
	manifest := defaultUpdateManifestURL
	if !isAllowedUpdateHost("https://github.com/masjidmerahcikumpa/ymb-mart/releases/download/v2.2.1/ymb-mart.exe", manifest) {
		t.Fatal("expected github.com https to be allowed")
	}
	if !isAllowedUpdateHost("https://objects.githubusercontent.com/some/path", manifest) {
		t.Fatal("expected objects.githubusercontent.com https to be allowed")
	}
	if isAllowedUpdateHost("http://github.com/masjidmerahcikumpa/ymb-mart/releases/download/v2.2.1/ymb-mart.exe", manifest) {
		t.Fatal("expected non-https github.com to be rejected")
	}
	if isAllowedUpdateHost("https://evil.example.com/ymb-mart.exe", manifest) {
		t.Fatal("expected arbitrary third-party host to be rejected")
	}
	if !isAllowedUpdateHost("http://127.0.0.1:9999/ymb-mart.exe", "http://127.0.0.1:9999/version.json") {
		t.Fatal("expected loopback match to be allowed in local test mode")
	}
}

func makeSyntheticPE(machine uint16, payloadSize int) []byte {
	if payloadSize < 256 {
		payloadSize = 256
	}
	buf := make([]byte, payloadSize)
	buf[0] = 'M'
	buf[1] = 'Z'
	const peOffset = 0x80
	binary.LittleEndian.PutUint32(buf[60:64], peOffset)
	copy(buf[peOffset:peOffset+4], []byte("PE\x00\x00"))
	binary.LittleEndian.PutUint16(buf[peOffset+4:peOffset+6], machine)
	return buf
}

func TestVerifyWindowsPEBinary(t *testing.T) {
	tmpDir := t.TempDir()

	validPath := filepath.Join(tmpDir, "valid.exe")
	if err := os.WriteFile(validPath, makeSyntheticPE(0x8664, 512), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyWindowsPEBinary(validPath, "amd64"); err != nil {
		t.Fatalf("expected valid amd64 PE to pass, got: %v", err)
	}
	if err := verifyWindowsPEBinary(validPath, "arm64"); err == nil {
		t.Fatal("expected architecture mismatch to fail")
	}

	invalidPath := filepath.Join(tmpDir, "html.exe")
	if err := os.WriteFile(invalidPath, []byte("<html>404 Not Found</html>"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := verifyWindowsPEBinary(invalidPath, "amd64"); err == nil {
		t.Fatal("expected HTML payload to fail PE verification")
	}
}

func TestExecuteSelfUpdate_SuccessAndChecksumFailure(t *testing.T) {
	origManifestURL := updateManifestURL
	origMinSize := minUpdateBinarySize
	origVersion := AppVersion
	defer func() {
		updateManifestURL = origManifestURL
		minUpdateBinarySize = origMinSize
		AppVersion = origVersion
		updateMu.Lock()
		updateInProgress = false
		updateMu.Unlock()
	}()

	AppVersion = "2.2.0"
	minUpdateBinarySize = 128

	oldPE := makeSyntheticPE(0x8664, 512)
	newPE := makeSyntheticPE(0x8664, 1024)
	copy(newPE[512:], []byte("NEW_BINARY_MARKER"))
	newSum := sha256.Sum256(newPE)
	newHex := hex.EncodeToString(newSum[:])

	var serveCorruptHash bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/version.json":
			hashToSend := newHex
			if serveCorruptHash {
				hashToSend = strings.Repeat("0", 64)
			}
			_ = json.NewEncoder(w).Encode(ReleaseManifest{
				Version:     "2.2.5",
				Tag:         "v2.2.5",
				AssetName:   "ymb-mart.exe",
				DownloadURL: srv.URL + "/ymb-mart.exe",
				SHA256:      hashToSend,
				Size:        int64(len(newPE)),
			})
		case "/ymb-mart.exe":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(newPE)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	updateManifestURL = srv.URL + "/version.json"

	tmpDir := t.TempDir()
	exePath := filepath.Join(tmpDir, "ymb-mart.exe")
	if err := os.WriteFile(exePath, oldPE, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. Checksum mismatch must fail and leave original binary intact
	serveCorruptHash = true
	err := executeSelfUpdate(context.Background(), exePath, "amd64")
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("expected SHA256 mismatch error, got: %v", err)
	}
	curBytes, _ := os.ReadFile(exePath)
	if len(curBytes) != len(oldPE) {
		t.Fatalf("expected original binary untouched after failed update, len=%d", len(curBytes))
	}
	if _, statErr := os.Stat(exePath + ".new"); !os.IsNotExist(statErr) {
		t.Fatal("expected .new temp file to be cleaned up on failure")
	}

	// 2. Valid checksum + valid PE swaps binary atomically and archives .old
	serveCorruptHash = false
	if err := executeSelfUpdate(context.Background(), exePath, "amd64"); err != nil {
		t.Fatalf("expected valid self-update to succeed, got: %v", err)
	}
	updatedBytes, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(updatedBytes) != len(newPE) || !strings.Contains(string(updatedBytes), "NEW_BINARY_MARKER") {
		t.Fatal("expected updated binary content after swap")
	}
	oldBackupBytes, err := os.ReadFile(exePath + ".old")
	if err != nil || len(oldBackupBytes) != len(oldPE) {
		t.Fatalf("expected original binary archived to .old, err=%v", err)
	}
}

func TestUpdateEndpointsAuthAndManifest(t *testing.T) {
	origManifestURL := updateManifestURL
	origVersion := AppVersion
	defer func() {
		updateManifestURL = origManifestURL
		AppVersion = origVersion
	}()

	AppVersion = "2.2.0"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(ReleaseManifest{
			Version:     "2.3.0",
			Tag:         "v2.3.0",
			AssetName:   "ymb-mart.exe",
			DownloadURL: srvURLPlaceholder(r.Host),
			SHA256:      strings.Repeat("a", 64),
			Size:        1024,
			Notes:       "Release baru",
		})
	}))
	defer srv.Close()
	updateManifestURL = srv.URL + "/version.json"

	mux := setupRouter()

	// 1. Unauthenticated access must return 401
	reqUnauth := httptest.NewRequest("GET", "/api/system/update-check", nil)
	rrUnauth := httptest.NewRecorder()
	mux.ServeHTTP(rrUnauth, reqUnauth)
	if rrUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated update-check, got %d", rrUnauth.Code)
	}

	// 2. Cashier session must be forbidden (401 from adminOnly)
	kasirTok := "test-kasir-updater-tok"
	sessionsMu.Lock()
	sessions[kasirTok] = &session{role: "kasir", username: "kasir1", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer deleteSession(kasirTok)

	reqKasir := httptest.NewRequest("GET", "/api/system/update-check", nil)
	reqKasir.Header.Set("Authorization", "Bearer "+kasirTok)
	rrKasir := httptest.NewRecorder()
	mux.ServeHTTP(rrKasir, reqKasir)
	if rrKasir.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for kasir role on update-check, got %d", rrKasir.Code)
	}

	// 3. Admin session receives manifest comparison
	adminTok := "test-admin-updater-tok"
	sessionsMu.Lock()
	sessions[adminTok] = &session{role: "admin", username: "admin", expiresAt: time.Now().Add(time.Hour)}
	sessionsMu.Unlock()
	defer deleteSession(adminTok)

	reqAdmin := httptest.NewRequest("GET", "/api/system/update-check", nil)
	reqAdmin.Header.Set("Authorization", "Bearer "+adminTok)
	rrAdmin := httptest.NewRecorder()
	mux.ServeHTTP(rrAdmin, reqAdmin)
	if rrAdmin.Code != http.StatusOK {
		t.Fatalf("expected 200 for admin update-check, got %d (%s)", rrAdmin.Code, rrAdmin.Body.String())
	}

	var res UpdateCheckResult
	if err := json.Unmarshal(rrAdmin.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if !res.UpdateAvailable || res.LatestVersion != "2.3.0" || res.CurrentVersion != "2.2.0" {
		t.Fatalf("unexpected update check result: %+v", res)
	}

	// 4. POST update-apply without CSRF must return 403
	reqNoCSRF := httptest.NewRequest("POST", "/api/system/update-apply", nil)
	reqNoCSRF.Header.Set("Authorization", "Bearer "+adminTok)
	rrNoCSRF := httptest.NewRecorder()
	mux.ServeHTTP(rrNoCSRF, reqNoCSRF)
	if rrNoCSRF.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for POST update-apply without CSRF, got %d", rrNoCSRF.Code)
	}
}

func TestRestartSynchronizationBlocksUntilDone(t *testing.T) {
	defer func() {
		restartInProgress.Store(false)
		restartDone = make(chan struct{})
		restartDoneOnce = sync.Once{}
	}()

	restartInProgress.Store(true)
	restartDone = make(chan struct{})
	restartDoneOnce = sync.Once{}

	exited := make(chan struct{})
	go func() {
		if restartInProgress.Load() {
			<-restartDone
		}
		close(exited)
	}()

	select {
	case <-exited:
		t.Fatal("expected main exit barrier to block until restartDone is closed")
	case <-time.After(50 * time.Millisecond):
	}

	// Idempotent close via sync.Once
	restartDoneOnce.Do(func() { close(restartDone) })
	restartDoneOnce.Do(func() { close(restartDone) })

	select {
	case <-exited:
	case <-time.After(1 * time.Second):
		t.Fatal("expected main exit barrier to unblock after restartDone is closed")
	}
}

func TestDownloadAndVerifyBinary_ResumesWithRange(t *testing.T) {
	origManifestURL := updateManifestURL
	origMinSize := minUpdateBinarySize
	defer func() {
		updateManifestURL = origManifestURL
		minUpdateBinarySize = origMinSize
		updateDownloadedBytes.Store(0)
		updateTotalBytes.Store(0)
		updateAttempt.Store(0)
		setUpdateStage("idle")
	}()

	minUpdateBinarySize = 128
	fullPE := makeSyntheticPE(0x8664, 1024)
	copy(fullPE[512:], []byte("SECOND_HALF_RESUME_OK"))
	sum := sha256.Sum256(fullPE)
	expectedHash := hex.EncodeToString(sum[:])

	var reqCount int
	var sawRange bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqCount++
		if reqCount == 1 {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not support Hijacker")
				http.Error(w, "no hijack", 500)
				return
			}
			conn, rw, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack failed: %v", err)
				return
			}
			_, _ = rw.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 1024\r\n\r\n")
			_, _ = rw.Write(fullPE[:512])
			_ = rw.Flush()
			_ = conn.Close()
			return
		}
		if r.Header.Get("Range") == "bytes=512-" {
			sawRange = true
			w.Header().Set("Content-Range", "bytes 512-1023/1024")
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(fullPE[512:])
			return
		}
		http.Error(w, "unexpected range header: "+r.Header.Get("Range"), 400)
	}))
	defer srv.Close()

	updateManifestURL = srv.URL + "/version.json"
	manifest := &ReleaseManifest{
		Version:     "2.3.99",
		Tag:         "v2.3.99",
		AssetName:   "ymb-mart.exe",
		DownloadURL: srv.URL + "/ymb-mart.exe",
		SHA256:      expectedHash,
		Size:        int64(len(fullPE)),
	}

	destPath := filepath.Join(t.TempDir(), "ymb-mart.exe.new")
	if err := downloadAndVerifyBinary(context.Background(), manifest, destPath, expectedHash, "amd64"); err != nil {
		t.Fatalf("expected resumed download to succeed, got: %v", err)
	}
	if reqCount != 2 || !sawRange {
		t.Fatalf("expected 2 requests with Range: bytes=512-, got reqCount=%d sawRange=%v", reqCount, sawRange)
	}
	gotBytes, err := os.ReadFile(destPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotBytes) != len(fullPE) || !strings.Contains(string(gotBytes), "SECOND_HALF_RESUME_OK") {
		t.Fatalf("unexpected resumed file content, len=%d", len(gotBytes))
	}
}

func srvURLPlaceholder(host string) string {
	return "http://" + host + "/ymb-mart.exe"
}
