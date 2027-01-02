package main

import (
	"embed"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

//go:embed frontend/*
var frontendFS embed.FS

//go:embed frontend_dist/*
var distFS embed.FS


var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" || strings.Contains(origin, "localhost") || strings.Contains(origin, "127.0.0.1") {
			return true
		}
		return false
	},
}

func handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	wsMu.Lock()
	wsClients[conn] = true
	wsMu.Unlock()

	// State recovery: Send latest display state if available on fresh connection
	lastDisplayStateMu.RLock()
	if lastDisplayState != nil {
		if data, err := json.Marshal(lastDisplayState); err == nil {
			_ = conn.WriteMessage(websocket.TextMessage, data)
		}
	}
	lastDisplayStateMu.RUnlock()

	defer func() {
		wsMu.Lock()
		delete(wsClients, conn)
		wsMu.Unlock()
		conn.Close()
	}()

	for {
		_, _, err := conn.ReadMessage()
		if err != nil {
			break
		}
	}
}

func setupRouter() *http.ServeMux {
	mux := http.NewServeMux()

	// Auth helper: wrap admin-only endpoints
	adminOnly := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if !requireAuth(r, "admin") {
				jsonResponse(w, map[string]string{"error": "Unauthorized"}, 401)
				return
			}
			next(w, r)
		}
	}

	requireMethod := func(method string, next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Method != method {
				jsonResponse(w, map[string]string{"error": "Method not allowed"}, http.StatusMethodNotAllowed)
				return
			}
			next(w, r)
		}
	}

	methodNotAllowed := func(w http.ResponseWriter) {
		jsonResponse(w, map[string]string{"error": "Method not allowed"}, http.StatusMethodNotAllowed)
	}

	// API routes
	mux.HandleFunc("/api/login", requireMethod("POST", handleLogin))
	mux.HandleFunc("/api/csrf-token", requireMethod("GET", handleGetCSRFToken))
	mux.HandleFunc("/api/logout", requireMethod("POST", handleLogout))
	mux.HandleFunc("/api/change-password", requireMethod("POST", requireAuthHandler(requireCSRF(handleChangePassword))))
	mux.HandleFunc("/api/users", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			adminOnly(requireCSRF(handleAddCashier))(w, r)
		} else if r.Method == "GET" {
			adminOnly(handleGetUsers)(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/users/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" && !strings.HasSuffix(r.URL.Path, "/toggle") && !strings.HasSuffix(r.URL.Path, "/toggle-status") && !strings.HasSuffix(r.URL.Path, "/reset-pin") {
			adminOnly(requireCSRF(handleUpdateUser))(w, r)
			return
		}
		if r.Method != "POST" && r.Method != "PUT" {
			methodNotAllowed(w)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/toggle") || strings.HasSuffix(r.URL.Path, "/toggle-status") {
			adminOnly(requireCSRF(handleToggleUserStatus))(w, r)
		} else if strings.HasSuffix(r.URL.Path, "/reset-pin") {
			adminOnly(requireCSRF(handleResetUserPIN))(w, r)
		} else {
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/api/products", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			handleGetProducts(w, r)
		} else if r.Method == "POST" {
			adminOnly(requireCSRF(handleAddProduct))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/products/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/movements") {
			if r.Method == "GET" {
				requireAuthHandler(handleProductMovements)(w, r)
			} else {
				methodNotAllowed(w)
			}
		} else if r.Method == "PUT" {
			adminOnly(requireCSRF(handleUpdateProduct))(w, r)
		} else if r.Method == "DELETE" {
			adminOnly(requireCSRF(handleDeleteProduct))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/categories", handleGetCategories)
	mux.HandleFunc("/api/shifts/open", requireMethod("POST", requireAuthHandler(requireCSRF(handleOpenShift))))
	mux.HandleFunc("/api/shifts/active", requireMethod("GET", requireAuthHandler(handleGetActiveShifts)))
	mux.HandleFunc("/api/shifts/current", requireMethod("GET", requireAuthHandler(handleGetCurrentShift)))
	mux.HandleFunc("/api/shifts/close", requireMethod("POST", requireAuthHandler(requireCSRF(handleCloseCurrentShift))))
	mux.HandleFunc("/api/shifts", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			requireAuthHandler(requireCSRF(handleOpenShift))(w, r)
		} else if r.Method == "GET" {
			requireAuthHandler(handleGetShifts)(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/shifts/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			methodNotAllowed(w)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/close-self") {
			requireAuthHandler(requireCSRF(handleCloseShiftSelf))(w, r)
		} else {
			adminOnly(requireCSRF(handleCloseShift))(w, r)
		}
	})
	mux.HandleFunc("/api/cash/drop", requireMethod("POST", requireAuthHandler(requireCSRF(handleCashDrop))))
	mux.HandleFunc("/api/cash/in", requireMethod("POST", requireAuthHandler(requireCSRF(handleCashIn))))
	mux.HandleFunc("/api/cash/log", requireMethod("GET", requireAuthHandler(handleGetCashLog)))
	mux.HandleFunc("/api/cash/log/", requireMethod("GET", requireAuthHandler(handleGetCashLog)))
	mux.HandleFunc("/api/members", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			requireAuthHandler(handleGetMembers)(w, r)
		} else if r.Method == "POST" {
			requireAuthHandler(requireCSRF(handleAddMember))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/members/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/transactions") {
			if r.Method == "GET" {
				requireAuthHandler(handleMemberTransactions)(w, r)
			} else {
				methodNotAllowed(w)
			}
		} else if r.Method == "GET" {
			requireAuthHandler(handleGetMember)(w, r)
		} else if r.Method == "PUT" {
			adminOnly(requireCSRF(handleUpdateMember))(w, r)
		} else if r.Method == "DELETE" {
			adminOnly(requireCSRF(handleDeleteMember))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/checkout", requireMethod("POST", requireAuthHandler(requireCSRF(handleCheckout))))
	mux.HandleFunc("/api/override/approve", requireMethod("POST", requireAuthHandler(requireCSRF(handleApprovePriceOverride))))
	mux.HandleFunc("/api/hold", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			requireAuthHandler(handleGetHolds)(w, r)
		} else if r.Method == "POST" {
			requireAuthHandler(requireCSRF(handleHold))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/holds/", requireMethod("DELETE", requireAuthHandler(requireCSRF(handleDeleteHold))))
	mux.HandleFunc("/api/transactions", requireMethod("GET", requireAuthHandler(handleGetTransactions)))
	mux.HandleFunc("/api/transactions/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" || r.Method == "POST" {
			adminOnly(requireCSRF(handleVoidTransaction))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/stats", requireAuthHandler(handleGetStats))
	mux.HandleFunc("/api/sales-trend", requireAuthHandler(handleSalesTrend))
	mux.HandleFunc("/api/payment-breakdown", requireAuthHandler(handlePaymentBreakdown))
	mux.HandleFunc("/api/daily-report", requireMethod("GET", requireAuthHandler(handleDailyReport)))
	mux.HandleFunc("/api/stock-report", requireMethod("GET", requireAuthHandler(handleStockReport)))
	mux.HandleFunc("/api/reports/etrans", adminOnly(handleGetETransReport))
	mux.HandleFunc("/api/reports/shifts/export-csv", adminOnly(handleExportShiftsCSV))
	mux.HandleFunc("/api/reports/inventory/export-csv", adminOnly(handleExportInventoryCSV))
	mux.HandleFunc("/api/shifts/export", adminOnly(handleExportShiftsCSV))
	mux.HandleFunc("/api/inventory/export", adminOnly(handleExportInventoryCSV))
	mux.HandleFunc("/api/e-voucher", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			requireAuthHandler(handleGetEVouchers)(w, r)
		} else if r.Method == "POST" {
			requireAuthHandler(requireCSRF(handleEVoucher))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/quick-access", handleQuickAccess)
	mux.HandleFunc("/api/receipt/", handleReceipt)
	mux.HandleFunc("/api/printer/list", requireMethod("GET", requireAuthHandler(handleListPrinters)))
	mux.HandleFunc("/api/printer/print-receipt", requireMethod("POST", requireAuthHandler(requireCSRF(handleDirectPrintReceipt))))
	mux.HandleFunc("/api/printer/test", requireMethod("POST", adminOnly(requireCSRF(handleDirectPrintTest))))
	mux.HandleFunc("/api/printer/open-drawer", requireMethod("POST", requireAuthHandler(requireCSRF(handleDirectOpenDrawer))))
	mux.HandleFunc("/api/alerts/low-stock", requireMethod("GET", requireAuthHandler(handleLowStock)))
	mux.HandleFunc("/api/backup", adminOnly(handleBackup))
	mux.HandleFunc("/api/restore", requireMethod("POST", adminOnly(requireCSRF(handleRestore))))
	mux.HandleFunc("/api/ai/webhook", requireMethod("POST", handleAIWebhook))
	mux.HandleFunc("/api/display-token", requireAuthHandler(handleGenerateDisplayToken))
	mux.HandleFunc("/api/stock-adjustment", requireMethod("POST", adminOnly(requireCSRF(handleStockAdjustment))))
	mux.HandleFunc("/api/stock-opname", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			adminOnly(handleListStockOpname)(w, r)
		} else if r.Method == "POST" {
			adminOnly(requireCSRF(handleCreateStockOpname))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/stock-opname/submit/", requireMethod("POST", adminOnly(requireCSRF(handleSubmitStockOpname))))
	mux.HandleFunc("/api/stock-opname/apply/", requireMethod("POST", adminOnly(requireCSRF(handleApplyStockOpname))))
	mux.HandleFunc("/api/stock-opname/", requireMethod("GET", adminOnly(handleGetStockOpname)))
	mux.HandleFunc("/api/ai/restock-candidates", adminOnly(handleRestockCandidates))
	mux.HandleFunc("/api/ai/report", adminOnly(handleAIReport))
	mux.HandleFunc("/api/ai/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			adminOnly(handleGetAISettings)(w, r)
		} else if r.Method == "PUT" {
			adminOnly(requireCSRF(handleUpdateAISettings))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/settings", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			handleGetSettings(w, r)
		} else if r.Method == "PUT" || r.Method == "POST" {
			adminOnly(requireCSRF(handleUpdateSettings))(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/presensi/qr-token", requireMethod("GET", handleGetPresensiQRToken))
	mux.HandleFunc("/api/presensi/today", requireMethod("GET", handleGetPresensiToday))
	mux.HandleFunc("/api/presensi", handlePresensi)
	mux.HandleFunc("/api/sync/status", handleGetSyncStatus)
	mux.HandleFunc("/api/sync/trigger", requireMethod("POST", requireAuthHandler(requireCSRF(handleTriggerSync))))
	mux.HandleFunc("/api/system/update-check", adminOnly(handleCheckUpdate))
	mux.HandleFunc("/api/system/update-apply", requireMethod("POST", adminOnly(requireCSRF(handleApplyUpdate))))
	mux.HandleFunc("/api/system/update-progress", requireMethod("GET", adminOnly(handleUpdateProgress)))
	mux.HandleFunc("/api/ws-broadcast", requireMethod("POST", handleWSBroadcast))
	mux.HandleFunc("/api/customer-display/state", requireMethod("GET", handleGetCustomerDisplayState))
	mux.HandleFunc("/ws", handleWebSocket)
	mux.HandleFunc("/health", handleHealth)

	// Mobile App Online Orders & Real-time Integration
	mux.HandleFunc("/api/mobile/orders", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			handleMobileCreateOrder(w, r)
		} else if r.Method == "GET" {
			handleMobileGetOrders(w, r)
		} else {
			methodNotAllowed(w)
		}
	})
	mux.HandleFunc("/api/mobile/orders/pay", requireMethod("POST", handleMobilePayOrder))
	mux.HandleFunc("/api/mobile/orders/confirm-transfer", requireMethod("POST", handleMobileConfirmTransfer))
	mux.HandleFunc("/api/admin/online-orders/confirm-payment", requireMethod("POST", requireAuthHandler(requireCSRF(handleAdminConfirmOnlinePayment))))
	mux.HandleFunc("/api/mobile/orders/cancel", requireMethod("POST", handleMobileCancelOrder))
	mux.HandleFunc("/api/mobile/orders/status", requireMethod("POST", requireAuthHandler(requireCSRF(handleMobileUpdateOrderStatus))))
	mux.HandleFunc("/api/mobile/orders/cleanup", requireMethod("POST", requireAuthHandler(requireCSRF(handleCleanupExpiredOrders))))
	mux.HandleFunc("/api/mobile/push-token", requireMethod("POST", handleMobileRegisterPushToken))
	mux.HandleFunc("/api/mobile/auth/register", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			handleMobileAuthRegister(w, r)
		} else {
			http.Error(w, "Method not allowed", 405)
		}
	})
	mux.HandleFunc("/api/mobile/auth/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "POST" {
			handleMobileAuthLogin(w, r)
		} else {
			http.Error(w, "Method not allowed", 405)
		}
	})
	mux.HandleFunc("/api/mobile/auth/profile", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			handleMobileAuthProfile(w, r)
		} else if r.Method == "PUT" {
			handleMobileAuthUpdateProfile(w, r)
		} else {
			http.Error(w, "Method not allowed", 405)
		}
	})
	mux.HandleFunc("/api/mobile/auth/change-pin", requireMethod("POST", handleMobileAuthChangePIN))
	mux.HandleFunc("/api/mobile/addresses", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			handleMobileGetAddresses(w, r)
		} else if r.Method == "POST" {
			handleMobileSaveAddress(w, r)
		} else if r.Method == "DELETE" {
			handleMobileDeleteAddress(w, r)
		} else {
			http.Error(w, "Method not allowed", 405)
		}
	})

	// Frontend routes (prefer embedded modern Vite SPA, fallback to legacy frontend)
	frontendHandler := func(name string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var data []byte
			var err error
			data, err = frontendFS.ReadFile("frontend/" + name)
			if err != nil || len(data) == 0 {
				dir := getDataDir()
				diskPath := filepath.Join(dir, "frontend", name)
				if d, e := os.ReadFile(diskPath); e == nil {
					data = d
					err = nil
				} else if d, e := os.ReadFile(filepath.Join("frontend", name)); e == nil {
					data = d
					err = nil
				}
			}
			if err != nil && len(data) == 0 {
				http.Error(w, "Not found", 404)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
			w.Write(data)
		}
	}

	// Modern React SPA handler: serves frontend_dist/index.html with fallback to legacy HTML
	spaHandler := func(legacyName string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var data []byte
			var err error
			data, err = distFS.ReadFile("frontend_dist/index.html")
			if err != nil || len(data) == 0 {
				dir := getDataDir()
				if d, e := os.ReadFile(filepath.Join(dir, "frontend_dist", "index.html")); e == nil {
					data = d
					err = nil
				} else if d, e := os.ReadFile(filepath.Join("frontend_dist", "index.html")); e == nil {
					data = d
					err = nil
				}
			}

			// Fallback to legacy file if modern SPA dist is not present
			if err != nil || len(data) == 0 {
				frontendHandler(legacyName)(w, r)
				return
			}

			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
			w.Write(data)
		}
	}

	// Serve Vite compiled assets (/assets/*)
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		assetName := strings.TrimPrefix(r.URL.Path, "/assets/")
		cleanName := filepath.Clean(assetName)
		if strings.Contains(cleanName, "..") {
			http.NotFound(w, r)
			return
		}

		var data []byte
		var err error
		data, err = distFS.ReadFile("frontend_dist/assets/" + cleanName)
		if err != nil || len(data) == 0 {
			dir := getDataDir()
			if d, e := os.ReadFile(filepath.Join(dir, "frontend_dist", "assets", cleanName)); e == nil {
				data = d
				err = nil
			} else if d, e := os.ReadFile(filepath.Join("frontend_dist", "assets", cleanName)); e == nil {
				data = d
				err = nil
			}
		}

		if len(data) == 0 {
			http.NotFound(w, r)
			return
		}

		ext := strings.ToLower(filepath.Ext(cleanName))
		mime := "application/octet-stream"
		switch ext {
		case ".js", ".mjs":
			mime = "application/javascript"
		case ".css":
			mime = "text/css"
		case ".svg":
			mime = "image/svg+xml"
		case ".png":
			mime = "image/png"
		case ".jpg", ".jpeg":
			mime = "image/jpeg"
		case ".woff2":
			mime = "font/woff2"
		case ".woff":
			mime = "font/woff"
		case ".json":
			mime = "application/json"
		}

		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Write(data)
	})

	// Serve bundled vendor libraries (/vendor/*: Chart.js, SweetAlert2, Tailwind CSS, etc.)
	mux.HandleFunc("/vendor/", func(w http.ResponseWriter, r *http.Request) {
		assetName := strings.TrimPrefix(r.URL.Path, "/vendor/")
		cleanName := filepath.Clean(assetName)
		if strings.Contains(cleanName, "..") {
			http.NotFound(w, r)
			return
		}

		var data []byte
		var err error
		data, err = frontendFS.ReadFile("frontend/vendor/" + cleanName)
		if err != nil || len(data) == 0 {
			dir := getDataDir()
			if d, e := os.ReadFile(filepath.Join(dir, "frontend", "vendor", cleanName)); e == nil {
				data = d
				err = nil
			} else if d, e := os.ReadFile(filepath.Join("frontend", "vendor", cleanName)); e == nil {
				data = d
				err = nil
			}
		}

		if len(data) == 0 {
			http.NotFound(w, r)
			return
		}

		ext := strings.ToLower(filepath.Ext(cleanName))
		mime := "application/octet-stream"
		switch ext {
		case ".js", ".mjs":
			mime = "application/javascript"
		case ".css":
			mime = "text/css"
		case ".woff2":
			mime = "font/woff2"
		case ".woff":
			mime = "font/woff"
		case ".ttf":
			mime = "font/ttf"
		case ".svg":
			mime = "image/svg+xml"
		case ".png":
			mime = "image/png"
		}

		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Write(data)
	})

	// Static icons & favicon from dist
	staticDistFile := func(filename, mime string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var data []byte
			var err error
			data, err = distFS.ReadFile("frontend_dist/" + filename)
			if err != nil || len(data) == 0 {
				dir := getDataDir()
				if d, e := os.ReadFile(filepath.Join(dir, "frontend_dist", filename)); e == nil {
					data = d
					err = nil
				} else if d, e := os.ReadFile(filepath.Join("frontend_dist", filename)); e == nil {
					data = d
					err = nil
				}
			}
			if len(data) == 0 {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", mime)
			w.Header().Set("Cache-Control", "public, max-age=300, must-revalidate")
			w.Write(data)
		}
	}
	mux.HandleFunc("/favicon.svg", staticDistFile("favicon.svg", "image/svg+xml"))
	mux.HandleFunc("/icons.svg", staticDistFile("icons.svg", "image/svg+xml"))
	mux.HandleFunc("/logo-bmart.png", staticDistFile("logo-bmart.png", "image/png"))
	mux.HandleFunc("/logo-bmart-thermal.png", staticDistFile("logo-bmart-thermal.png", "image/png"))

	// Serve product packshot images (/products/*.png|jpg|webp) embedded in dist or from disk
	mux.HandleFunc("/products/", func(w http.ResponseWriter, r *http.Request) {
		assetName := strings.TrimPrefix(r.URL.Path, "/products/")
		if assetName == "" || strings.Contains(assetName, "..") || strings.ContainsAny(assetName, `/\`) {
			http.NotFound(w, r)
			return
		}
		cleanName := filepath.Base(assetName)
		if cleanName == "." || cleanName == ".." {
			http.NotFound(w, r)
			return
		}

		var data []byte
		var err error
		data, err = distFS.ReadFile("frontend_dist/products/" + cleanName)
		if err != nil || len(data) == 0 {
			dir := getDataDir()
			if d, e := os.ReadFile(filepath.Join(dir, "frontend_dist", "products", cleanName)); e == nil {
				data = d
			} else if d, e := os.ReadFile(filepath.Join("frontend_dist", "products", cleanName)); e == nil {
				data = d
			}
		}
		if len(data) == 0 {
			http.NotFound(w, r)
			return
		}

		ext := strings.ToLower(filepath.Ext(cleanName))
		mime := "application/octet-stream"
		switch ext {
		case ".png":
			mime = "image/png"
		case ".jpg", ".jpeg":
			mime = "image/jpeg"
		case ".webp":
			mime = "image/webp"
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "public, max-age=604800")
		w.Write(data)
	})

	useModernUI := os.Getenv("USE_MODERN_UI") != "false" && os.Getenv("POS_UI") != "legacy"

	if useModernUI {
		// SPA Main Routes (Modern React V2)
		mux.HandleFunc("/kasir", spaHandler("kasir.html"))
		mux.HandleFunc("/admin", spaHandler("admin.html"))
		mux.HandleFunc("/customer", spaHandler("customer.html"))
		mux.HandleFunc("/presensi", spaHandler("presensi.html"))
		mux.HandleFunc("/receipt", spaHandler("receipt.html"))
		mux.HandleFunc("/receipt/", spaHandler("receipt.html"))
		mux.HandleFunc("/admin-login", spaHandler("admin-login.html"))
		mux.HandleFunc("/admin-dashboard", spaHandler("admin.html"))
		mux.HandleFunc("/dashboard", spaHandler("admin.html"))
	} else {
		// Default Main Routes: Original Proven POS (100% Identical to frontend/*.html)
		mux.HandleFunc("/kasir", frontendHandler("kasir.html"))
		mux.HandleFunc("/admin", frontendHandler("admin.html"))
		mux.HandleFunc("/customer", frontendHandler("customer.html"))
		mux.HandleFunc("/presensi", frontendHandler("presensi.html"))
		mux.HandleFunc("/receipt", frontendHandler("receipt.html"))
		mux.HandleFunc("/receipt/", frontendHandler("receipt.html"))
		mux.HandleFunc("/admin-login", frontendHandler("admin-login.html"))
		mux.HandleFunc("/admin-dashboard", frontendHandler("admin.html"))
		mux.HandleFunc("/dashboard", frontendHandler("dashboard.html"))
	}

	// Preview routes for modern React SPA (can be tested anytime at /v2)
	mux.HandleFunc("/v2", spaHandler("index.html"))
	mux.HandleFunc("/v2/", spaHandler("index.html"))

	mux.HandleFunc("/sw.js", func(w http.ResponseWriter, r *http.Request) {
		data, _ := distFS.ReadFile("frontend_dist/sw.js")
		if len(data) == 0 {
			data, _ = frontendFS.ReadFile("frontend/sw.js")
		}
		if len(data) == 0 {
			dir := getDataDir()
			if d, e := os.ReadFile(filepath.Join(dir, "frontend_dist", "sw.js")); e == nil {
				data = d
			} else if d, e := os.ReadFile(filepath.Join(dir, "frontend", "sw.js")); e == nil {
				data = d
			} else if d, e := os.ReadFile("frontend_dist/sw.js"); e == nil {
				data = d
			} else if d, e := os.ReadFile("frontend/sw.js"); e == nil {
				data = d
			}
		}
		w.Header().Set("Content-Type", "application/javascript")
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		w.Write(data)
	})

	logoHandler := func(w http.ResponseWriter, r *http.Request) {
		data, _ := distFS.ReadFile("frontend_dist/logo.png")
		if len(data) == 0 {
			data, _ = frontendFS.ReadFile("frontend/logo.png")
		}
		if len(data) == 0 {
			dir := getDataDir()
			if d, e := os.ReadFile(filepath.Join(dir, "frontend_dist", "logo.png")); e == nil {
				data = d
			} else if d, e := os.ReadFile(filepath.Join(dir, "frontend", "logo.png")); e == nil {
				data = d
			} else if d, e := os.ReadFile(filepath.Join(dir, "LOGO-YMB.png")); e == nil {
				data = d
			} else if d, e := os.ReadFile("frontend_dist/logo.png"); e == nil {
				data = d
			} else if d, e := os.ReadFile("frontend/logo.png"); e == nil {
				data = d
			} else if d, e := os.ReadFile("LOGO-YMB.png"); e == nil {
				data = d
			}
		}
		if len(data) == 0 {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "public, max-age=300, must-revalidate")
		w.Write(data)
	}
	mux.HandleFunc("/logo.png", logoHandler)
	mux.HandleFunc("/favicon.ico", logoHandler)
	mux.HandleFunc("/LOGO-YMB.png", logoHandler)

	mux.HandleFunc("/manifest.json", func(w http.ResponseWriter, r *http.Request) {
		data, _ := distFS.ReadFile("frontend_dist/manifest.json")
		if len(data) == 0 {
			data, _ = frontendFS.ReadFile("frontend/manifest.json")
		}
		if len(data) == 0 {
			dir := getDataDir()
			if d, e := os.ReadFile(filepath.Join(dir, "frontend_dist", "manifest.json")); e == nil {
				data = d
			} else if d, e := os.ReadFile(filepath.Join(dir, "frontend", "manifest.json")); e == nil {
				data = d
			} else if d, e := os.ReadFile("frontend_dist/manifest.json"); e == nil {
				data = d
			} else if d, e := os.ReadFile("frontend/manifest.json"); e == nil {
				data = d
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write(data)
	})

	// Root route handler
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/ws") || r.URL.Path == "/health" {
			http.NotFound(w, r)
			return
		}
		if useModernUI {
			spaHandler("index.html")(w, r)
		} else {
			if r.URL.Path == "/" {
				frontendHandler("index.html")(w, r)
			} else {
				http.NotFound(w, r)
			}
		}
	})

	return mux
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-CSRF-Token, X-Signature, X-Api-Key, X-Payment-Secret, X-Order-Token, X-Display-Token, Idempotency-Key")
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusOK)
			return
		}
		next.ServeHTTP(w, r)
	})
}

var httpServer *http.Server

func main() {
	cleanupOldUpdateArtifacts()
	initDB()
	defer db.Close()
	go cleanupSessions()

	mux := setupRouter()

	port := "8070"
	if p := os.Getenv("PORT"); p != "" {
		port = p
	}

	fmt.Printf("[POS] Server starting on http://localhost:%s/\n", port)
	fmt.Printf("[POS] Data dir: %s\n", getDataDir())
	fmt.Printf("[POS] Version: %s (Go)\n", AppVersion)

	// Auto-open browser (can be disabled with NO_BROWSER=1)
	if os.Getenv("NO_BROWSER") != "1" {
		go func() {
			time.Sleep(2 * time.Second)
			url := "http://localhost:" + port + "/"
			cacheBust := fmt.Sprintf("%d", time.Now().UnixMilli())
			freshURL := url + "?v=" + cacheBust
			fmt.Printf("[POS] Opening browser: %s\n", freshURL)
			if runtime.GOOS == "windows" {
				// Use separate Chrome profile for POS (always kiosk-printing)
				myPath, _ := os.Executable()
				posDir := filepath.Dir(myPath)
				chromeProfile := filepath.Join(posDir, "chrome-pos-profile")
				exec.Command("cmd", "/c", "start", "chrome",
					"--user-data-dir="+chromeProfile,
					"--kiosk-printing",
					"--disable-features=TranslateUI",
					"--no-first-run",
					"--disable-session-crashed-bubble",
					freshURL).Start()
			} else if runtime.GOOS == "darwin" {
				exec.Command("open", freshURL).Start()
			} else {
				exec.Command("xdg-open", freshURL).Start()
			}
		}()
	}

// Auto-start Cloudflare Tunnel ONLY if ENABLE_ADMIN_TUNNEL=true
	if os.Getenv("ENABLE_ADMIN_TUNNEL") != "true" {
		fmt.Println("[POS] Admin tunnel DISABLED (set ENABLE_ADMIN_TUNNEL=true to enable)")
	} else {
	go func() {
		time.Sleep(3 * time.Second)
		exePath, _ := os.Executable()
		exeDir := filepath.Dir(exePath)
		cloudflared := filepath.Join(exeDir, "cloudflared.exe")
		if _, err := os.Stat(cloudflared); os.IsNotExist(err) {
			fmt.Printf("[POS] cloudflared.exe not found in %s\n", exeDir)
			return
		}
		fmt.Printf("[POS] Found cloudflared at: %s\n", cloudflared)
		fmt.Printf("[POS] Starting Cloudflare Tunnel...\n")
		fmt.Printf("[POS] Buka terminal cloudflared untuk lihat URL\n")
		fmt.Printf("[POS] Atau jalankan manual: ENABLE_ADMIN_TUNNEL=true cloudflared tunnel --url http://localhost:%s\n", port)
		// Open cloudflared in separate console window
		if runtime.GOOS == "windows" {
			cmd := exec.Command("cmd", "/c", "start", "cmd", "/k", cloudflared, "tunnel", "--url", "http://localhost:"+port)
			cmd.Start()
		} else {
			cmd := exec.Command(cloudflared, "tunnel", "--url", "http://localhost:"+port)
			cmd.Start()
		}
	}()
	}

	httpServer = &http.Server{
		Addr:    ":" + port,
		Handler: corsMiddleware(mux),
	}
	ln, err := listenWithRetry(":" + port)
	if err != nil {
		log.Fatal(err)
	}
	if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
	if restartInProgress.Load() {
		<-restartDone
	}
}
