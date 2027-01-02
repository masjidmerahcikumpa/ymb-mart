import type { Product, Category } from '@/types/product'
import type { CheckoutPayload, Transaction, HoldTransaction } from '@/types/transaction'
import type { Shift, CashLog } from '@/types/shift'
import type { Member } from '@/types/member'
import type {
  StatsData,
  SalesTrendPoint,
  PaymentBreakdownItem,
  InventoryMovement,
  StockOpnameSession,
  StockOpnameDetail,
  UserAccount,
  LowStockProduct,
} from '@/types/admin'

export const API_BASE = ''

export type AuthScope = 'admin' | 'kasir'

export interface StoredAuthUser {
  username: string
  displayName: string
  role: 'admin' | 'cashier' | 'kasir'
}

const cachedCSRFByScope: Record<AuthScope, string | null> = {
  admin: null,
  kasir: null,
}

let lastLoginScope: AuthScope | null = null

const LEGACY_TAB_TOKEN_KEY = 'ymb_tab_session_token'
const LEGACY_TAB_USER_KEY = 'ymb_tab_user'
const ADMIN_TOKEN_KEY = 'ymb_admin_session_token'
const ADMIN_USER_KEY = 'ymb_admin_user'
const KASIR_TOKEN_KEY = 'ymb_kasir_session_token'
const KASIR_USER_KEY = 'ymb_kasir_user'

function roleStorageKeys(scope: AuthScope) {
  if (scope === 'admin') {
    return { tokenKey: ADMIN_TOKEN_KEY, userKey: ADMIN_USER_KEY }
  }
  return { tokenKey: KASIR_TOKEN_KEY, userKey: KASIR_USER_KEY }
}

function cleanupLegacySharedKeys() {
  if (typeof window === 'undefined') return
  const legacyTok = localStorage.getItem('ymb_session_token') || ''
  const legacyUser = localStorage.getItem('ymb_user') || ''
  if (legacyTok && legacyUser) {
    try {
      const parsed = JSON.parse(legacyUser)
      const scope: AuthScope = parsed?.role === 'admin' ? 'admin' : 'kasir'
      const keys = roleStorageKeys(scope)
      if (!localStorage.getItem(keys.tokenKey)) {
        localStorage.setItem(keys.tokenKey, legacyTok)
        localStorage.setItem(keys.userKey, legacyUser)
      }
    } catch {
      // ignore parse error
    }
    localStorage.removeItem('ymb_session_token')
    localStorage.removeItem('ymb_user')
  }
  sessionStorage.removeItem(LEGACY_TAB_TOKEN_KEY)
  sessionStorage.removeItem(LEGACY_TAB_USER_KEY)
}

export function resolveActiveAuthScope(explicitScope?: AuthScope): AuthScope {
  if (explicitScope) return explicitScope
  if (typeof window === 'undefined') return 'admin'
  const path = window.location.pathname || ''
  if (path.startsWith('/admin') || path.startsWith('/dashboard')) return 'admin'
  if (path.startsWith('/kasir')) return 'kasir'
  if (path.startsWith('/login')) {
    if (lastLoginScope) return lastLoginScope
    const params = new URLSearchParams(window.location.search || '')
    const redirect = params.get('redirect') || ''
    if (redirect.startsWith('/admin') || redirect.startsWith('/dashboard')) return 'admin'
    if (redirect.startsWith('/kasir')) return 'kasir'
    return 'kasir'
  }
  if (localStorage.getItem(KASIR_TOKEN_KEY)) return 'kasir'
  return 'admin'
}

export function getSessionSlot(scope: AuthScope): { token: string; user: StoredAuthUser } | null {
  if (typeof window === 'undefined') return null
  cleanupLegacySharedKeys()
  const { tokenKey, userKey } = roleStorageKeys(scope)
  const token = localStorage.getItem(tokenKey) || ''
  const rawUser = localStorage.getItem(userKey) || ''
  if (!token || !rawUser) return null
  try {
    const parsed = JSON.parse(rawUser) as StoredAuthUser
    if (!parsed || !parsed.role) return null
    if (scope === 'admin' && parsed.role !== 'admin') return null
    return { token, user: parsed }
  } catch {
    return null
  }
}

