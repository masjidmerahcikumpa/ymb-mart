# Revisi Plan & Audit Teknis Full-Stack — Baiturrahman Mart (YMB Mart)

> **Baseline**: Branch `main` commit `58ea808`  
> **Tanggal**: `2026-12-27`  
> **Cakupan**: Go Backend (`main.go`, `server.go`, `handlers.go`, `sync_engine.go`, `mobile_auth.go`, `updater*.go`), React SPA (`frontend-app/`), Expo Mobile (`mobile/`), Database (SQLite WAL lokal + Turso Cloud)  
> **Total Item Revisi**: **25 item** terbagi dalam **4 Wave**

## Legenda Severity

| Level | Arti |
|---|---|
| **`P0 Blocker`** | Rusak operasional langsung, kehilangan/korupsi data uang/stok, atau celah keamanan eksploitasi kritis |
| **`P1 Critical`** | Fitur inti tidak jalan, kontrak API patah, sync korup, atau kebocoran data/auth serius |
| **`P2 Medium`** | Bug UX, paritas fitur PRD/legacy belum lengkap, atau inkonsistensi konfigurasi |
| **`P3 Cleanup`** | File orphan/duplikat, dead code, template sisa, dan optimasi hygiene repo |

---

## Ringkasan Eksekutif & Roadmap Eksekusi

```mermaid
flowchart TD
    W1["Wave 1: Blocker Operasional, Keuangan & Kontrak API (9 item)"]
    W2["Wave 2: Keamanan, Auth, RBAC & Session Vercel (6 item)"]
    W3["Wave 3: Sync Engine 2-Arah, POS Parity & Display (6 item)"]
    W4["Wave 4: Mobile Polish, Push Notif & Cleanup (4 item)"]
    W1 --> W2
    W2 --> W3
    W3 --> W4
```

| Wave | Fokus Utama | Item | Layer Terdampak | Definition of Done (DoD) |
|---|---|---:|---|---|
| **Wave 1** | Blocker operasional, akuntansi omzet/stok, void, opname, kontrak API Admin/POS, backup/restore | `9` (`W1-01`–`W1-09`) | Go backend, React SPA Admin/POS | Order online tidak auto-cancel, omzet QRIS masuk `transactions` & laporan, void tidak bangkit lagi, semua layar Admin tampil data riil & `go test` hijau |
| **Wave 2** | Rotasi token Turso, tutup `GET` bypass & exploit Rp 0, auth mobile, RBAC endpoint, session Vercel | `6` (`W2-01`–`W2-06`) | Config, `server.go`, `handlers.go`, `mobile_auth.go`, React & Mobile auth | Tidak ada mutasi tanpa auth/CSRF/method check, secret tidak bocor, session stabil di Vercel & multi-tab browser |
| **Wave 3** | Sync Engine 2-arah, DDL order & SQLite concurrency, penyatuan settings/QRIS, Customer Display, parity POS, updater | `6` (`W3-01`–`W3-06`) | `sync_engine.go`, `main.go`, `updater*.go`, React SPA POS/Display/Admin | Dual-PC sync akurat tanpa duplikasi/double deduction, WS display tidak leak & total checkout valid, parity fitur PRD lengkap |
| **Wave 4** | Perbaikan flow inti Mobile, profil/scanner/kurir, aktivasi push notif (opsional), cleanup orphan/dead code | `4` (`W4-01`–`W4-04`) | `mobile/`, root repo, `baiturrahman-mart-mobile/` | Filter/reorder/tracking/alamat/cart mobile berfungsi penuh, file orphan & duplikat bersih |

---

## Wave 1 — Blocker Operasional, Keuangan & Kontrak API Admin/POS (`P0`, 9 Item)

### `W1-01` Timezone Bug `expires_at` (Auto-Cancel Order Baru 30 Detik + Stock Lock di Vercel)
- **Severity**: `P0 Blocker`
- **File Terdampak**: `handlers.go:4875-4877, 5018, 5216-5241, 5967-6044, 6068-6077`, `main.go:368, 726`
- **Akar Masalah / Konflik**:
  - `handleMobileCreateOrder` (`handlers.go:5018`) menyimpan `expires_at` dalam **UTC tanpa suffix `Z`** (`2006-01-02 15:04:05`), 7 jam di belakang WIB.
  - `CancelExpiredOrders` (`handlers.go:5974, 6019`) dan `handleMobilePayOrder` (`handlers.go:5232-5241`) mem-parse string itu sebagai **WIB (+07:00)** lalu membandingkan `now.After(wibV)` → setiap order `pending_payment` baru langsung dianggap kadaluarsa ~6 jam 45 menit lalu dan otomatis dibatalkan dalam 30 detik di server lokal.
  - `CancelExpiredOrders` (`handlers.go:6068-6077`) menjalankan `tx.Exec(UPDATE products...)` saat `itemRows` masih terbuka dalam transaksi yang sama (rawan lock/SQLITE_BUSY).
  - Di **Vercel Serverless** (`VERCEL=1` + schema v4 fast-path di `main.go:368`), `initDB()` langsung `return` sebelum `go startExpiredOrderReleaser()` (`main.go:726`), dan tidak ada cron memanggil `/api/mobile/orders/cleanup` → order unpaid mengunci `reserved_stock` selamanya.
- **Rencana Perbaikan Spesifik**:
  1. Standarkan format `expires_at` ke **RFC3339 UTC** (`time.RFC3339` dengan `Z`) di `handleMobileCreateOrder`, atau WIB konsisten di seluruh insert/query/parser (pilih satu standar tunggal, direkomendasikan RFC3339 UTC).
  2. Perbaiki query & parser di `CancelExpiredOrders` dan `handleMobilePayOrder` agar membandingkan instant UTC secara akurat (hapus konversi `wibV` dari wall-clock UTC).
  3. Baca seluruh `online_order_items` ke slice dan tutup `itemRows.Close()` sebelum menjalankan `tx.Exec(UPDATE products...)`.
  4. Jalankan lazy cleanup (`CancelExpiredOrders()`) secara guarded saat `handleMobileCreateOrder` dan `handleMobileGetOrders` dipanggil (ditambah opsi cron eksternal/Vercel ke `/api/mobile/orders/cleanup`).
- **Checklist**:
  - [x] Standarkan `expires_at` ke satu format timezone di create/query/parse.
  - [x] Perbaiki `CancelExpiredOrders` agar tutup `itemRows` sebelum update stok.
  - [x] Tambahkan lazy cleanup ter-rate-limit untuk mode Vercel serverless.
  - [x] Tambahkan unit test pembuatan order baru → tunggu/simulasikan +30s → tetap `pending_payment`; +16m → terbatalkan & `reserved_stock` rilis.

### `W1-02` Omzet, Stok Ledger & Poin Order Online Hilang Saat Konfirmasi QRIS
- **Severity**: `P0 Blocker`
- **File Terdampak**: `handlers.go:5275-5305, 5658-5772`, `mobile/src/services/api.ts:248-274`
- **Akar Masalah / Konflik**:
  - Flow aktif mobile menggunakan `POST /api/mobile/orders/confirm-transfer` → kasir/admin klik konfirmasi via `POST /api/admin/online-orders/confirm-payment` (`handleAdminConfirmOnlinePayment`, `handlers.go:5658-5772`).
  - Handler tersebut hanya mengurangi `products.stock` & `reserved_stock` dan mengubah status ke `paid`, **tanpa**:
    1. Insert ke `transactions` & `tx_items` → seluruh penjualan online QRIS Shopee hilang dari omzet Dashboard, Daily Report, Shift Report, dan Riwayat Transaksi.
    2. Insert ke `inventory_movements` → tidak ada jejak mutasi kartu stok.
    3. Menambah `members.points` (`grandTotal / 1000`).
    4. Insert `audit_log` dan memanggil `TriggerSync()`.
  - Flow legacy `handleMobilePayOrder` (`POST /api/mobile/orders/pay`, tidak lagi dipanggil oleh `mobile/src`) menulis `payment = 'qris'` lowercase (tidak terbaca filter `payment='QRIS'` di `handleDailyReport:2475`), `stock = stock - ?` tanpa batas `MAX(0, ...)`, dan juga tidak menambah poin member.
- **Rencana Perbaikan Spesifik**:
  1. Bungkus `handleAdminConfirmOnlinePayment` dalam satu transaksi SQL atomik (`checkoutMu` + `db.Begin()`):
     - Guard `status IN ('pending_payment', 'awaiting_verification')` + cek `RowsAffected() == 1`.
     - Potong `products.stock = MAX(0, stock - qty)` dan `reserved_stock = MAX(0, reserved_stock - qty)`.
     - Insert `transactions` (`payment = 'QRIS'`, `shift_id` aktif jika ada, `created_at = now()` WIB, `sync_status = 'pending'`), `tx_items`, `inventory_movements` (`sync_status = 'pending'`), dan `audit_log`.
     - Tambah `members.points` jika `member_id` valid (bukan guest).
     - Panggil `TriggerSync()` setelah commit.
  2. Selaraskan `handleMobilePayOrder` (uppercase `'QRIS'`, `MAX(0, stock - qty)`, poin member, `inventory_movements`, WIB timestamp) atau satukan helper settlement pembayaran online untuk kedua jalur.
  3. Hapus/deprecate pemanggilan dead `payMobileOrder` di `mobile/src/services/api.ts` atau pastikan kontrak tunggal dengan backend.
