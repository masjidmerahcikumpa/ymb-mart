package main

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// AppVersion holds the semantic version of the running binary (overridden via -ldflags at build time).
var AppVersion = "2.3.3"

const (
	defaultUpdateManifestURL  = "https://github.com/masjidmerahcikumpa/ymb-mart/releases/latest/download/version.json"
	maxUpdateDownloadBytes    = 200 * 1024 * 1024
	maxUpdateDownloadAttempts = 4
	updateIdleReadTimeout     = 45 * time.Second
)

var (
	updateManifestURL           = defaultUpdateManifestURL
	minUpdateBinarySize   int64 = 5 * 1024 * 1024
	updateMu              sync.Mutex
	updateInProgress      bool
	updateStage           = "idle"
	updateDownloadedBytes atomic.Int64
	updateTotalBytes      atomic.Int64
	updateAttempt         atomic.Int32
	skipRestartForTest    bool
	restartInProgress     atomic.Bool
	restartDone           = make(chan struct{})
	restartDoneOnce       sync.Once
)

func setUpdateStage(stage string) {
	updateMu.Lock()
	updateStage = stage
	updateMu.Unlock()
}

func handleUpdateProgress(w http.ResponseWriter, r *http.Request) {
	updateMu.Lock()
	inProgress := updateInProgress
	stage := updateStage
	updateMu.Unlock()

	downloaded := updateDownloadedBytes.Load()
	total := updateTotalBytes.Load()
	attempt := int(updateAttempt.Load())
	percent := 0
	if total > 0 {
		percent = int((downloaded * 100) / total)
		if percent > 100 {
			percent = 100
		}
		if percent < 0 {
			percent = 0
		}
	}

	jsonResponse(w, map[string]interface{}{
		"in_progress":      inProgress,
		"stage":            stage,
		"downloaded_bytes": downloaded,
		"total_bytes":      total,
		"percent":          percent,
		"attempt":          attempt,
		"max_attempts":     maxUpdateDownloadAttempts,
	}, 200)
}

type idleTimeoutConn struct {
	net.Conn
	timeout time.Duration
}

func (c *idleTimeoutConn) Read(p []byte) (int, error) {
	if c.timeout > 0 {
		_ = c.Conn.SetReadDeadline(time.Now().Add(c.timeout))
	}
	return c.Conn.Read(p)
}

func newUpdateDownloadClient(manifestURL string) *http.Client {
	dialer := &net.Dialer{
		Timeout:   20 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return &idleTimeoutConn{Conn: conn, timeout: updateIdleReadTimeout}, nil
		},
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		IdleConnTimeout:       60 * time.Second,
	}
	return &http.Client{
		Timeout:   0,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("terlalu banyak redirect")
			}
			if !isAllowedUpdateHost(req.URL.String(), manifestURL) {
				return fmt.Errorf("host redirect tidak diizinkan: %s", req.URL.Hostname())
			}
			return nil
		},
	}
}

// ReleaseManifest describes the latest release artifact hosted on GitHub Releases.
type ReleaseManifest struct {
	Version     string `json:"version"`
	Tag         string `json:"tag"`
	AssetName   string `json:"asset_name"`
	DownloadURL string `json:"download_url"`
	SHA256      string `json:"sha256"`
	Size        int64  `json:"size"`
	PublishedAt string `json:"published_at"`
	Notes       string `json:"notes"`
}