export async function getCSRFToken(forceRefresh = false, scope?: AuthScope): Promise<string> {
  const activeScope = resolveActiveAuthScope(scope)
  if (cachedCSRFByScope[activeScope] && !forceRefresh) {
    return cachedCSRFByScope[activeScope] as string
  }
  const sessionToken = getSessionToken(activeScope)
  if (!sessionToken) return ''
  try {
    const res = await fetch(`${API_BASE}/api/csrf-token`, {
      headers: { Authorization: sessionToken },
    })
    if (res.status === 401) {
      if (typeof window !== 'undefined') {
        const path = window.location.pathname || ''
        const isPublicPage =
          path.startsWith('/login') ||
          path.startsWith('/customer') ||
          path.startsWith('/presensi') ||
          path.startsWith('/receipt')
        clearSession(activeScope)
        window.dispatchEvent(new CustomEvent('ymb:unauthorized', { detail: { scope: activeScope } }))
        if (!isPublicPage) {
          window.location.href = `/login?redirect=${encodeURIComponent(path)}`
        }
      }
      return ''
    }
    if (res.ok) {
      const data = await res.json()
      const val = data.csrf_token || data.token || ''
      cachedCSRFByScope[activeScope] = val
      return val
    }
  } catch (err) {
    console.warn('[API] Failed to get CSRF token:', err)
  }
  return ''
}

export function getSessionToken(scope?: AuthScope): string {
  const activeScope = resolveActiveAuthScope(scope)
  return getSessionSlot(activeScope)?.token || ''
}

export function getSavedUserRaw(scope?: AuthScope): string | null {
  const activeScope = resolveActiveAuthScope(scope)
  const slot = getSessionSlot(activeScope)
  return slot ? JSON.stringify(slot.user) : null
}

export function setSessionToken(token: string, scope?: AuthScope) {
  const activeScope = resolveActiveAuthScope(scope)
  const { tokenKey } = roleStorageKeys(activeScope)
  localStorage.setItem(tokenKey, token)
  cachedCSRFByScope[activeScope] = null
}

export function setSessionAuth(token: string, user: StoredAuthUser, explicitScope?: AuthScope) {
  const scope: AuthScope = explicitScope ?? (user.role === 'admin' ? 'admin' : 'kasir')
  const { tokenKey, userKey } = roleStorageKeys(scope)
  localStorage.setItem(tokenKey, token)
  localStorage.setItem(userKey, JSON.stringify(user))
  cleanupLegacySharedKeys()
  localStorage.removeItem('ymb_session_token')
  localStorage.removeItem('ymb_user')
  lastLoginScope = scope
  cachedCSRFByScope[scope] = null
}

export function updateStoredSessionUser(
  oldUsername: string,
  next: { username: string; displayName: string }
) {
  if (typeof window === 'undefined') return
  const scopes: AuthScope[] = ['admin', 'kasir']
  for (const scope of scopes) {
    const slot = getSessionSlot(scope)
    if (slot && slot.user.username === oldUsername) {
      const { userKey } = roleStorageKeys(scope)
      localStorage.setItem(
        userKey,
        JSON.stringify({
          ...slot.user,
          username: next.username,
          displayName: next.displayName,
        })
      )
    }
  }
}

export function clearSession(scope?: AuthScope) {
  const targetScope = resolveActiveAuthScope(scope)
  const { tokenKey, userKey } = roleStorageKeys(targetScope)
  localStorage.removeItem(tokenKey)
  localStorage.removeItem(userKey)
  if (typeof window !== 'undefined') {
    sessionStorage.removeItem(LEGACY_TAB_TOKEN_KEY)
    sessionStorage.removeItem(LEGACY_TAB_USER_KEY)
  }
  if (lastLoginScope === targetScope) {
    lastLoginScope = null
  }
  cachedCSRFByScope[targetScope] = null
}

function shouldSkipAutoLogout(endpoint: string): boolean {
  return (
    endpoint.startsWith('/api/login') ||
    endpoint.startsWith('/api/override/approve') ||
    endpoint.startsWith('/api/presensi') ||
    endpoint.startsWith('/api/change-password')
  )
}