- **Checklist**:
  - [x] Refactor settlement pembayaran online ke transaksi SQL atomik + ledger lengkap.
  - [x] Tambah pencatatan `transactions`, `tx_items`, `inventory_movements`, `audit_log`, poin member, dan `TriggerSync()`.
  - [x] Seragamkan `payment = 'QRIS'` uppercase dan clamp stok `>= 0`.
  - [x] Verifikasi dengan test: konfirmasi order online muncul di Dashboard Omzet, Daily Report, Riwayat Transaksi, Kartu Stok, dan poin member bertambah.

### `W1-03` Cancel `awaiting_verification` Gagal + Konflik State Machine & Enum Pickup vs Delivery
- **Severity**: `P0 Blocker`
- **File Terdampak**: `handlers.go:5327-5377, 5485-5592, 5596-5654, 6251-6273`, `frontend-app/src/components/admin/OnlineOrdersManager.tsx:114-136, 362-389`
- **Akar Masalah / Konflik**:
  - `OnlineOrdersManager.tsx:389` menampilkan tombol **"Batalkan"** untuk semua order non-`completed`/non-`cancelled`, tetapi `handleMobileCancelOrder` (`handlers.go:5340-5344`) menolak semua status selain `pending_payment` (`400`). Akibatnya kasir tidak bisa membatalkan order palsu/gagal bayar `awaiting_verification`, dan `CancelExpiredOrders()` juga mengabaikannya sehingga `reserved_stock` terkunci permanen.
  - `handleMobileCancelOrder` tidak dibungkus transaksi SQL, tidak set `sync_status='pending'` (`handlers.go:5365`), dan tidak memanggil `TriggerSync()`.
  - `handleMobileUpdateOrderStatus` menerima `cancelled` tanpa melepas `reserved_stock`/mengembalikan `products.stock`, mengizinkan transisi mundur (`paid`/`completed` → `pending_payment`), dan membolehkan `completed` langsung mengubah order unpaid menjadi `paid` tanpa ledger transaksi.
  - `handleMobileConfirmTransfer` (`handlers.go:5596-5654`) tidak mengecek `expires_at`, tidak memasukkan `"ready"` pada guard status terbayar (bisa me-downgrade `"ready"` → `"awaiting_verification"`), dan lupa `TriggerSync()`.
  - **Konflik Enum Pickup vs Delivery**: `OnlineOrdersManager.tsx:362-368` mengirim `status: 'delivering'` bahkan untuk order `pickup` (label tombol "Siap Diambil"), dan mengabaikan `'ready'` dari filter/badge tab `active` (`line 115, 125, 133`). Di backend, `notifyOrderStatusChange` (`handlers.go:6251-6273`) tidak memiliki case `"delivering"`.
- **Rencana Perbaikan Spesifik**:
  1. Terapkan state machine eksplisit di backend untuk transisi status order online:
     - `pending_payment` → `awaiting_verification` | `paid` | `cancelled`
     - `awaiting_verification` → `paid` | `cancelled` (khusus admin/kasir)
     - `paid` → `processing` | `cancelled` (refund stok & ledger void jika sudah dibayar)
     - `processing` → `ready` (wajib untuk `pickup`) | `delivering` (wajib untuk `delivery`) | `cancelled`
     - `ready` | `delivering` → `completed`
  2. Tolak shortcut `completed` untuk order yang belum berstatus `paid`/terverifikasi; wajib lewat endpoint konfirmasi pembayaran.
  3. Perbarui `handleMobileCancelOrder` agar atomik (SQL tx), mendukung admin/kasir membatalkan `awaiting_verification` (dan `paid` jika disertai refund stok), set `sync_status='pending'`, dan panggil `TriggerSync()`.
  4. Tambahkan guard `expires_at` + `"ready"` + `TriggerSync()` di `handleMobileConfirmTransfer`.
  5. Perbarui `OnlineOrdersManager.tsx`: tampilkan `'ready'` di tab/filter/badge `active`, kirim `'ready'` untuk `pickup` dan `'delivering'` untuk `delivery`.
  6. Tambahkan case `"delivering"` di `notifyOrderStatusChange` (`handlers.go:6251`).
- **Checklist**:
  - [x] Terapkan tabel transisi state machine & guard atomik di `handlers.go`.
  - [x] Izinkan admin/kasir membatalkan `awaiting_verification` + rilis `reserved_stock` + set `sync_status='pending'` + `TriggerSync()`.
  - [x] Perbaiki `handleMobileConfirmTransfer` (cek `expires_at`, guard `"ready"`, `TriggerSync()`).
  - [x] Perbaiki `OnlineOrdersManager.tsx` (status `'ready'`, mapping `pickup` vs `delivery`).
  - [x] Tambahkan case `"delivering"` pada `notifyOrderStatusChange`.

### `W1-04` Void Transaksi Bangkit Lagi (Sync Resurrection) & Double-Void Race
- **Severity**: `P0 Blocker`
- **File Terdampak**: `handlers.go:1807-1922`, `sync_engine.go:731`
- **Akar Masalah / Konflik**:
  - `handleVoidTransaction` (`handlers.go:1857`) menjalankan `UPDATE transactions SET status='voided', notes='voided by admin'` **tanpa `sync_status='pending'`** → void lokal tidak pernah push ke Turso, lalu pada siklus pull berikutnya (`sync_engine.go:731`) status `'completed'` dari cloud **menimpa balik menjadi `'completed'`** (bisa di-void berkali-kali dan menggandakan stok).
  - Tidak ada `checkoutMu` lock maupun cek `RowsAffected()` pada `WHERE status='completed'` → request concurrent bisa double-refund stok, poin, dan shift.
  - Menghapus `notes` asli, tidak mengecek opname lock, tidak mengupdate `expected_cash`/`cash_discrepancy` jika shift sudah `closed`, melewati pengurangan poin jika `points < earned` (`AND points >= ?`), tidak memperbarui `online_orders` jika yang di-void berasal dari order online, dan meng-hardcode aktor `"admin"`.
- **Rencana Perbaikan Spesifik**:
  1. Kunci dengan `checkoutMu` dan jalankan dalam satu SQL tx; wajib cek `RowsAffected() == 1` pada `UPDATE transactions SET status='voided', notes = ..., sync_status='pending' WHERE tx_id=? AND status='completed'`.
  2. Append alasan void ke `notes` (jangan timpa `notes` asli), catat aktor dari username sesi sebenarnya.
  3. Cek opname lock pada item yang akan dikembalikan stoknya.
  4. Hitung ulang `expected_cash` dan `cash_discrepancy` jika shift sudah `closed` + set `shifts.sync_status='pending'`.
  5. Clamp pengurangan poin dengan `MAX(0, points - ?)` + set `members.sync_status='pending'`.
  6. Sinkronkan status `online_orders` terkait bila transaksi berasal dari order online, lalu panggil `TriggerSync()`.
- **Checklist**:
  - [x] Tambah `checkoutMu`, SQL tx, cek `RowsAffected() == 1`, dan `sync_status='pending'`.
  - [x] Pertahankan `notes` asli, catat aktor riil, dan cek opname lock.
  - [x] Perbarui `expected_cash`/`cash_discrepancy` shift closed & clamp poin member.
  - [x] Panggil `TriggerSync()` dan tambah test concurrent void + void resurrection via sync.

### `W1-05` Integritas Checkout POS, E-Trans & Timezone Laporan (00:00–06:59 WIB)
- **Severity**: `P0 Blocker`
- **File Terdampak**: `handlers.go:1429-1670, 2047-2085, 2307-2314`, `main.go:420-436`
- **Akar Masalah / Konflik**:
  - `handleCheckout` hanya memeriksa `p.Stock < ci.Qty` tanpa mengurangi `reserved_stock` → stok yang sudah direservasi order online bisa dijual ke kasir fisik (menyebabkan stok minus).
  - Mengabaikan `RowsAffected()` saat `UPDATE products SET stock=stock-? WHERE id=? AND stock>=?`.
  - Tidak memvalidasi `AmountPaid >= GrandTotal` pada pembayaran `CASH` (bisa bayar `amount_paid: 1` atau negatif).
  - Tidak menggunakan tabel `idempotency_keys` (double-click / retry jaringan membuat transaksi ganda).
  - `tx_items.discount` (`handlers.go:1594`) menyimpan nilai mentah `ci.Discount` (misal angka `10` untuk 10%) alih-alih nominal `itemDiscount` hasil kalkulasi.
  - `UPDATE shifts SET total_sales=...` lupa `sync_status='pending'`.
  - `handleCheckout` (`handlers.go:1653`) dan `handleEVoucher` (`handlers.go:2061`) memakai SQLite `CURRENT_TIMESTAMP` (**UTC**), sedangkan query laporan/stats memakai tanggal **WIB** → transaksi pukul **00:00–06:59 WIB** masuk ke laporan hari kemarin.
  - `handleEVoucher` tidak memvalidasi `Amount > 0`, `Number`, maupun shift aktif; lupa menambah `shifts.cash_sales = cash_sales + ?` & `sync_status='pending'`; tidak memanggil `TriggerSync()`. `handleGetETransReport` (`handlers.go:2307-2314`) menghitung admin fee secara retroaktif dari setting saat ini alih-alih fee historis.