// UpdateCheckResult is returned by GET /api/system/update-check.
type UpdateCheckResult struct {
	CurrentVersion  string `json:"current_version"`
	LatestVersion   string `json:"latest_version"`
	LatestTag       string `json:"latest_tag,omitempty"`
	UpdateAvailable bool   `json:"update_available"`
	CanSelfUpdate   bool   `json:"can_self_update"`
	Reason          string `json:"reason,omitempty"`
	DownloadURL     string `json:"download_url,omitempty"`
	Size            int64  `json:"size,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	PublishedAt     string `json:"published_at,omitempty"`
	Notes           string `json:"notes,omitempty"`
	Platform        string `json:"platform"`
	PendingSync     int    `json:"pending_sync"`
}

func getEffectiveManifestURL() string {
	if envURL := strings.TrimSpace(os.Getenv("YMB_UPDATE_MANIFEST_URL")); envURL != "" {
		return envURL
	}
	return updateManifestURL
}

func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	v = strings.TrimPrefix(v, "v")
	v = strings.TrimPrefix(v, "V")
	if idx := strings.IndexAny(v, "+-"); idx >= 0 {
		v = v[:idx]
	}
	return v
}

// compareVersions returns -1 if a < b, 0 if a == b, and 1 if a > b.
func compareVersions(a, b string) int {
	aRaw := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(a), "v"), "V")
	bRaw := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(b), "v"), "V")
	aPre := ""
	bPre := ""
	if idx := strings.IndexByte(aRaw, '-'); idx >= 0 {
		aPre = aRaw[idx+1:]
	}
	if idx := strings.IndexByte(bRaw, '-'); idx >= 0 {
		bPre = bRaw[idx+1:]
	}

	pa := strings.Split(normalizeVersion(a), ".")
	pb := strings.Split(normalizeVersion(b), ".")
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) && pa[i] != "" {
			va, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) && pb[i] != "" {
			vb, _ = strconv.Atoi(pb[i])
		}
		if va < vb {
			return -1
		}
		if va > vb {
			return 1
		}
	}
	if aPre == "" && bPre != "" {
		return 1
	}
	if aPre != "" && bPre == "" {
		return -1
	}
	if aPre < bPre {
		return -1
	}
	if aPre > bPre {
		return 1
	}
	return 0
}

func canSelfUpdateEnv(exePath string) (bool, string) {
	if os.Getenv("VERCEL") == "1" {
		return false, "Versi Cloud Vercel diperbarui otomatis melalui GitHub"
	}
	if runtime.GOOS != "windows" {
		return false, "Auto-update binary hanya tersedia untuk PC kasir Windows (.exe)"
	}
	lower := strings.ToLower(exePath)
	if !strings.HasSuffix(lower, ".exe") || strings.Contains(lower, "go-build") {
		return false, "Auto-update dinonaktifkan saat mode development (go run / go test)"
	}
	return true, ""
}

func isAllowedUpdateHost(rawURL string, manifestURL string) bool {
	u, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// Allow loopback HTTP/HTTPS only if manifest URL itself points to loopback (tests/staging).
	if mURL, err := url.Parse(manifestURL); err == nil {
		mHost := strings.ToLower(mURL.Hostname())
		if (mHost == "127.0.0.1" || mHost == "localhost") && host == mHost {
			return true
		}
	}
	if u.Scheme != "https" {
		return false
	}
	if host == "github.com" {
		if !strings.HasPrefix(strings.ToLower(u.Path), "/masjidmerahcikumpa/ymb-mart/") {
			return false
		}
		return true
	}
	allowed := []string{
		"objects.githubusercontent.com",
		"release-assets.githubusercontent.com",
		"github-releases.githubusercontent.com",
	}
	for _, a := range allowed {
		if host == a || strings.HasSuffix(host, "."+a) {
			return true
		}
	}
	return false
}

func newUpdateHTTPClient(timeout time.Duration, manifestURL string) *http.Client {
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("terlalu banyak redirect")
			}
			if !isAllowedUpdateHost(req.URL.String(), manifestURL) {
				return fmt.Errorf("host redirect tidak diizinkan: %s", req.URL.Hostname())
			}
			return nil
		},
	}
}

func fetchReleaseManifest(ctx context.Context) (*ReleaseManifest, error) {
	manifestURL := getEffectiveManifestURL()
	if !isAllowedUpdateHost(manifestURL, manifestURL) {
		return nil, fmt.Errorf("URL manifest update tidak valid")
	}

	req, err := http.NewRequestWithContext(ctx, "GET", manifestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "BMart-Updater/"+normalizeVersion(AppVersion))
	req.Header.Set("Cache-Control", "no-cache")

	client := newUpdateHTTPClient(15*time.Second, manifestURL)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("gagal menghubungi server rilis: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf("belum ada rilis .exe yang dipublikasikan di GitHub Releases")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server rilis merespons HTTP %d", resp.StatusCode)
	}

	var manifest ReleaseManifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&manifest); err != nil {
		return nil, fmt.Errorf("format manifest versi tidak valid: %w", err)
	}
	if strings.TrimSpace(manifest.Version) == "" || strings.TrimSpace(manifest.DownloadURL) == "" {
		return nil, fmt.Errorf("data versi atau URL unduhan kosong pada manifest")
	}
	if !isAllowedUpdateHost(manifest.DownloadURL, manifestURL) {
		return nil, fmt.Errorf("URL unduhan binary tidak berasal dari domain GitHub resmi")
	}
	return &manifest, nil
}

// verifyWindowsPEBinary ensures the downloaded file is a valid Windows PE executable.
func verifyWindowsPEBinary(path string, expectedArch string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	var dosHdr [64]byte
	if _, err := io.ReadFull(f, dosHdr[:]); err != nil {
		return fmt.Errorf("file executable terlalu kecil atau rusak")
	}
	if dosHdr[0] != 'M' || dosHdr[1] != 'Z' {
		return fmt.Errorf("header file bukan executable Windows (bukan MZ)")
	}
	peOffset := binary.LittleEndian.Uint32(dosHdr[60:64])
	if peOffset < 64 || peOffset > 4096 {
		return fmt.Errorf("offset header PE tidak valid")
	}
	if _, err := f.Seek(int64(peOffset), io.SeekStart); err != nil {
		return fmt.Errorf("gagal membaca header PE")
	}
	var peHdr [6]byte
	if _, err := io.ReadFull(f, peHdr[:]); err != nil {
		return fmt.Errorf("header PE terpotong")
	}
	if string(peHdr[0:4]) != "PE\x00\x00" {
		return fmt.Errorf("signature PE Windows tidak valid")
	}
	if expectedArch != "" {
		machine := binary.LittleEndian.Uint16(peHdr[4:6])
		expectedMachine := map[string]uint16{
			"amd64": 0x8664,
			"arm64": 0xaa64,
			"386":   0x014c,
		}[expectedArch]
		if expectedMachine != 0 && machine != expectedMachine {
			return fmt.Errorf("arsitektur binary (0x%04x) tidak cocok dengan sistem (%s)", machine, expectedArch)
		}
	}
	return nil
}

func checkPendingSyncCount() int {
	if db == nil {
		return 0
	}
	return GetSyncStatus().PendingCount
}

func handleCheckUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "GET" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}

	exePath, _ := os.Executable()
	canUpdate, reason := canSelfUpdateEnv(exePath)

	result := UpdateCheckResult{
		CurrentVersion: normalizeVersion(AppVersion),
		CanSelfUpdate:  canUpdate,
		Reason:         reason,
		Platform:       fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH),
		PendingSync:    checkPendingSyncCount(),
	}

	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()

	manifest, err := fetchReleaseManifest(ctx)
	if err != nil {
		if result.Reason == "" {
			result.Reason = err.Error()
		} else {
			result.Reason = result.Reason + " | " + err.Error()
		}
		result.LatestVersion = result.CurrentVersion
		jsonResponse(w, result, 200)
		return
	}

	latestClean := normalizeVersion(manifest.Version)
	result.LatestVersion = latestClean
	result.LatestTag = manifest.Tag
	result.DownloadURL = manifest.DownloadURL
	result.Size = manifest.Size
	result.SHA256 = manifest.SHA256
	result.PublishedAt = manifest.PublishedAt
	result.Notes = manifest.Notes
	result.UpdateAvailable = compareVersions(result.CurrentVersion, latestClean) < 0

	jsonResponse(w, result, 200)
}

func handleApplyUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, 405)
		return
	}

	exePath, err := os.Executable()
	if err != nil {
		jsonResponse(w, map[string]string{"error": "Gagal mendeteksi lokasi executable"}, 500)
		return
	}
	if ok, reason := canSelfUpdateEnv(exePath); !ok {
		jsonResponse(w, map[string]string{"error": reason}, 400)
		return
	}

	dlCtx, dlCancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer dlCancel()

	if err := executeSelfUpdate(dlCtx, exePath, runtime.GOARCH); err != nil {
		jsonResponse(w, map[string]string{"error": err.Error()}, 500)
		return
	}

	jsonResponse(w, map[string]string{
		"status":  "restarting",
		"message": "Pembaruan berhasil diunduh dan diverifikasi. Aplikasi sedang restart otomatis...",
	}, 200)

	if !skipRestartForTest {
		restartInProgress.Store(true)
		go performGracefulRestart(exePath)
	}
}

func executeSelfUpdate(ctx context.Context, exePath string, expectedArch string) error {
	updateMu.Lock()
	if updateInProgress {
		updateMu.Unlock()
		return fmt.Errorf("proses pembaruan sedang berjalan, harap tunggu")
	}
	updateInProgress = true
	updateMu.Unlock()

	keepLock := false
	defer func() {
		if !keepLock {
			updateMu.Lock()
			updateInProgress = false
			updateStage = "idle"
			updateMu.Unlock()
		}
	}()

	// Verify directory write permission before downloading
	exeDir := filepath.Dir(exePath)
	probe, pErr := os.CreateTemp(exeDir, ".ymb-write-check-*")
	if pErr != nil {
		return fmt.Errorf("folder aplikasi tidak dapat ditulisi (perlu izin admin): %w", pErr)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)

	manifest, err := fetchReleaseManifest(ctx)
	if err != nil {
		return err
	}
	if compareVersions(AppVersion, manifest.Version) >= 0 {
		return fmt.Errorf("aplikasi sudah menggunakan versi terbaru (%s)", normalizeVersion(AppVersion))
	}

	expectedHash := strings.ToLower(strings.TrimSpace(manifest.SHA256))
	if len(expectedHash) != 64 {
		return fmt.Errorf("checksum SHA256 pada manifest rilis tidak valid")
	}

	newPath := exePath + ".new"
	oldPath := exePath + ".old"
	_ = os.Remove(newPath)

	if err := downloadAndVerifyBinary(ctx, manifest, newPath, expectedHash, expectedArch); err != nil {
		_ = os.Remove(newPath)
		return err
	}

	// Best-effort sync flush before swapping binary
	if cloudDB != nil && !skipRestartForTest && os.Getenv("VERCEL") != "1" {
		_ = DoSync()
	}

	// Lock checkoutMu across WAL checkpoint + atomic swap
	checkoutMu.Lock()
	defer checkoutMu.Unlock()

	if db != nil && os.Getenv("VERCEL") != "1" {
		db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	}

	if err := os.Remove(oldPath); err != nil && !os.IsNotExist(err) {
		_ = os.Remove(newPath)
		return fmt.Errorf("gagal menghapus backup binary lama (.old): %w", err)
	}
	if err := os.Rename(exePath, oldPath); err != nil {
		_ = os.Remove(newPath)
		return fmt.Errorf("gagal mengarsipkan binary lama: %w", err)
	}

	if err := os.Rename(newPath, exePath); err != nil {
		// Rollback immediately to avoid leaving missing exe
		_ = os.Rename(oldPath, exePath)
		_ = os.Remove(newPath)
		return fmt.Errorf("gagal memasang binary baru (rollback berhasil): %w", err)
	}

	if !skipRestartForTest {
		keepLock = true
		setUpdateStage("restarting")
	}
	return nil
}

func downloadAndVerifyBinary(ctx context.Context, manifest *ReleaseManifest, destPath, expectedHash, expectedArch string) error {
	if manifest.Size <= 0 {
		return fmt.Errorf("ukuran file pada manifest tidak valid")
	}
	manifestURL := getEffectiveManifestURL()
	client := newUpdateDownloadClient(manifestURL)
	defer client.CloseIdleConnections()

	updateTotalBytes.Store(manifest.Size)
	updateDownloadedBytes.Store(0)
	setUpdateStage("downloading")

	var lastErr error
	var downloaded int64
	buf := make([]byte, 32*1024)

	for attempt := 1; attempt <= maxUpdateDownloadAttempts; attempt++ {
		updateAttempt.Store(int32(attempt))

		var offset int64
		if fi, statErr := os.Stat(destPath); statErr == nil && fi.Size() > 0 && fi.Size() < manifest.Size {
			offset = fi.Size()
		} else {
			_ = os.Remove(destPath)
			offset = 0
		}
		updateDownloadedBytes.Store(offset)

		req, err := http.NewRequestWithContext(ctx, "GET", manifest.DownloadURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "BMart-Updater/"+normalizeVersion(AppVersion))
		if offset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		}

		resp, err := client.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("gagal mengunduh file pembaruan: %w", err)
			if ctx.Err() != nil || attempt == maxUpdateDownloadAttempts {
				break
			}
			time.Sleep(time.Duration(attempt) * time.Second)
			continue
		}

		var out *os.File
		var openErr error
		switch resp.StatusCode {
		case http.StatusPartialContent:
			if offset > 0 {
				out, openErr = os.OpenFile(destPath, os.O_WRONLY|os.O_APPEND, 0755)
			} else {
				out, openErr = os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
			}
		case http.StatusOK:
			offset = 0
			updateDownloadedBytes.Store(0)
			out, openErr = os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0755)
		default:
			status := resp.StatusCode
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("unduhan pembaruan gagal (HTTP %d)", status)
			if status >= 400 && status < 500 && status != http.StatusTooManyRequests && status != http.StatusRequestTimeout {
				return lastErr
			}
			if ctx.Err() != nil || attempt == maxUpdateDownloadAttempts {
				return lastErr
			}
			time.Sleep(time.Duration(attempt) * time.Second)
			continue
		}
		if openErr != nil {
			_ = resp.Body.Close()
			return fmt.Errorf("gagal membuat file sementara pembaruan: %w", openErr)
		}

		var readErr error
		for {
			if offset > maxUpdateDownloadBytes {
				readErr = fmt.Errorf("ukuran file pembaruan melebihi batas aman")
				break
			}
			n, rErr := resp.Body.Read(buf)
			if n > 0 {
				wn, wErr := out.Write(buf[:n])
				if wErr != nil {
					readErr = fmt.Errorf("gagal menulis file pembaruan: %w", wErr)
					break
				}
				if wn != n {
					readErr = io.ErrShortWrite
					break
				}
				offset += int64(wn)
				updateDownloadedBytes.Store(offset)
			}
			if rErr != nil {
				if rErr == io.EOF {
					break
				}
				readErr = fmt.Errorf("gagal menulis file pembaruan: %w", rErr)
				break
			}
		}

		closeErr := out.Close()
		_ = resp.Body.Close()

		if closeErr != nil && readErr == nil {
			readErr = fmt.Errorf("gagal menutup file pembaruan: %w", closeErr)
		}
		if readErr == nil {
			if offset == manifest.Size {
				downloaded = offset
				lastErr = nil
				break
			}
			if offset > manifest.Size {
				return fmt.Errorf("ukuran file tidak sesuai manifest (unduh %d, seharusnya %d bytes)", offset, manifest.Size)
			}
			lastErr = fmt.Errorf("unduhan terputus sebelum selesai (%d/%d bytes)", offset, manifest.Size)
		} else {
			lastErr = readErr
		}

		if ctx.Err() != nil || attempt == maxUpdateDownloadAttempts {
			break
		}
		time.Sleep(time.Duration(attempt) * time.Second)
	}

	if lastErr != nil {
		return lastErr
	}
	if downloaded > maxUpdateDownloadBytes {
		return fmt.Errorf("ukuran file pembaruan melebihi batas aman")
	}
	if downloaded < minUpdateBinarySize {
		return fmt.Errorf("ukuran file pembaruan tidak valid (%d bytes)", downloaded)
	}
	if downloaded != manifest.Size {
		return fmt.Errorf("ukuran file tidak sesuai manifest (unduh %d, seharusnya %d bytes)", downloaded, manifest.Size)
	}

	setUpdateStage("verifying")
	f, err := os.Open(destPath)
	if err != nil {
		return fmt.Errorf("gagal membaca file pembaruan untuk verifikasi: %w", err)
	}
	hasher := sha256.New()
	_, hashErr := io.Copy(hasher, f)
	_ = f.Close()
	if hashErr != nil {
		return fmt.Errorf("gagal menghitung checksum SHA256: %w", hashErr)
	}

	actualHash := hex.EncodeToString(hasher.Sum(nil))
	if actualHash != expectedHash {
		return fmt.Errorf("verifikasi keamanan SHA256 gagal (file rusak/korup)")
	}

	if err := verifyWindowsPEBinary(destPath, expectedArch); err != nil {
		return err
	}

	return nil
}

func performGracefulRestart(exePath string) {
	defer restartDoneOnce.Do(func() { close(restartDone) })

	// Wait briefly so HTTP response finishes writing to browser
	time.Sleep(400 * time.Millisecond)

	if httpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		_ = httpServer.Shutdown(ctx)
		cancel()
		// Force-close lingering keep-alive / WebSocket connections holding port :8070
		_ = httpServer.Close()
	}

	if db != nil {
		db.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
		_ = db.Close()
	}

	if err := launchUpdatedExecutable(exePath); err != nil {
		fmt.Printf("[Updater] Gagal menjalankan ulang aplikasi secara otomatis: %v\n", err)
		return
	}

	fmt.Printf("[Updater] Helper restart diluncurkan; menutup proses lama (PID %d)...\n", os.Getpid())
}

// cleanupOldUpdateArtifacts removes leftover .old and .new files from a previous self-update.
func cleanupOldUpdateArtifacts() {
	exePath, err := os.Executable()
	if err != nil {
		return
	}
	lower := strings.ToLower(exePath)
	if !strings.HasSuffix(lower, ".exe") || strings.Contains(lower, "go-build") {
		return
	}
	_ = os.Remove(exePath + ".old")
	_ = os.Remove(exePath + ".new")
}

// listenWithRetry handles brief port-hold overlap during self-update restart.
func listenWithRetry(addr string) (net.Listener, error) {
	var ln net.Listener
	var err error
	for i := 0; i < 30; i++ {
		ln, err = net.Listen("tcp", addr)
		if err == nil {
			return ln, nil
		}
		time.Sleep(250 * time.Millisecond)
	}
	return nil, err
}