export async function request<T>(
  endpoint: string,
  options: RequestInit = {},
  _retriedCSRF = false,
  explicitScope?: AuthScope
): Promise<T> {
  const activeScope = resolveActiveAuthScope(explicitScope)
  const token = getSessionToken(activeScope)
  const headers = new Headers(options.headers || {})
  const method = (options.method || 'GET').toUpperCase()

  headers.set('Content-Type', 'application/json')
  headers.set('Accept', 'application/json')

  if (token) {
    headers.set('Authorization', token)
  }

  // Include CSRF token for authenticated mutating requests (skip login/presensi)
  if (
    token &&
    ['POST', 'PUT', 'DELETE'].includes(method) &&
    !endpoint.startsWith('/api/login') &&
    !endpoint.startsWith('/api/presensi')
  ) {
    const csrf = await getCSRFToken(_retriedCSRF, activeScope)
    if (csrf) {
      headers.set('X-CSRF-Token', csrf)
    }
  }

  const response = await fetch(`${API_BASE}${endpoint}`, {
    ...options,
    headers,
  })

  if (!response.ok) {
    const errorBody = await response.json().catch(() => ({}))
    const errText = errorBody.message || errorBody.error || `HTTP ${response.status}: ${response.statusText}`

    // Retry once on stale/invalid CSRF token
    if (
      response.status === 403 &&
      !_retriedCSRF &&
      ['POST', 'PUT', 'DELETE'].includes(method) &&
      String(errText).toLowerCase().includes('csrf')
    ) {
      cachedCSRFByScope[activeScope] = null
      return request<T>(endpoint, options, true, activeScope)
    }

    // Auto-logout and redirect on expired/invalid session (401)
    if (response.status === 401 && !shouldSkipAutoLogout(endpoint) && typeof window !== 'undefined') {
      const path = window.location.pathname || ''
      const isPublicPage =
        path.startsWith('/login') ||
        path.startsWith('/customer') ||
        path.startsWith('/presensi') ||
        path.startsWith('/receipt')
      if (!isPublicPage && getSessionToken(activeScope)) {
        clearSession(activeScope)
        window.dispatchEvent(new CustomEvent('ymb:unauthorized', { detail: { scope: activeScope } }))
        window.location.href = `/login?redirect=${encodeURIComponent(path)}`
      }
    }

    throw new Error(errText)
  }

  return response.json()
}

// === Auth ===
export async function loginUser(username: string, password: string): Promise<{
  status: string
  username: string
  display_name: string
  role: 'admin' | 'cashier'
  token: string
  password_changed: number
}> {
  return request('/api/login', {
    method: 'POST',
    body: JSON.stringify({ username, password }),
  })
}

export async function logoutUser(scope?: AuthScope, explicitToken?: string): Promise<{ status: string }> {
  if (explicitToken) {
    try {
      const res = await fetch(`${API_BASE}/api/logout`, {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json',
          Authorization: explicitToken,
        },
      })
      if (res.ok) return res.json()
    } catch {
      // best-effort token revoke
    }
    return { status: 'ok' }
  }
  const targetScope = resolveActiveAuthScope(scope)
  try {
    return await request('/api/logout', { method: 'POST' }, false, targetScope)
  } finally {
    clearSession(targetScope)
  }
}

// === Products ===
export async function fetchProducts(admin = false, search = '', category = ''): Promise<Product[]> {
  const query = new URLSearchParams()
  if (admin) query.append('admin', '1')
  if (search) query.append('search', search)
  if (category && category !== 'Semua') query.append('category', category)
  const qs = query.toString() ? `?${query.toString()}` : ''
  return request<Product[]>(`/api/products${qs}`)
}

export async function fetchCategories(): Promise<Category[]> {
  return request<Category[]>('/api/categories')
}

export async function addProduct(p: Partial<Product>): Promise<{ status: string }> {
  return request('/api/products', {
    method: 'POST',
    body: JSON.stringify(p),
  })
}

export async function updateProduct(id: number, p: Partial<Product>): Promise<{ status: string }> {
  return request(`/api/products/${id}`, {
    method: 'PUT',
    body: JSON.stringify(p),
  })
}

export async function deleteProduct(id: number): Promise<{ status: string }> {
  return request(`/api/products/${id}`, {
    method: 'DELETE',
  })
}