- **Rencana Perbaikan Spesifik**:
  1. Periksa `(stock - reserved_stock) >= qty` dan cek `RowsAffected() == 1` saat pengurangan stok di `handleCheckout`.
  2. Validasi `AmountPaid >= GrandTotal` untuk `CASH`.
  3. Hubungkan header `Idempotency-Key` (dengan fallback generate client-side di POS) ke tabel `idempotency_keys`.
  4. Simpan nominal hasil hitung `itemDiscount` ke `tx_items.discount`, dan tambahkan `sync_status='pending'` saat update `shifts`.
  5. Tulis kolom `created_at` secara eksplisit menggunakan `now()` (WIB) di `handleCheckout` dan `handleEVoucher`.
  6. Perketat validasi `handleEVoucher` (`Amount > 0`, `Number != ""`, shift aktif), tambah `cash_sales`, `sync_status='pending'`, panggil `TriggerSync()`, dan simpan nominal `admin_fee` pada catatan/kolom item agar laporan historis tidak berubah saat setting diubah.
- **Checklist**:
  - [x] Cek `(stock - reserved_stock) >= qty` & `RowsAffected()` di `handleCheckout`.
  - [x] Validasi `AmountPaid >= GrandTotal` (cash) & aktifkan `idempotency_keys`.
  - [x] Simpan `itemDiscount` riil, `created_at = now()` WIB, dan `shifts.sync_status='pending'`.
  - [x] Perbaiki validasi, `cash_sales`, `TriggerSync()`, dan admin fee historis `handleEVoucher`.

### `W1-06` Stock Opname Blank, Crash Saat Search & Bypass Opname Lock
- **Severity**: `P1 Critical`
- **File Terdampak**: `frontend-app/src/components/admin/StockOpname.tsx:53, 121-143, 171, 242-244, 367`, `frontend-app/src/types/admin.ts:64-77`, `handlers.go:786, 3270, 3679, 3923, 4046-4077, 4227-4295`
- **Akar Masalah / Konflik**:
  - Backend (`handlers.go:4046-4059`) mengembalikan `product_name`, `product_sku`, tanpa `unit`, `physical_qty` memakai `omitempty` (jadi `undefined` bukan `null`), `"items": null` saat kosong, dan status `'closed'` saat selesai.
  - Frontend (`StockOpname.tsx`) membaca `item.name` dan `item.sku` → semua baris tabel kosong, dan mengetik di kotak pencarian memicu crash **`TypeError: Cannot read properties of undefined (reading 'toLowerCase')`**.
  - `StockOpname.tsx:53` cek `item.physical_qty !== null` (bernilai `true` untuk `undefined`), mengecek status `'APPLIED'` alih-alih `'closed'`, dan `handleApplyFinal` tidak otomatis menyimpan perubahan di `countedMap`.
  - Backend mengizinkan beberapa sesi opname terbuka bersamaan (`handleCreateStockOpname`), melewati cek opname lock di `handleStockAdjustment`/`handleUpdateProduct`/`handleAIWebhook`, dan tidak memperhitungkan `reserved_stock` saat `handleApplyStockOpname`.
- **Rencana Perbaikan Spesifik**:
  1. Selaraskan kontrak JSON antara backend & frontend: gunakan `product_name`, `product_sku`, tambahkan `unit`, hapus `omitempty` pada `physical_qty` (kirim eksplisit `null`), inisialisasi slice kosong `[]` (bukan `null`).
  2. Perbarui `StockOpname.tsx` dan `types/admin.ts`: cek status `'closed'`, gunakan guard `physical_qty != null`, dan auto-submit perubahan `countedMap` yang belum tersimpan sebelum `applyStockOpname`.
  3. Batasi maksimal 1 sesi opname `open` dalam satu waktu; tambahkan cek opname lock di `handleStockAdjustment`, `handleUpdateProduct`, dan `handleAIWebhook`; pastikan stok baru hasil opname tidak lebih kecil dari `reserved_stock`.
- **Checklist**:
  - [x] Selaraskan field `product_name`, `product_sku`, `unit`, `physical_qty: null`, `items: []`.
  - [x] Fix search crash, cek status `'closed'`, dan auto-submit `countedMap` di `StockOpname.tsx`.
  - [x] Enforce 1 sesi opname aktif + opname lock di seluruh mutator stok + cek `reserved_stock`.

### `W1-07` Arus Kas Laci & Log Shift Patah (`cash_in`/`cash_drop` vs `in`/`drop`) + Kolom `cash_in` Hilang
- **Severity**: `P1 Critical`
- **File Terdampak**: `frontend-app/src/components/admin/CashFlowManagement.tsx:76-82, 106-118, 290-308, 367`, `frontend-app/src/components/admin/ShiftReports.tsx:269`, `frontend-app/src/types/shift.ts:21`, `main.go:489`, `handlers.go:834, 848, 934, 967-1180, 2670`
- **Akar Masalah / Konflik**:
  - Backend menulis `cash_log.type` sebagai `'cash_in'`, `'cash_drop'`, `'opening'`, `'closing'`, `'qris_sales'`; React hanya mengecek `'in'` / `'drop'` → `totalIn` & `totalDrop` selalu **Rp 0**, filter kosong, dan seluruh baris tampil merah **`KAS KELUAR` / `CASH DROP`**.
  - Tabel `shifts` tidak punya kolom `cash_in` → shift yang sudah `closed` selalu menampilkan `cash_in: 0`, dan `handleExportShiftsCSV` salah menghitung `expected_cash`.
  - Ketiga handler tutup shift (`handleCloseCurrentShift`, `handleCloseShiftSelf`, `handleCloseShift`) tidak atomik dan lupa guard `AND status='open'` + `RowsAffected()` (tutup ganda menghasilkan baris `closing`/`qris_sales` duplikat).
  - `handleOpenShift` (`handlers.go:834`) memaksa `opening_cash == 0` menjadi `500000` (kasir tidak bisa buka shift modal 0, namun nilai negatif lolos).
  - `CashFlowManagement.tsx:76-82, 367` tetap membuka modal dengan fallback dummy `Shift #1` ketika `!currentActiveShift`.
- **Rencana Perbaikan Spesifik**:
  1. Perbarui `types/shift.ts`, `CashFlowManagement.tsx`, dan `ShiftReports.tsx` agar mengenali seluruh 5 enum `cash_log.type` (`opening`, `cash_in`, `cash_drop`, `qris_sales`, `closing`) dengan badge/warna/tanda `+/-` yang tepat.
  2. Hentikan pembukaan modal (`return`) jika `!currentActiveShift` (hapus fallback `Shift #1`).
  3. Tambahkan kolom `cash_in INTEGER DEFAULT 0` pada tabel `shifts` (migration v5), hitung & simpan saat close shift, serta perbaiki rumus `expected_cash` di `handleExportShiftsCSV`.
  4. Bungkus ketiga handler close shift dengan transaksi SQL + guard `AND status='open'` + cek `RowsAffected() == 1` + kembalikan `cash_in`/`cash_out`.
  5. Izinkan `opening_cash == 0` di `handleOpenShift` dan tolak `< 0`.
- **Checklist**:
  - [x] Selaraskan 5 enum `cash_log.type` di `types/shift.ts`, `CashFlowManagement.tsx`, `ShiftReports.tsx`.
  - [x] Blokir modal input arus kas jika tidak ada shift aktif.
  - [x] Tambah kolom `shifts.cash_in` + perbaiki export CSV shift.
  - [x] Guard atomik `AND status='open'` pada ketiga handler close shift & izinkan modal awal `0`.

### `W1-08` Perbaikan Kontrak Laporan Admin, Member History, Export CSV & Reprint Struk
- **Severity**: `P1 Critical`
- **File Terdampak**: `frontend-app/src/components/admin/ETransReportView.tsx:56,364`, `frontend-app/src/services/api.ts:80,153,535`, `handlers.go:2124,2710,3477,3526-3528,3651`, `frontend-app/src/components/admin/StockMonitoring.tsx:62`, `frontend-app/src/components/admin/DailyReportView.tsx:53,274`, `frontend-app/src/components/admin/TransactionHistory.tsx:344-456`, `frontend-app/src/components/admin/AdminPresensiView.tsx:48-55`, `frontend-app/src/pages/admin/AdminScreen.tsx:398-425`
- **Akar Masalah / Konflik & Rencana Perbaikan Spesifik**:
  1. **E-Trans Total Rp 0**: Backend kirim `"total"` (`handlers.go:2124`), React baca `it.total_paid` → ganti ke `it.total` di `api.ts:535` & `ETransReportView.tsx:56,364`.
  2. **Riwayat Transaksi Member Kosong**: `transactions.member_id` berisi string `"YMB-..."`/`"MEM..."`, tetapi `handleMemberTransactions` (`handlers.go:3651`) & `handleAIReport` (`handlers.go:3477`) JOIN ke `m.id` (integer) → ubah JOIN ke `t.member_id = m.member_id`.
  3. **Export Inventory CSV HTTP 500**: `handlers.go:2710` query kolom `online_stock` yang tidak ada di tabel `products` → hapus kolom dari SQL & hitung `MAX(0, stock - reserved_stock)` di Go (perbaiki juga test `csv_export_test.go` agar tidak memakai kolom mock).
  4. **Stock Adjustment Alert `undefined`**: `handlers.go:3769` return `"after"`, React baca `res.new_stock` (`api.ts:153`, `StockMonitoring.tsx:62`) → selaraskan ke `after`.
  5. **Pesan Error Detail Tertelan**: `api.ts:80` pakai `errorBody.error || errorBody.message` sehingga menampilkan kode mesin `"checkout_failed"` / `"opname_incomplete"` → ubah ke `errorBody.message || errorBody.error`.
  6. **Salah Label Infaq (`tax` = 0)**: `DailyReportView.tsx:53,274` & `TransactionHistory.tsx:417` menampilkan `tax` dengan label `"Donasi Infaq"` → hitung infaq riil dari `tx_items` (`name LIKE 'Infaq%'` / field khusus dari backend) dan pisahkan PPN vs Infaq.
  7. **Reprint Struk Kosong**: modal detail di `TransactionHistory.tsx:344-456` tidak punya `id="printable-receipt"` dan meng-hardcode info toko → tambahkan `id="printable-receipt"` dan ambil header/footer toko dari settings.
  8. **KPI Presensi Tanggal Lampau Salah**: `AdminPresensiView.tsx:48-55` selalu menampilkan `masuk_today`/`pulang_today` → hitung KPI dari `attendanceList` tanggal yang dipilih.
  9. **Breadcrumb `online_orders` & Panic `handleGetAISettings`**: tambahkan branch `online_orders` di `AdminScreen.tsx:398-425`, dan guard `if len(v) <= 4` di `handlers.go:3526-3528` agar tidak panic slice bounds out of range.
- **Checklist**:
  - [x] Fix `ETransReportView` (`total`), `MemberTransactions`/`AIReport` JOIN, `ExportInventoryCSV` (`online_stock`).
  - [x] Fix `StockMonitoring` (`after`), `api.ts` error message priority, label & kalkulasi Infaq.
  - [x] Fix `TransactionHistory` reprint (`#printable-receipt`), `AdminPresensiView` KPI filter tanggal, `AdminScreen` breadcrumb, `handleGetAISettings` panic.

### `W1-09` Fix Database Restore 403 (CSRF) & Safe SQLite Backup/Restore
- **Severity**: `P1 Critical`
- **File Terdampak**: `frontend-app/src/services/api.ts:593-609`, `handlers.go:2966-3139`
- **Akar Masalah / Konflik**:
  - `uploadRestore` (`api.ts:593`) hanya kirim `Authorization` tanpa `X-CSRF-Token` → selalu ditolak `403`.
  - `handleRestore` (`handlers.go:3131`) melakukan `os.Rename(tmpPath, dbPath)` saat SQLite masih terbuka (gagal di Windows file lock atau korup karena replay file `-wal`/`-shm` lama), tanpa menghentikan `syncWorker`, dan tidak aman di filesystem read-only Vercel.
  - `handleBackup` (`handlers.go:2973`) memakai `PRAGMA wal_checkpoint(PASSIVE)` (berisiko snapshot tidak lengkap), dan di mode Vercel cloud-export (`handlers.go:3036-3077`) mengeksekusi `SELECT *` dua kali per tabel tanpa `PRAGMA foreign_keys = OFF`.
- **Rencana Perbaikan Spesifik**:
  1. Tambahkan `X-CSRF-Token` di `uploadRestore` (`api.ts`).
  2. Pada `handleRestore`: tolak eksplisit jika `VERCEL=1` (`501/400`); pause `syncWorker` & kunci `checkoutMu`; validasi integritas file SQLite sementara (`PRAGMA integrity_check`); `db.Close()`; hapus `-wal` dan `-shm`; swap file atomik (dengan backup `.pre-restore`); buka ulang `db` & re-enable sync.
  3. Pada `handleBackup`: gunakan `VACUUM INTO <tmp>` (atau `wal_checkpoint(TRUNCATE)` dengan lock) untuk lokal; pada Vercel export, lakukan single-pass `SELECT *` dan sertakan `PRAGMA foreign_keys = OFF;` di awal dump.
- **Checklist**:
  - [x] Kirim header `X-CSRF-Token` dari `uploadRestore`.
  - [x] Perbaiki siklus close/cleanup WAL/reopen/pause-sync di `handleRestore` + blokir di Vercel.
  - [x] Perbaiki snapshot `handleBackup` (lokal & Vercel single-pass + FK off).

---

## Wave 2 — Keamanan, Auth, RBAC & Stabilitas Session Vercel (`P0/P1`, 6 Item)

### `W2-01` Rotasi Token Turso & Hapus Hardcoded Secrets (Aksi Manual User + Kode)
- **Severity**: `P0 Blocker`
- **File Terdampak**: `config.json`, `embed.go`, `.gitignore`, `handlers.go:180, 4772`, `mobile/src/services/api.ts:7-8`
- **Akar Masalah / Konflik**:
  - `config.json` (di-embed via `embed.go`) berisi JWT read/write produksi Turso yang ter-commit di repository GitHub publik.
  - `csrfSecret = "ymb-mart-pos-csrf-secret-key-2026"` (`handlers.go:180`) dipakai sekaligus untuk CSRF dan Manager Price Override HMAC (mudah dipalsukan offline).
  - `getPaymentWebhookSecret()` (`handlers.go:4772`) dan client mobile (`mobile/src/services/api.ts:7-8`) sama-sama meng-hardcode fallback `"ymb-mart-secret-webhook-key-2026"`.
- **Rencana Perbaikan Spesifik**:
  1. **(Aksi Manual User)** Revoke & rotasi auth token Turso di dashboard Turso, lalu perbarui env vars `TURSO_DATABASE_URL` / `TURSO_AUTH_TOKEN` di Vercel.
  2. Keluarkan `config.json` dari tracking Git (`git rm --cached config.json`), tambahkan ke `.gitignore`, pertahankan `config.example.json`.
  3. Ubah pemuatan config di `main.go` & `embed.go` agar membaca file eksternal `config.json` di sebelah executable `.exe` atau environment variables (tanpa embed secret live ke Git publik).
  4. Gunakan `CSRF_SECRET` dari env (fallback random 32-byte kriptografis saat startup desktop, wajib env di Vercel) dan wajibkan `PAYMENT_WEBHOOK_SECRET` dari env tanpa hardcoded fallback di backend maupun mobile.
- **Checklist**:
  - [x] User rotasi token Turso di dashboard & update Vercel env.
  - [x] Untrack `config.json` dari Git + update `.gitignore` + ubah loader di `main.go`/`embed.go`.
  - [x] Hapus hardcoded `csrfSecret` & `PAYMENT_WEBHOOK_SECRET` dari backend & mobile.

### `W2-02` Tutup `GET`/`HEAD` Bypass di `requireCSRF` & Strict HTTP Method Check
- **Severity**: `P0 Blocker`
- **File Terdampak**: `handlers.go:93-121`, `server.go:121-165, 224-250`
- **Akar Masalah / Konflik**:
  - `requireCSRF` langsung meloloskan `GET`/`HEAD`/`OPTIONS` sebelum memvalidasi session token.
  - Sejumlah route mutasi tidak memiliki cek `r.Method` sehingga siapapun tanpa login dapat memanggil:
    - `GET /api/shifts/close` (langsung menutup shift aktif!).
    - `GET /api/checkout` (dengan JSON body, menjalankan checkout & potong stok!).
    - `GET /api/shifts/open` (membuka shift sebagai `admin`).
    - `GET /api/override/approve` (brute-force PIN manajer & mint token override).
  - `/api/mobile/orders`, `/pay`, `/cancel`, `/status` mengembalikan `200 OK` kosong pada method yang tidak didukung (harusnya `405`).
- **Rencana Perbaikan Spesifik**:
  1. Pisahkan middleware `requireAuth` dari `requireCSRF` agar autentikasi tidak pernah terlewati pada method apa pun.
  2. Terapkan helper `requireMethod(method, handler)` pada seluruh route mutasi (`POST`/`PUT`/`DELETE`) di `server.go` dan kembalikan `405 Method Not Allowed` untuk method lain.
- **Checklist**:
  - [x] Pisahkan `requireAuth` dan `requireCSRF`.
  - [x] Tambahkan enforcement `r.Method` (`405`) di semua route mutasi POS, Admin, dan Mobile.
  - [x] Tambah unit test negatif: `GET /api/shifts/close`, `GET /api/checkout`, `GET /api/shifts/open`, `GET /api/override/approve` wajib `405`/`401`.

### `W2-03` Tutup Exploit Checkout Mobile Rp 0 & Validasi Harga Virtual Item POS
- **Severity**: `P0 Blocker`
- **File Terdampak**: `handlers.go:1510-1530, 4969-4990`
- **Akar Masalah / Konflik**:
  - `handleMobileCreateOrder` mempercayai `req.VoucherDiscount` dari client tanpa validasi tabel voucher & tanpa cek `< 0`, serta mempercayai `req.InfaqAmount` tanpa cek `>= 0` → mengirim `infaq_amount: -itemsSubtotal` atau `voucher_discount: itemsSubtotal` menghasilkan `grandTotal = 0`.
  - `handleCheckout` mengizinkan virtual item (`ProductID <= 0`) dengan `Price` & `Name` bebas dari client tanpa validasi.