export async function adjustStock(payload: {
  product_id: number
  quantity: number
  type: 'in' | 'out' | 'adjust'
  reason: string
  shift_id?: number
}): Promise<{ status: string; after: number; before?: number; new_stock?: number }> {
  return request('/api/stock-adjustment', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export async function fetchProductMovements(productId: number): Promise<InventoryMovement[]> {
  return request<InventoryMovement[]>(`/api/products/${productId}/movements`)
}

export async function fetchLowStockAlerts(): Promise<LowStockProduct[]> {
  return request<LowStockProduct[]>('/api/alerts/low-stock')
}

// === Checkout & Transactions ===
export async function submitCheckout(payload: CheckoutPayload): Promise<{ status: string; tx_id: string; change_amount: number }> {
  return request('/api/checkout', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export async function fetchTransactions(date?: string, limit = 100): Promise<Transaction[]> {
  const params = new URLSearchParams()
  if (date) params.append('date', date)
  if (limit) params.append('limit', limit.toString())
  const qs = params.toString() ? `?${params.toString()}` : ''
  return request<Transaction[]>(`/api/transactions${qs}`)
}

export async function voidTransaction(txId: string): Promise<{ status: string; message: string }> {
  return request(`/api/transactions/${txId}/void`, {
    method: 'POST',
  })
}

// === Holds ===
export async function fetchHolds(): Promise<HoldTransaction[]> {
  return request<HoldTransaction[]>('/api/hold')
}

export async function saveHold(itemsJson: string, customerName: string): Promise<{ status: string; hold_id: string }> {
  return request('/api/hold', {
    method: 'POST',
    body: JSON.stringify({ items: JSON.parse(itemsJson), customer_name: customerName }),
  })
}

export async function deleteHold(id: number): Promise<{ status: string }> {
  return request<{ status: string }>(`/api/holds/${id}`, {
    method: 'DELETE',
  })
}

// === Shifts ===
export async function fetchCurrentShift(): Promise<Shift | null> {
  try {
    return await request<Shift>('/api/shifts/current')
  } catch {
    return null
  }
}

export async function fetchActiveShifts(): Promise<Shift[]> {
  try {
    return await request<Shift[]>('/api/shifts/active')
  } catch {
    return []
  }
}

export async function fetchShifts(status?: string): Promise<Shift[]> {
  const qs = status ? `?status=${encodeURIComponent(status)}` : ''
  return request<Shift[]>(`/api/shifts${qs}`)
}

export async function openShift(shiftName: string, openingCash: number): Promise<Shift> {
  return request<Shift>('/api/shifts/open', {
    method: 'POST',
    body: JSON.stringify({ shift_name: shiftName, opening_cash: openingCash }),
  })
}

export interface CloseShiftResponse {
  status: string;
  shift_id: number;
  opening: number;
  cash_sales: number;
  qris_sales: number;
  total_sales: number;
  total_tx: number;
  expected: number;
  closing: number;
  discrepancy: number;
}

export async function closeShift(closingCash: number, actualCash: number, notes?: string): Promise<CloseShiftResponse> {
  return request<CloseShiftResponse>('/api/shifts/close', {
    method: 'POST',
    body: JSON.stringify({ closing_cash: actualCash, expected_cash: closingCash, actual_cash: actualCash, notes }),
  })
}

export interface DailyReportData {
  date: string;
  is_range: boolean;
  start_date?: string;
  end_date?: string;
  total_sales: number;
  total_tx: number;
  cash_sales: number;
  qris_sales: number;
  tf_sales: number;
  total_profit: number;
  total_discount: number;
  total_tax: number;
  total_infaq?: number;
  top_items: { name: string; qty: number; revenue: number }[];
  hourly: { hour: string; tx_count: number; sales: number }[];
  low_stock: { name: string; stock: number }[];
}

export async function fetchDailyReport(params?: {
  date?: string;
  start_date?: string;
  end_date?: string;
  month?: string;
}): Promise<DailyReportData> {
  const query = new URLSearchParams()
  if (params?.date) query.append('date', params.date)
  if (params?.start_date) query.append('start_date', params.start_date)
  if (params?.end_date) query.append('end_date', params.end_date)
  if (params?.month) query.append('month', params.month)
  const qs = query.toString() ? `?${query.toString()}` : ''
  return request<DailyReportData>(`/api/daily-report${qs}`)
}

export async function logCash(shiftId: number, type: 'in' | 'drop', amount: number, description: string): Promise<CashLog> {
  const endpoint = type === 'in' ? '/api/cash/in' : '/api/cash/drop'
  return request<CashLog>(endpoint, {
    method: 'POST',
    body: JSON.stringify({ shift_id: shiftId, amount, description }),
  })
}

export async function fetchCashLogs(shiftId?: number): Promise<CashLog[]> {
  const endpoint = shiftId && shiftId > 0 ? `/api/cash/log/${shiftId}` : '/api/cash/log'
  return request<CashLog[]>(endpoint)
}

// === Stock Opname ===
export async function fetchStockOpnameSessions(): Promise<StockOpnameSession[]> {
  return request<StockOpnameSession[]>('/api/stock-opname')
}

export async function createStockOpnameSession(payload: { opname_date: string; notes: string }): Promise<{ session_id: number; status: string }> {
  return request('/api/stock-opname', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export async function fetchStockOpnameSession(sessionId: number): Promise<StockOpnameDetail> {
  return request<StockOpnameDetail>(`/api/stock-opname/${sessionId}`)
}

export async function submitStockOpname(
  sessionId: number,
  items: { product_id: number; physical_qty: number }[]
): Promise<{ status: string; message: string }> {
  return request(`/api/stock-opname/submit/${sessionId}`, {
    method: 'POST',
    body: JSON.stringify({ items }),
  })
}

export async function applyStockOpname(sessionId: number): Promise<{ status: string; message: string }> {
  return request(`/api/stock-opname/apply/${sessionId}`, {
    method: 'POST',
  })
}

// === Members ===
export async function fetchMembers(search = ''): Promise<Member[]> {
  const qs = search ? `?search=${encodeURIComponent(search)}` : ''
  return request<Member[]>(`/api/members${qs}`)
}

export async function fetchMemberById(memberId: string): Promise<Member> {
  return request<Member>(`/api/members/${encodeURIComponent(memberId)}`)
}

export async function addMember(payload: { name: string; phone: string; email?: string }): Promise<{ status: string; member_id: string }> {
  return request('/api/members', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

// === User Management ===
export async function fetchUsers(): Promise<UserAccount[]> {
  return request<UserAccount[]>('/api/users')
}

export async function addCashier(payload: { username: string; display_name: string; pin: string }): Promise<{ status: string }> {
  return request('/api/users', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export async function updateUser(
  id: number,
  payload: { username: string; display_name: string }
): Promise<{
  status: string
  id: number
  old_username: string
  username: string
  display_name: string
  role: string
  message?: string
}> {
  return request(
    `/api/users/${id}`,
    {
      method: 'PUT',
      body: JSON.stringify(payload),
    },
    false,
    'admin'
  )
}

export async function toggleUserStatus(id: number): Promise<{ status: string; active: number }> {
  return request(`/api/users/${id}/toggle`, {
    method: 'POST',
  })
}

export async function resetUserPIN(id: number, pin: string): Promise<{ status: string }> {
  return request(`/api/users/${id}/reset-pin`, {
    method: 'POST',
    body: JSON.stringify({ pin }),
  })
}

// === Analytics & Stats ===
export async function fetchStats(): Promise<StatsData> {
  return request<StatsData>('/api/stats')
}

export async function fetchSalesTrend(): Promise<SalesTrendPoint[]> {
  return request<SalesTrendPoint[]>('/api/sales-trend')
}

export async function fetchPaymentBreakdown(): Promise<PaymentBreakdownItem[]> {
  return request<PaymentBreakdownItem[]>('/api/payment-breakdown')
}

// === System Settings & Sync ===
export async function fetchSettings(includeAds = false): Promise<Record<string, string>> {
  const qs = includeAds ? '?include_ads=1' : ''
  return request<Record<string, string>>(`/api/settings${qs}`)
}

export async function updateSettings(settings: Record<string, string>): Promise<{ status: string }> {
  return request('/api/settings', {
    method: 'POST',
    body: JSON.stringify(settings),
  })
}

export async function fetchSyncStatus(): Promise<{
  status: string
  pending_count: number
  last_sync: string
  cloud_connected: boolean
  is_online?: boolean
  is_syncing?: boolean
  last_error?: string
  consecutive_failures?: number
  next_retry_in_sec?: number
}> {
  return request('/api/sync/status')
}

export async function triggerSync(): Promise<{ status: string; message: string }> {
  return request('/api/sync/trigger', {
    method: 'POST',
  })
}

// === Presensi Kasir (Dynamic QR & Attendance) ===
export interface AttendanceRecord {
  id: number
  user_id?: number
  username: string
  cashier_name: string
  type: 'masuk' | 'pulang'
  date: string
  time: string
  notes?: string
  device_info?: string
  created_at: string
}

export interface PresensiQRTokenData {
  status: string
  token: string
  expires_in: number
  rotation_sec: number
  server_time: string
  public_url: string
}

export interface PresensiTodaySummary {
  status: string
  date: string
  total: number
  masuk: number
  pulang: number
  list: AttendanceRecord[]
}

export async function fetchPresensiQRToken(): Promise<PresensiQRTokenData> {
  return request<PresensiQRTokenData>('/api/presensi/qr-token')
}

export async function fetchPresensiToday(): Promise<PresensiTodaySummary> {
  return request<PresensiTodaySummary>('/api/presensi/today')
}

export async function recordPresensi(payload: {
  username: string
  pin: string
  type: 'masuk' | 'pulang'
  notes?: string
  device_info?: string
  token?: string
}): Promise<{
  status: string
  id: number
  message: string
  cashier_name: string
  username: string
  type: string
  date: string
  time: string
}> {
  return request('/api/presensi', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

export interface PresensiListResponse {
  status: string
  today_date: string
  total_today: number
  masuk_today: number
  pulang_today: number
  data: AttendanceRecord[]
}

export async function fetchPresensiList(params?: {
  date?: string
  type?: string
  username?: string
}): Promise<PresensiListResponse> {
  const query = new URLSearchParams()
  if (params?.date) query.append('date', params.date)
  if (params?.type) query.append('type', params.type)
  if (params?.username) query.append('username', params.username)
  const qs = query.toString() ? `?${query.toString()}` : ''
  return request<PresensiListResponse>(`/api/presensi${qs}`)
}

// === Stock & Inventory Monitoring ===
export async function fetchStockReport(): Promise<Product[]> {
  return request<Product[]>('/api/stock-report')
}

export interface RestockCandidate {
  product_id: number
  sku: string
  planogram?: string
  name: string
  stock: number
  category: string
  price: number
  cost: number
  margin_pct: number
}

export async function fetchRestockCandidates(threshold?: number): Promise<{
  threshold: number
  count: number
  candidates: RestockCandidate[]
}> {
  const qs = threshold ? `?threshold=${threshold}` : ''
  return request(`/api/ai/restock-candidates${qs}`)
}

// === E-Transaction (PPOB) ===
export interface ETransItemReport {
  id?: number
  tx_id: string
  product: string
  category: string
  target_number: string
  cashier: string
  customer_name: string
  qty: number
  nominal: number
  admin_fee: number
  total: number
  payment: string
  created_at: string
}

export interface ETransCategoryStat {
  count: number
  gmv: number
  fee: number
}

export interface ETransSummaryReport {
  total_tx: number
  total_gmv: number
  total_admin_fee: number
  total_nominal: number
  popular_category: string
  category_breakdown: Record<string, ETransCategoryStat>
  cashiers: string[]
  items: ETransItemReport[]
}

export async function fetchETransReport(params?: {
  category?: string
  cashier?: string
  q?: string
  month?: string
}): Promise<ETransSummaryReport> {
  const query = new URLSearchParams()
  if (params?.category) query.append('category', params.category)
  if (params?.cashier) query.append('cashier', params.cashier)
  if (params?.q) query.append('q', params.q)
  if (params?.month) query.append('month', params.month)
  const qs = query.toString() ? `?${query.toString()}` : ''
  return request<ETransSummaryReport>(`/api/reports/etrans${qs}`)
}

// === Database Backup & Restore ===
export async function downloadBackup(): Promise<Blob> {
  const token = getSessionToken()
  const headers: Record<string, string> = {}
  if (token) headers['Authorization'] = `Bearer ${token}`
  const res = await fetch(`${API_BASE}/api/backup`, { headers })
  if (!res.ok) throw new Error('Gagal mengunduh file backup SQLite')
  return res.blob()
}

export async function uploadRestore(file: File): Promise<{ status: string; message: string }> {
  const token = getSessionToken()
  const csrf = await getCSRFToken()
  const headers: Record<string, string> = {}
  if (token) headers['Authorization'] = token
  if (csrf) headers['X-CSRF-Token'] = csrf
  const formData = new FormData()
  formData.append('file', file)
  const res = await fetch(`${API_BASE}/api/restore`, {
    method: 'POST',
    headers,
    body: formData,
  })
  if (!res.ok) {
    const err = await res.json().catch(() => ({}))
    throw new Error(err.message || err.error || 'Gagal merestore database')
  }
  return res.json()
}

// === Receipt Detail ===
export interface ReceiptItem {
  name: string
  qty: number
  price: number
  discount: number
  subtotal: number
}

export interface ReceiptDetail {
  store_name: string
  address: string
  store_phone?: string
  logo_url?: string
  tx_id: string
  date: string
  cashier: string
  customer_name?: string
  items: ReceiptItem[]
  subtotal: number
  discount: number
  tax: number
  total: number
  payment: string
  amount_paid: number
  change: number
  footer: string
}

export async function fetchReceiptDetail(txId: string): Promise<ReceiptDetail> {
  return request<ReceiptDetail>(`/api/receipt/${txId}`)
}

// === Change Admin Password ===
export async function changePassword(
  payload: {
    username: string
    old_password: string
    new_password: string
  },
  scope?: AuthScope
): Promise<{ status: string; message?: string }> {
  return request(
    '/api/change-password',
    {
      method: 'POST',
      body: JSON.stringify(payload),
    },
    false,
    scope
  )
}

// === Member Transactions History ===
export interface MemberTransaction {
  tx_id: string
  total: number
  discount: number
  tax: number
  grand_total: number
  payment: string
  created_at: string
}

export async function fetchMemberTransactions(memberId: string): Promise<MemberTransaction[]> {
  return request<MemberTransaction[]>(`/api/members/${memberId}/transactions`)
}

// === Desktop App Self-Update ===
export interface AppUpdateInfo {
  current_version: string
  latest_version: string
  latest_tag?: string
  update_available: boolean
  can_self_update: boolean
  reason?: string
  download_url?: string
  size?: number
  sha256?: string
  published_at?: string
  notes?: string
  platform: string
  pending_sync: number
}

export async function checkAppUpdate(): Promise<AppUpdateInfo> {
  return request<AppUpdateInfo>('/api/system/update-check')
}

export async function applyAppUpdate(): Promise<{ status: string; message: string }> {
  return request<{ status: string; message: string }>('/api/system/update-apply', {
    method: 'POST',
  })
}

export interface AppUpdateProgress {
  in_progress: boolean
  stage: 'idle' | 'downloading' | 'verifying' | 'restarting' | string
  downloaded_bytes: number
  total_bytes: number
  percent: number
  attempt: number
  max_attempts: number
}

export async function fetchAppUpdateProgress(): Promise<AppUpdateProgress> {
  return request<AppUpdateProgress>('/api/system/update-progress')
}

// === Online Orders (Mobile App Integration) ===
export interface OnlineOrderItem {
  product_id: number
  product_name: string
  price: number
  qty: number
  subtotal: number
  shopper_note?: string
}

export interface OnlineOrder {
  id: number
  order_no: string
  member_id: string
  customer_name: string
  customer_phone: string
  fulfillment_type: 'delivery' | 'pickup'
  address_text: string
  delivery_lat?: number
  delivery_lng?: number
  status:
    | 'pending_payment'
    | 'awaiting_verification'
    | 'paid'
    | 'processing'
    | 'ready'
    | 'delivering'
    | 'completed'
    | 'cancelled'
  items_subtotal: number
  delivery_fee: number
  discount_amount: number
  infaq_amount: number
  total_amount: number
  payment_method: string
  payment_status: string
  shopper_notes?: string
  driver_name?: string
  driver_phone?: string
  eta_minutes?: number
  expires_at?: string
  created_at: string
  items?: OnlineOrderItem[]
}

export async function fetchOnlineOrders(): Promise<OnlineOrder[]> {
  const data = await request<OnlineOrder[] | null>('/api/mobile/orders')
  return Array.isArray(data) ? data : []
}

export async function confirmOnlineOrderPayment(
  orderNo: string
): Promise<{ success: boolean; status: string; message: string }> {
  return request<{ success: boolean; status: string; message: string }>(
    '/api/admin/online-orders/confirm-payment',
    {
      method: 'POST',
      body: JSON.stringify({ order_no: orderNo }),
    }
  )
}

export async function updateOnlineOrderStatus(
  orderNo: string,
  status: string
): Promise<{ success: boolean; status: string; message: string }> {
  return request<{ success: boolean; status: string; message: string }>(
    '/api/mobile/orders/status',
    {
      method: 'POST',
      body: JSON.stringify({ order_no: orderNo, status }),
    }
  )
}

export async function cancelOnlineOrder(
  orderNo: string
): Promise<{ success: boolean; status: string; message: string }> {
  return request<{ success: boolean; status: string; message: string }>(
    '/api/mobile/orders/cancel',
    {
      method: 'POST',
      body: JSON.stringify({ order_no: orderNo }),
    }
  )
}

// === Price Override Approval ===
export async function approvePriceOverride(payload: {
  manager_username: string
  manager_password: string
  product_id: number
  original_price: number
  override_price: number
  reason: string
}): Promise<{
  status: string
  override_token: string
  manager_username: string
  manager_name: string
  original_price: number
  override_price: number
  reason: string
}> {
  return request('/api/override/approve', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}

// === Member Edit & Delete ===
export async function updateMember(
  id: number | string,
  payload: { name: string; phone: string; email?: string; tier?: string }
): Promise<{ status: string; message: string }> {
  return request(`/api/members/${encodeURIComponent(String(id))}`, {
    method: 'PUT',
    body: JSON.stringify(payload),
  })
}

export async function deleteMember(id: number | string): Promise<{ status: string; message: string }> {
  return request(`/api/members/${encodeURIComponent(String(id))}`, {
    method: 'DELETE',
  })
}

// === Admin Force-Close Shift ===
export async function forceCloseShift(
  shiftId: number,
  closingCash?: number,
  notes?: string
): Promise<CloseShiftResponse> {
  return request<CloseShiftResponse>(`/api/shifts/${shiftId}`, {
    method: 'POST',
    body: JSON.stringify({ closing_cash: closingCash, notes: notes || 'Ditutup paksa oleh Admin' }),
  })
}

// === Server-Side CSV Exports (UTF-8 BOM) ===
async function downloadAuthCSV(endpoint: string, filename: string): Promise<void> {
  const token = getSessionToken()
  const headers: Record<string, string> = {}
  if (token) headers['Authorization'] = `Bearer ${token}`
  const res = await fetch(`${API_BASE}${endpoint}`, { headers })
  if (!res.ok) {
    const err = await res.json().catch(() => ({}))
    throw new Error(err.message || err.error || 'Gagal mengunduh CSV')
  }
  const blob = await res.blob()
  const url = window.URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = filename
  document.body.appendChild(a)
  a.click()
  window.URL.revokeObjectURL(url)
  document.body.removeChild(a)
}

export async function downloadShiftsCSV(): Promise<void> {
  const stamp = new Date().toISOString().slice(0, 10)
  return downloadAuthCSV('/api/reports/shifts/export-csv', `laporan_shift_${stamp}.csv`)
}

export async function downloadInventoryCSV(): Promise<void> {
  const stamp = new Date().toISOString().slice(0, 10)
  return downloadAuthCSV('/api/reports/inventory/export-csv', `laporan_inventaris_${stamp}.csv`)
}

// === Direct ESC/POS Thermal Printer APIs ===
export interface WindowsPrinterList {
  supported: boolean
  printers: string[]
  default_printer: string
  selected_printer: string
}

export async function fetchWindowsPrinters(): Promise<WindowsPrinterList> {
  return request<WindowsPrinterList>('/api/printer/list')
}

export async function printReceiptDirect(
  txId: string,
  printerName?: string,
  openDrawer?: boolean
): Promise<{ status: string; printer: string; bytes: number; drawer_opened?: boolean }> {
  const body: Record<string, unknown> = {
    tx_id: txId,
    printer_name: printerName || '',
  }
  if (typeof openDrawer === 'boolean') {
    body.open_drawer = openDrawer
  }
  return request('/api/printer/print-receipt', {
    method: 'POST',
    body: JSON.stringify(body),
  })
}

export async function openCashDrawerDirect(
  printerName?: string
): Promise<{ status: string; printer: string }> {
  return request('/api/printer/open-drawer', {
    method: 'POST',
    body: JSON.stringify({
      printer_name: printerName || '',
    }),
  })
}

export async function testThermalPrinter(payload: {
  printer_name: string
  receipt_logo_data?: string
}): Promise<{ status: string; printer: string; bytes: number }> {
  return request('/api/printer/test', {
    method: 'POST',
    body: JSON.stringify(payload),
  })
}