- **Rencana Perbaikan Spesifik**:
  1. Validasi `it.Qty > 0`, `req.InfaqAmount >= 0`, dan abaikan/tolak `req.VoucherDiscount > 0` sampai mekanisme kode voucher server-side tersedia.
  2. Batasi virtual item POS (`ProductID <= 0`) hanya untuk kategori whitelist (E-Trans / Infaq) dengan validasi harga `> 0`.
- **Checklist**:
  - [x] Validasi `qty > 0`, `infaq_amount >= 0`, tolak `voucher_discount` tak terverifikasi.
  - [x] Batasi dan validasi virtual item di `handleCheckout`.
  - [x] Tambah unit test exploit Rp 0 (infaq negatif, voucher besar, qty negatif).

### `W2-04` Auth Token Mobile (Signed Session/JWT) & Tutup Semua IDOR `/api/mobile/*`
- **Severity**: `P1 Critical`
- **File Terdampak**: `mobile_auth.go:120-294`, `server.go:224-296`, `handlers.go:5327-5850`, `mobile/src/stores/useAuthStore.ts`, `mobile/src/services/api.ts`
- **Akar Masalah / Konflik**:
  - `handleMobileAuthRegister`/`Login` tidak mengeluarkan session token/JWT — `useAuthStore.ts` hanya menyimpan plain JSON di `AsyncStorage`.
  - Seluruh endpoint `/api/mobile/*` terbuka tanpa autentikasi (IDOR): `GET /api/mobile/auth/profile`, `GET /api/mobile/orders` (tanpa parameter dump 50 order + HP + alamat + GPS), `POST /api/mobile/orders/status` (siapapun bisa paksa `completed`/`paid`/`cancelled`), `cancel`, `confirm-transfer`, `GET/POST/DELETE /api/mobile/addresses`, `cleanup`, `push-token`.
  - `handleMobileAuthRegister` (`mobile_auth.go:120-150`) membolehkan siapapun mengambil alih akun member kasir yang belum punya `pin_hash` hanya dengan tahu nomor HP.
  - `handleMobileGetOrders` & `handleMobileGetAddresses` memakai `else if` antara `phone` dan `member_id` (mengabaikan `member_id` bila keduanya dikirim, dan mencocokkan `phone` eksak tanpa normalisasi).
  - Guest mobile memakai ID bersama `'GUEST-0000'` (`useAuthStore.ts:26`) → semua guest melihat order satu sama lain.
  - `useAuthStore.logout()` tidak membersihkan `useAddressStore` & `useCartStore`.
- **Rencana Perbaikan Spesifik**:
  1. Terbitkan token sesi member bertanda tangan (HMAC/JWT dengan expiry + server secret) pada `register`/`login`; simpan terenkripsi di `expo-secure-store` (atau minimal tervalidasi Bearer token).
  2. Verifikasi kepemilikan member di `/api/mobile/auth/profile`, `/api/mobile/addresses`, `/api/mobile/orders` (filter `WHERE member_id = ? OR normalized_phone = ?`), `/cancel`, `/confirm-transfer`, dan `/push-token`.
  3. Pindahkan/lindungi `POST /api/mobile/orders/status` & daftar semua order untuk kasir/admin di bawah `requireCSRF` + `requireAuth(kasir/admin)`; tambahkan `requireCSRF` pada `/api/admin/online-orders/confirm-payment`.
  4. Untuk aktivasi akun member kasir lama tanpa `pin_hash`, tambahkan verifikasi tambahan (OTP/kode aktivasi dari kasir) alih-alih takeover langsung lewat nomor HP.
  5. Ganti `'GUEST-0000'` menjadi UUID per-perangkat atau nonaktifkan query history untuk guest.
  6. Bersihkan `useAddressStore` dan `useCartStore` saat `logout()`.
- **Checklist**:
  - [x] Implementasi token sesi member di `mobile_auth.go` + `mobile/src/services/api.ts`.
  - [x] Tutup IDOR di seluruh endpoint `/api/mobile/*` dan lindungi endpoint admin/kasir dengan auth + CSRF.
  - [x] Perbaiki query `phone`/`member_id` (`OR` + normalisasi) dan hapus kolisi `GUEST-0000`.
  - [x] Tambah verifikasi aktivasi member lama & bersihkan state cart/alamat saat logout.

### `W2-05` Lindungi Endpoint Admin/Sensitif, Tutup Kebocoran Secret & Aktifkan Rate Limiter
- **Severity**: `P1 Critical`
- **File Terdampak**: `server.go`, `handlers.go:158, 270-302, 648, 3142, 3278, 3580, 3823, 4446`
- **Akar Masalah / Konflik**:
  - `GET /api/settings` publik mengembalikan **`ai_webhook_secret` plaintext**; jika secret kosong (default), `POST /api/ai/webhook` melewati auth dan mengizinkan perubahan stok bebas.
  - Endpoint baca sensitif tanpa auth: `GET /api/products?admin=1` (bocorkan harga modal `cost`), `/api/stock-report`, `/api/daily-report`, `/api/transactions`, `/api/shifts`, `/api/shifts/active`, `/api/cash/log`, `/api/members*`, `/api/products/*/movements`, `/api/alerts/low-stock`, `/api/ai/settings`, `/api/presensi/today`, `/api/receipt/`.
  - Endpoint mutasi tanpa auth: `POST /api/ws-broadcast` (spoof QRIS di layar pelanggan / alert order palsu) & `POST /api/sync/trigger`.
  - `checkRateLimit()` (`handlers.go:158`) adalah dead code (tidak pernah dipanggil di login/PIN/override/presensi).
  - `handleChangePassword` tidak mengecek `req.Username == sess.username` dan tidak mencabut sesi lama.
  - `validateSession` hanya mengembalikan `(role, bool)` sehingga 6 handler mencatat aktor audit sebagai `"admin"` alih-alih username riil.
  - `handleRecordPresensi` tidak memvalidasi `token` QR dinamis dari `handleGetPresensiQRToken`.
  - Token Price Override reusable selama 2 jam dan diskon item/keranjang 100% bebas tanpa approval manajer.
  - `corsMiddleware` (`server.go:631`) belum mengizinkan `X-Signature`, `X-Api-Key`.
- **Rencana Perbaikan Spesifik**:
  1. Hapus `ai_webhook_secret` dari response `GET /api/settings`; tolak `POST /api/ai/webhook` (`403/503`) jika secret kosong.
  2. Sembunyikan `cost` dari `GET /api/products` kecuali pemanggil terverifikasi `admin`; pasang `requireAuth`/`adminOnly` pada seluruh endpoint laporan/sensitif/mutasi di atas.
  3. Validasi `display_token` (atau `requireAuth`) pada `POST /api/ws-broadcast` dan `/api/customer-display/state`.
  4. Panggil `checkRateLimit()` pada `handleLogin`, `handleMobileAuthLogin`, `handleApprovePriceOverride`, dan `handleRecordPresensi`.
  5. Validasi `req.Username == sess.username` (kecuali admin reset user lain) di `handleChangePassword` + hapus sesi lama user.
  6. Tambah helper `getSessionUser(token)` untuk audit log username riil; aktifkan validasi token QR dinamis di `handleRecordPresensi` (dengan toleransi 1 window ±30s).
  7. Jadikan token Price Override single-use (nonce tersimpan/TTL pendek 15 menit) dan batasi diskon kasir tanpa approval manajer.
  8. Tambahkan `X-Signature`, `X-Api-Key` ke `Access-Control-Allow-Headers`.
- **Checklist**:
  - [x] Strip `ai_webhook_secret` dari `GET /api/settings` & harden `POST /api/ai/webhook`.
  - [x] Pasang auth/RBAC di semua endpoint sensitif & `display_token`/auth di `/api/ws-broadcast`.
  - [x] Aktifkan `checkRateLimit()` di semua endpoint auth/PIN/presensi.
  - [x] Fix `handleChangePassword`, audit username riil, validasi QR Presensi, dan single-use override token.

### `W2-06` Stabilitas Session Local/Vercel & Isolasi Sesi Tab Admin vs Kasir
- **Severity**: `P1 Critical`
- **File Terdampak**: `main.go:44-150`, `handlers.go:825, 948, 967-1047, 1442, 3554-3569`, `frontend-app/src/services/api.ts:18-82`, `frontend-app/src/stores/useAuthStore.ts`
- **Akar Masalah / Konflik**:
  - `getSessionInfo` (`handlers.go:3554`) hanya mengecek map in-memory `sessions` (tidak fallback ke tabel `active_sessions` seperti `validateSession`) → `GET /api/shifts/current` selalu return `null` setelah restart / cold start Vercel.
  - `createSession` & `deleteSession` (`main.go:49, 105`) menulis DB lewat goroutine async → pada Vercel lambda bisa freeze sebelum selesai (random `401` setelah login / logout gagal). `cleanupSessions()` tidak pernah menghapus baris expired di DB.
  - `handleOpenShift`, `handleCloseCurrentShift`, dan `handleCheckout` mempercayai `req.Cashier`/`req.ShiftID` dari client → kasir A bisa menutup/memasukkan transaksi ke shift kasir B.
  - React SPA memakai 1 key `ymb_session_token` & `ymb_user` di `localStorage` → membuka `/admin` dan `/kasir` di tab berbeda pada browser yang sama saling menimpa sesi.
  - `cachedCSRF` di `api.ts:18-38` disimpan selamanya tanpa retry refresh saat `403`, dan `api.ts:79-82` tidak auto-logout saat `401`.
- **Rencana Perbaikan Spesifik**:
  1. Tambahkan fallback query `active_sessions` ke `getSessionInfo()`; lakukan INSERT/DELETE `active_sessions` secara sinkron saat `VERCEL=1`; bersihkan baris expired DB secara berkala.
  2. Ikat `handleOpenShift`, `handleCloseCurrentShift`, dan `handleCheckout` ke user sesi terautentikasi (kecuali admin yang eksplisit memilih shift target).
  3. Pisahkan key storage sesi per konteks (`/admin` vs `/kasir`) atau gunakan `sessionStorage` + expiry eksplisit.
  4. Tambahkan interceptor `401` (clear session & redirect `/login`) dan `403 CSRF` (refresh `csrf-token` & retry 1x) di `api.ts`.
- **Checklist**:
  - [x] Fallback DB di `getSessionInfo()` + sinkron `active_sessions` write di Vercel.
  - [x] Ikat shift/checkout ke user sesi terautentikasi.
  - [x] Pisahkan namespace sesi Admin vs Kasir + auto-logout `401` + auto-refresh CSRF `403`.

---

## Wave 3 — Sync Engine 2-Arah, SQLite Integrity, POS Parity & Customer Display (`P1/P2`, 6 Item)

### `W3-01` Perbaikan Sync Engine 2-Arah (`sync_engine.go`)
- **Severity**: `P1 Critical`
- **File Terdampak**: `sync_engine.go:397-464, 562, 765, 845-1450`, `mobile_auth.go:133, 163`
- **Akar Masalah / Konflik**:
  - Push `members` (`sync_engine.go:1156, 1170`) query kolom `joined_at` yang **tidak ada** (skema `main.go:453` memakai `created_at`) → member lokal gagal push diam-diam & `PendingCount` nyangkut selamanya. `pin_hash` tidak di-sync dua arah dan `mobile_auth.go` tidak set `sync_status='pending'` / `TriggerSync()`.
  - Push `online_order_items` (`sync_engine.go:1397`) selalu `INSERT` ulang semua item setiap kali status order berubah → duplikasi N× di Turso. Kolom `delivery_lat`, `delivery_lng`, `push_token`, tabel `customer_push_tokens`, dan `products.reserved_stock` absen dari sync.
  - `settings` hanya di-pull (tidak di-push) → perubahan setting di PC lokal tertimpa balik tiap 15 detik oleh Turso (`ad_images` juga tidak tersinkronisasi).
  - Double stock deduction di cloud: produk diedit lokal lalu dijual offline → push produk kirim stok pasca-jual, lalu push transaksi mengurangi stok lagi (`sync_engine.go:1066`).
  - `shifts` dicocokkan lewat natural key `(cashier, opened_at)` dan memperoleh `cloudShiftID` baru di cloud, namun `transactions` & `cash_log` tetap push `shift_id` lokal mentah (merusak relasi shift multi-PC).
  - Kolom audit `tx_items` (`override_price`, `override_manager`, `override_reason`) tidak ikut di-sync.
  - `pushLocalProductsToCloud` (`sync_engine.go:889-892`) mengubah `inventory_movements.product_id` sebelum `products.id` saat `PRAGMA foreign_keys = ON` aktif (gagal FK constraint diam-diam, dan mengabaikan `stock_opname_items`/`online_order_items`).
- **Rencana Perbaikan Spesifik**:
  1. Ganti `joined_at` → `created_at`, tambahkan `pin_hash` pada pull/push `members`, set `sync_status='pending'` + `TriggerSync()` di `mobile_auth.go`.
  2. Cek `COUNT(*) == 0` sebelum insert `online_order_items` di cloud; tambahkan `delivery_lat`, `delivery_lng`, `push_token`, `reserved_stock`, serta sync `customer_push_tokens`.
  3. Tambahkan pelacakan perubahan lokal (`updated_at` / tabel dirty key) agar `settings` tersinkronisasi dua arah tanpa menimpa editan lokal; tentukan strategi sinkronisasi ringan untuk `ad_images` (URL/hash).
  4. Hentikan pengurangan stok ganda di cloud saat push transaksi (atau gunakan ledger `inventory_movements` sebagai source of truth / pisahkan dirty flag metadata vs stok).
  5. Buat peta `localShiftID -> cloudShiftID` saat push shift dan gunakan `cloudShiftID` saat push `transactions` & `cash_log`.
  6. Sertakan `override_price`, `override_manager`, `override_reason` pada sync `tx_items`.
  7. Gunakan transaksi dengan `PRAGMA foreign_keys = OFF` (atau remapping UUID/SKU natural key) saat rekonsiliasi ID `products`.
- **Checklist**:
  - [x] Fix push `members` (`created_at` + `pin_hash`) & trigger dari `mobile_auth.go`.
  - [x] Stop duplikasi `online_order_items` + sync `reserved_stock`, GPS, `push_token`, `customer_push_tokens`.
  - [x] Sync 2-arah `settings` & audit columns `tx_items`.
  - [x] Fix double stock deduction, remap `shift_id` multi-PC, dan FK rewrite produk.

### `W3-02` Urutan DDL `main.go`, SQLite Concurrency & Kebijakan PPN
- **Severity**: `P1 Critical`
- **File Terdampak**: `main.go:397-719`, `handlers.go:1639, 2857`
- **Akar Masalah / Konflik**:
  - `ALTER TABLE stock_opname_sessions/stock_opname_items ADD COLUMN sync_status` (`main.go:550-551`) dijalankan **sebelum** `CREATE TABLE` keduanya (`main.go:650-671`) → pada DB fresh, endpoint opname & `GetSyncStatus` gagal `no such column: sync_status` sampai restart.
  - `db.SetMaxOpenConns(10)` (`main.go:397`) bertentangan dengan komentar single-connection (berisiko `SQLITE_BUSY` dan `PRAGMA foreign_keys = ON` hanya berlaku di 1 koneksi pool).
  - `InitSyncEngine` (`main.go:406`) dijalankan sebelum migrasi tabel selesai.
  - `main.go:719` memaksa `UPDATE settings SET value='0' WHERE key='ppn_rate'` setiap startup, sementara `handlers.go:1639` meng-hardcode `tax := 0`.
  - `handleSalesTrend` (`handlers.go:2857`) memakai `date('now', 'localtime', '-8 days')` (UTC di Vercel, WIB di Windows).
- **Rencana Perbaikan Spesifik**:
  1. Pindahkan `ALTER TABLE` setelah `CREATE TABLE`, sertakan `sync_status` langsung di definisi `CREATE TABLE`, dan naikkan `schema_migrations` ke versi `5` (pastikan migrasi dijalankan juga pada Turso bila versi `< 5`).
  2. Set `db.SetMaxOpenConns(1)` untuk SQLite lokal (atau terapkan `PRAGMA` via DSN `_pragma=foreign_keys(1)`).
  3. Jalankan `InitSyncEngine` **setelah** seluruh DDL & seed selesai.
  4. Hapus reset paksa `ppn_rate='0'` saat startup; implementasikan kalkulasi PPN/`tax_rate` dinamis atau putuskan sembunyikan UI PPN jika nonaktif.
  5. Ganti `date('now', 'localtime', ...)` dengan parameter tanggal WIB di `handleSalesTrend`.
- **Checklist**:
  - [x] Fix urutan DDL `stock_opname_*` + bump `schema_migrations` ke v5.
  - [x] Set `SetMaxOpenConns(1)` / DSN PRAGMA + start `InitSyncEngine` setelah migrasi selesai.
  - [x] Hapus reset paksa `ppn_rate='0'` + perbaiki timezone `handleSalesTrend`.

### `W3-03` Penyatuan Key Settings, Offline QRIS & ReceiptPrint
- **Severity**: `P1 Critical`
- **File Terdampak**: `SystemSettings.tsx`, `PaymentModal.tsx:65,272,286`, `ReceiptPrint.tsx:78-82,178-180`, `ShiftModal.tsx:82`, `CartTable.tsx:154`, `StockMonitoring.tsx:52`, `CustomerAdManager.tsx:25-31,129-145,552`, `CustomerScreen.tsx:23-28,375-378`, `handlers.go:775`
- **Akar Masalah / Konflik**:
  - Key setting tidak konsisten: `default_opening_cash` vs `opening_cash` (dan hardcode `'500000'` di `ShiftModal.tsx`); `ai_stock_threshold` vs `low_stock_threshold` (dan hardcode `10` di `StockMonitoring.tsx:52` yang menimpa `min_stock` per produk); `default_infaq` vs hardcode `[0, 1000, 2000, 5000]`; `qris_image_data` vs `qris_image`.
  - `PaymentModal.tsx:65,272` memakai URL eksternal `https://api.qrserver.com/...` dengan dummy merchant LinkAja `936009980000012345` + rekening dummy `BSI 7123-456-789` (mati saat offline).
  - `ReceiptPrint.tsx` meng-hardcode nama/alamat/HP/footer toko.
  - `SystemSettings.tsx` belum punya input `etrans_admin_fee` dan `public_presensi_url`.
  - `CustomerAdManager.tsx` simpan `original_price` & `promo_tag` sementara `CustomerScreen.tsx` baca `old_price` & hardcode tag; bug multi-file upload >2MB menggugurkan seluruh batch; `@keyframes marquee` belum terdefinisi.
  - `handleAddProduct` (`handlers.go:775`) mengabaikan `promo_price` & `promo_active` saat tambah produk baru.
- **Rencana Perbaikan Spesifik**:
  1. Satukan satu set canonical key: `opening_cash`, `low_stock_threshold`, `default_infaq`, `qris_image_data`, `etrans_admin_fee`, `public_presensi_url`; tambahkan input yang hilang di `SystemSettings.tsx`.
  2. Tampilkan `qris_image_data` lokal di `PaymentModal.tsx` (hapus `api.qrserver.com`, dummy LinkAja, dummy BSI — ambil info bank dari settings atau sembunyikan bila belum diatur).
  3. Hubungkan `ReceiptPrint.tsx`, `ShiftModal.tsx`, dan `CartTable.tsx` (preset infaq) ke settings API.
  4. Hapus argumen hardcoded `10` di `StockMonitoring.tsx:52` agar backend memakai `min_stock` per produk + `low_stock_threshold` global.
  5. Selaraskan `old_price` / `promo_tag`, tambahkan `@keyframes marquee`, dan perbaiki counter `loadedCount` di `CustomerAdManager.tsx`.
  6. Simpan `promo_price` dan `promo_active` pada `handleAddProduct`.
- **Checklist**:
  - [x] Satukan canonical keys di `SystemSettings.tsx`, backend, dan seluruh komponen POS.
  - [x] Hapus QRIS/rekening dummy & `api.qrserver.com` dari `PaymentModal.tsx`.
  - [x] Hubungkan `ReceiptPrint.tsx` ke settings toko & perbaiki `StockMonitoring.tsx`, `CustomerAdManager.tsx`, `handleAddProduct`.

### `W3-04` Fix Customer Display (`/customer`) WS Leak & Checkout Total 0
- **Severity**: `P1 Critical`
- **File Terdampak**: `frontend-app/src/pages/customer/CustomerScreen.tsx:145-247`, `frontend-app/src/pages/pos/POSScreen.tsx:357-381`, `frontend-app/src/components/pos/PaymentModal.tsx:101`, `frontend-app/src/stores/usePOSStore.ts:30,129`
- **Akar Masalah / Konflik**:
  - `[grandTotal]` ada di dependency array `useEffect` WS (`CustomerScreen.tsx:197`) → setiap scan barang menutup/membuka ulang WS & `onclose` memicu `setTimeout` orphan yang membocorkan koneksi WebSocket permanen. Tidak ada exponential backoff maupun initial recovery via `/api/customer-display/state`.
  - Saat checkout selesai, `POSScreen.tsx:381` memanggil `clearCart()` (yang mengirim `broadcastResetDisplay` → `grandTotal=0`, `items=[]`) **sebelum** `PaymentModal.tsx:101` broadcast `new_transaction` tanpa `items`/`cashier` → layar customer menampilkan keranjang kosong + Total `0` + Kembalian.
  - `usePOSStore.ts:30,129` meng-hardcode nama kasir `'Kasir'`.
- **Rencana Perbaikan Spesifik**:
  1. Hapus `[grandTotal]` dari dependency array `useEffect` WS di `CustomerScreen.tsx`; gunakan ref `isMounted` agar cleanup tidak menjadwalkan reconnect orphan.
  2. Tambahkan exponential backoff (1s → 2s → 4s → 8s → max 16s) dan fetch snapshot awal dari `GET /api/customer-display/state`.
  3. Pertahankan `items`, `grand_total`, dan `cashier` saat broadcast `new_transaction`, panggil `setGrandTotal(data.grand_total)` di `CustomerScreen`, dan tunda `reset_display` beberapa detik (misal 5s setelah bayar) agar pembeli sempat melihat total & kembalian.
  4. Ambil nama kasir riil dari `useAuthStore.getState().user?.displayName`.
- **Checklist**:
  - [x] Hapus `[grandTotal]` dari deps WS + guard unmount + exponential backoff + state recovery.
  - [x] Perbaiki urutan `clearCart()` vs `broadcastNewTransaction()` + kirim `items`/`grand_total`/`cashier`.
  - [x] Gunakan nama kasir riil dari `useAuthStore`.

### `W3-05` Tutup Gap Fitur React SPA vs PRD & Legacy HTML
- **Severity**: `P2 Medium`
- **File Terdampak**: `POSScreen.tsx`, `CartTable.tsx`, `ProductCard.tsx`, `LoginScreen.tsx`, `ShiftReports.tsx`, `ProductManagement.tsx`, `MemberManagement.tsx`, `PortalScreen.tsx`, `PresensiScreen.tsx`, `ShiftModal.tsx`, `App.tsx`, `useBarcodeScanner.ts`, `usePOSShortcuts.ts`, `server.go:135-148`
- **Item Paritas Konkret**:
  - [x] **Price Override + Manager Approval UI** di `CartTable.tsx`/`POSScreen.tsx` (konek ke `POST /api/override/approve`).
  - [x] **UI Diskon per Item & Keranjang** (hubungkan ke `usePOSStore.setDiscount`).
  - [x] **Stock Opname Lock Badge & Guard** di `ProductCard.tsx`/`POSScreen.tsx` + listener WS `opname_status_changed`.
  - [x] **Real-time WS Alert Order Online** di `POSScreen.tsx` (ganti polling 15s, double-chime audio, auto-dismiss toast, `Esc` menutup modal).
  - [x] **Barcode Scanner & Shortcuts**: isolasi scanner dari `<input>` fokus (agar tidak mengotori `searchQuery`), memoize handler `usePOSShortcuts`, cegah shortcut aktif di dalam modal, lengkapi shortcut PRD (`F1` Help, `F6`/`F7` Shift/Kas, `F10` QRIS).
  - [x] **Force PIN Change** saat `password_changed === 0` di `LoginScreen.tsx`.
  - [x] **Member Edit & Delete** (`PUT`/`DELETE /api/members/:id` di `server.go`/`handlers.go` + tombol di `MemberManagement.tsx`).
  - [x] **Admin Force-Close Shift** di `ShiftReports.tsx` (`POST /api/shifts/:id`).
  - [x] **Export CSV Server-Side (UTF-8 BOM)** di `ShiftReports.tsx` & `ProductManagement.tsx` (gunakan endpoint `/api/reports/*/export-csv`; perbaiki CSV quoting di `DailyReportView.tsx`).
  - [x] **Render Foto Produk (`image_url`)** di POS `ProductCard.tsx` + badge status sync Turso di `POSScreen.tsx` + input qty manual di `CartTable.tsx`.
  - [x] **Portal Live Status** di `PortalScreen.tsx` (fetch `/health`, `/api/sync/status`, `/api/shifts/active`).
  - [x] **Cache Invalidation Konsisten**: invalidasi `['pos-products']` di seluruh mutasi produk/stok/opname/tx Admin.
  - [x] **Route Parity `App.tsx`**: tangani `/dashboard`, `/admin-dashboard`, `/v2`, `/receipt` (query param `?tx=`).
  - [ ] **Presensi**: [x] hapus double-chime (`BroadcastChannel` vs WS), WS auto-reconnect, ganti fallback QR `api.qrserver.com` dengan library lokal `qrcode`; [ ] opsional kamera scanner browser (`BarcodeDetector`) belum ditambahkan.
  - [x] **ShiftModal Close Summary**: simpan snapshot nama kasir sebelum `onShiftUpdated()` mengosongkan `currentShift`.
  - [x] **Audit Scrollbar**: hapus `.customer-scroll::-webkit-scrollbar` di `CustomerScreen.tsx:318` dan tambah `no-scrollbar` di container scrollable sesuai `AI_RULES.md`.

### `W3-06` Hardening Auto-Updater (`updater.go`, `updater_windows.go`)
- **Severity**: `P2 Medium`
- **File Terdampak**: `updater.go:74-82, 137-148, 286-348, 370-468`, `updater_windows.go:16`
- **Rencana Perbaikan Spesifik**:
  - [x] Perketat `isAllowedUpdateHost` agar memvalidasi path repo `/masjidmerahcikumpa/ymb-mart/` (bukan sembarang repo GitHub).
  - [x] Flush `DoSync()` & kunci `checkoutMu` sebelum `db.Close()` dan restart; jangan lepas `updateInProgress` sebelum proses restart dimulai.
  - [x] Wajibkan `manifest.Size > 0`, cek permission tulis `exeDir`, tangani error `os.Remove(oldPath)`.
  - [x] Escape path executable di `updater_windows.go` terhadap karakter `&`, `%`, `^`, `!`, `"`.
  - [x] Tampilkan error fetch manifest di `handleCheckUpdate` meski `result.Reason` terisi; dukung pre-release suffix di `normalizeVersion`.
  - [x] Pertimbangkan rollback otomatis ke `.old` jika startup binary baru gagal & download async terpisah dari `r.Context()`.

---

## Wave 4 — Perbaikan Mobile App, Push Notification & Cleanup Repo (`P2/P3`, 4 Item)

### `W4-01` Fix Core Mobile Flows (Catalog, Cart, Tracking, History, Addresses, API Resilience)
- **Severity**: `P2 Medium`
- **File Terdampak**: `mobile/src/app/explore.tsx:70`, `mobile/src/app/product/[id].tsx`, `mobile/src/app/cart/index.tsx`, `mobile/src/app/order/history.tsx`, `mobile/src/app/order/tracking.tsx`, `mobile/src/components/common/AddressModal.tsx`, `mobile/src/stores/useCartStore.ts`, `mobile/src/stores/useAddressStore.ts`, `mobile/src/services/api.ts`, `mobile/src/app/index.tsx`, `mobile/src/app/profile.tsx`
- **Checklist**:
  - [x] **Filter Kategori `explore.tsx:70`**: ubah perbandingan ke case-insensitive (`.toLowerCase()`).
  - [x] **Detail Produk `product/[id].tsx`**: hapus fallback `MOCK_PRODUCTS[0]`, baca dari `useCatalogStore` (jangan download ulang semua produk + base64), fix bug qty dobel saat add lagi, blokir tombol add jika `stock <= 0`, sambungkan `Share.share`, hapus kontrol mati `deliveryMethod`.
  - [x] **Cart & Checkout `cart/index.tsx` + `useCartStore.ts`**: persist keranjang ke `AsyncStorage`, hitung countdown dari `res.expires_at` server + aksi auto-expire, pisahkan tombol `"Bayar Nanti"` vs `"Batalkan Pesanan"`, hapus fallback fake phone `'081234567890'` dan dummy address saat `pickup`.
  - [x] **Order Tracking `tracking.tsx`**: tangani status `cancelled`, hentikan polling 10s saat status terminal (`completed`/`cancelled`), perbaiki teks Step 1 (`pending_payment`/`awaiting_verification` bukan "terverifikasi otomatis"), sembunyikan peta/kurir untuk order `pickup`, hapus fallback order/alamat hardcoded, tambah tombol Batalkan (saat `pending_payment`), perbaiki label `LUNAS`.
  - [x] **Order History `history.tsx`**: perbaiki `reorderItems` agar membaca item dari order backend (bukan hanya `useCartStore.orders` in-memory), perbaiki badge status aktif (jangan semua `"Sedang Diantar"`), tambah chip filter `cancelled`, perbaiki label `(LUNAS)` di modal invoice.
  - [x] **Alamat `AddressModal.tsx`**: sertakan `memberId` saat simpan alamat, tambah UI edit/hapus alamat (`useAddressStore.deleteAddress`), oper `storeConfig` dari `/api/settings` di `index.tsx` & `profile.tsx`.
  - [x] **API Resilience `mobile/src/services/api.ts`**: parsing error JSON aman (hindari `SyntaxError` pada plain-text `405`/`502`), teruskan field `out_of_stock_item`/`available_online` dan `max_delivery_km`, pisahkan cache foto base64 dari key tunggal `AsyncStorage` (cegah limit CursorWindow 2MB Android).

### `W4-02` Mobile Profile, Scanner & Data Kurir
- **Severity**: `P2 Medium`
- **File Terdampak**: `mobile/src/app/profile.tsx`, `mobile/src/components/common/AuthModal.tsx`, `mobile/src/components/common/BarcodeScannerModal.tsx`, `mobile/src/components/common/LeafletMap.tsx`, `main.go:539`, `handlers.go:5000`
- **Checklist**:
  - [x] Panggil `refreshProfile()` saat tab profil fokus.
  - [x] Implementasi copy clipboard riil (`expo-clipboard`) untuk Member ID & ganti QR `api.qrserver.com` + barcode statis dengan generator lokal berbasis `user.memberId`.
  - [x] Hapus tukar poin palsu lokal (atau sambungkan ke endpoint backend riil) dan sinkronkan label versi app (`1.0.0` vs `2.2.0`).
  - [x] Lengkapi `AuthModal.tsx`: auto-switch tab Register saat `PIN_NOT_SET`, field email opsional, alur Lupa/Ganti PIN & Edit Profil.
  - [x] Pasang `expo-camera` untuk scan barcode native nyata di `BarcodeScannerModal.tsx` (atau tandai jelas sebagai input manual bila belum dipasang).
  - [x] Ganti hardcoded `"Pak Joko (Kurir Kilat Masjid)"`, `"+628123456789"`, `"Honda Vario • B 1234 XYZ"` dengan data dari settings/backend, dan hentikan rebuild WebView HTML berulang + pergerakan titik tengah palsu di `LeafletMap.tsx`.

### `W4-03` Aktivasi Expo Push Notifications (Opsional Produksi)
- **Severity**: `P2 Medium`
- **File Terdampak**: `mobile/package.json`, `mobile/app.json`, `mobile/src/services/notifications.ts`, `mobile/src/app/cart/index.tsx:249`, `handlers.go:5317, 5376, 5549, 5584, 5761, 6101`
- **Checklist**:
  - [x] Install `expo-notifications` di `mobile/` dan tambahkan plugin + permission `POST_NOTIFICATIONS` di `mobile/app.json`.
  - [x] Kirim `{ projectId }` dari `app.json` ke `getExpoPushTokenAsync(...)`.
  - [x] Panggil `syncPushTokenWithBackend` saat login dan kirim `push_token` dalam payload `createMobileOrder`.
  - [x] Di mode Vercel, kirim request Expo Push secara sinkron dengan timeout pendek (2s) agar tidak terpotong freeze lambda.

### `W4-04` Pembersihan File Orphan, Duplikat & Dead Code
- **Severity**: `P3 Cleanup`
- **File Terdampak**: `baiturrahman-mart-mobile/`, `home-screen.html`, `product-detail.html`, `mobile/`, `frontend/`
- **Checklist**:
  - [x] Hapus folder orphan `baiturrahman-mart-mobile/` (prototipe HTML & dokumen `/api/v1/mobile/*` yang konflik dengan `mobile/`).
  - [x] Hapus duplikat identik di root: `home-screen.html` dan `product-detail.html`.
  - [x] Hapus dead code & template bawaan Expo di `mobile/`: `animated-icon.tsx`, `animated-icon.web.tsx`, `animated-icon.module.css`, `app-tabs.tsx`, `app-tabs.web.tsx`, `external-link.tsx`, `hint-row.tsx`, `themed-text.tsx`, `themed-view.tsx`, `web-badge.tsx`, `ui/collapsible.tsx`, `hooks/use-color-scheme*.ts`, `hooks/use-theme.ts`, `components/home/FlashSaleSection.tsx`, `constants/mockData.ts`.
  - [x] Hapus dependency tidak terpakai `@tanstack/react-query` dari `mobile/package.json`.
  - [ ] Evaluasi penghapusan legacy `frontend/*.html` (~350KB) setelah seluruh checklist **Wave 3 (`W3-05`)** selesai dan diverifikasi di kasir fisik.

---

## Protokol Verifikasi Per Wave

Setiap selesai 1 Wave, jalankan verifikasi wajib berikut sebelum commit/push:

```powershell
# 1. Backend Go: unit test & compile check (tanpa mengotori repo)
go test -v ./...
go build -o "$env:TEMP\ymb-mart-verify.exe" .
Remove-Item "$env:TEMP\ymb-mart-verify.exe" -Force -ErrorAction SilentlyContinue

# 2. Frontend React SPA: type-check & sinkronisasi frontend_dist/
cd frontend-app
npx tsc --noEmit
npm run build
cd ..

# 3. Mobile Expo: type-check
cd mobile
npx tsc --noEmit
cd ..

# 4. Pastikan working tree hanya memuat perubahan yang disengaja
git status --short
```

### Checklist Uji End-to-End (E2E) per Wave
- **Wave 1**: Buat order online → tunggu >30 detik (masih `pending_payment`) → tap bayar (`awaiting_verification`) → konfirmasi kasir → cek omzet Dashboard, Daily Report, Kartu Stok, & poin member; uji cancel `awaiting_verification` melepas `reserved_stock`; uji void transaksi tetap `voided` setelah siklus sync; uji Stock Opname search, Cash Flow `cash_in`/`cash_drop`, E-Trans total, Member history, Export CSV, Database Restore, dan Reprint Struk.
- **Wave 2**: Uji `GET` ke endpoint mutasi mengembalikan `405`/`401`; uji exploit infaq negatif/voucher besar ditolak; uji IDOR `/api/mobile/*` tanpa token ditolak; uji `GET /api/settings` tidak mengandung `ai_webhook_secret`; uji buka `/admin` & `/kasir` di 2 tab browser tidak saling menimpa sesi; uji `/api/shifts/current` pasca restart server.
- **Wave 3**: Uji sync 2-arah pada 2 PC/DB lokal vs Turso (member baru, edit produk + transaksi offline, multi-PC shift ID, `online_order_items` tidak dobel); uji Customer Display scan 10 item (jumlah koneksi WS tetap 1) & checkout (total tampil benar sebelum reset); uji offline QRIS lokal & Price Override di React POS.
- **Wave 4**: Uji filter kategori kapital di `explore.tsx`, reorder dari riwayat backend, tracking status `cancelled` & `pickup`, simpan/hapus alamat dengan GPS, serta `expo start` bersih setelah cleanup file orphan.
