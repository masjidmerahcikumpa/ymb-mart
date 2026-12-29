import { Category, Product } from '@/types/product';

// Configurable API URL. Defaults to live cloud backend, fallback to localhost.
export const API_BASE_URL =
  process.env.EXPO_PUBLIC_API_URL || 'https://ymb-mart.vercel.app';

let mobileAuthToken: string | null = null;
const orderTokens: Record<string, string> = {};

export function setMobileAuthToken(token: string | null) {
  mobileAuthToken = token && token.trim() ? token.trim() : null;
}

export function getMobileAuthToken(): string | null {
  return mobileAuthToken;
}

export function getOrderToken(orderNo: string): string | undefined {
  return orderTokens[orderNo];
}

const REQUEST_TIMEOUT_MS = 20000;

interface BackendProductRaw {
  id: number;
  sku: string;
  planogram?: string;
  name: string;
  description?: string;
  price: number;
  cost?: number;
  category: string;
  stock: number;
  reserved_stock?: number;
  online_stock?: number;
  min_stock?: number;
  unit: string;
  barcode: string;
  promo_price?: number;
  promo_active?: number;
  tax_rate?: number;
  active?: number;
  image_url?: string;
}

interface BackendCategoryRaw {
  id: number;
  name: string;
  icon: string;
}

function resolveProductImageUrl(rawUrl?: string): string {
  const trimmed = typeof rawUrl === 'string' ? rawUrl.trim() : '';
  if (!trimmed) return '';
  if (trimmed.startsWith('http://') || trimmed.startsWith('https://') || trimmed.startsWith('data:')) {
    return trimmed;
  }
  if (trimmed.startsWith('/')) {
    return `${API_BASE_URL.replace(/\/+$/, '')}${trimmed}`;
  }
  return trimmed;
}

function mapBackendProductToFrontend(raw: BackendProductRaw): Product {
  const promoActive = raw.promo_active === 1;
  const promoPrice = promoActive && raw.promo_price && raw.promo_price > 0 ? raw.promo_price : undefined;
  let discountPercent: number | undefined;

  if (promoPrice && raw.price > 0 && promoPrice < raw.price) {
    discountPercent = Math.round(((raw.price - promoPrice) / raw.price) * 100);
  }

  // Differentiate physical stock vs online display stock to prevent race condition
  const reservedStock = raw.reserved_stock || 0;
  const minStock = raw.min_stock || 0;
  const onlineStock = raw.online_stock !== undefined
    ? raw.online_stock
    : Math.max(0, raw.stock - reservedStock - minStock);

  return {
    id: raw.id,
    sku: raw.sku,
    planogram: raw.planogram || '',
    name: raw.name,
    description: raw.description || `${raw.name} tersedia di BMart.`,
    price: raw.price,
    promoPrice,
    promoActive,
    discountPercent,
    category: raw.category || 'Umum',
    stock: onlineStock,
    physicalStock: raw.stock,
    reservedStock,
    onlineStock,
    unit: raw.unit || 'pcs',
    barcode: raw.barcode || '',
    imageUrl: resolveProductImageUrl(raw.image_url),
    isHalal: true,
    isBestSeller: onlineStock > 5,
  };
}

async function parseJsonSafe(res: Response): Promise<any> {
  const raw = await res.text();
  if (!raw || !raw.trim()) {
    return res.ok ? {} : { error: `HTTP ${res.status}` };
  }
  try {
    return JSON.parse(raw);
  } catch {
    return { error: raw.trim().slice(0, 200) || `HTTP ${res.status}` };
  }
}

async function fetchWithTimeout(
  url: string,
  timeoutMs = REQUEST_TIMEOUT_MS,
  init?: RequestInit
): Promise<Response> {
  const controller = new AbortController();
  const id = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const authHeaders: Record<string, string> = {};
    if (mobileAuthToken) {
      authHeaders.Authorization = `Bearer ${mobileAuthToken}`;
    }
    const response = await fetch(url, {
      ...init,
      signal: controller.signal,
      headers: {
        Accept: 'application/json',
        ...authHeaders,
        ...(init?.headers || {}),
      },
    });
    return response;
  } finally {
    clearTimeout(id);
  }
}

export async function fetchCategoriesWithStatus(): Promise<{ ok: boolean; items: Category[] }> {
  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      const res = await fetchWithTimeout(`${API_BASE_URL}/api/categories`);
      if (!res.ok) {
        throw new Error(`HTTP ${res.status}: Failed to fetch categories`);
      }
      const data: BackendCategoryRaw[] = await res.json();
      if (Array.isArray(data)) {
        return {
          ok: true,
          items: data.map((cat) => ({
            id: cat.name.toLowerCase(),
            name: cat.name,
            icon: cat.icon || '📦',
          })),
        };
      }
      return { ok: true, items: [] };
    } catch (error) {
      if (attempt === 0) continue;
      console.warn('[API] fetchCategories error:', error);
      return { ok: false, items: [] };
    }
  }
  return { ok: false, items: [] };
}

export async function fetchCategories(): Promise<Category[]> {
  const res = await fetchCategoriesWithStatus();
  return res.items;
}

export async function fetchProductsWithStatus(options?: {
  category?: string;
  search?: string;
}): Promise<{ ok: boolean; items: Product[] }> {
  const params = new URLSearchParams();
  if (options?.category && options.category !== 'Semua' && options.category !== 'all') {
    params.append('category', options.category);
  }
  if (options?.search) {
    params.append('search', options.search);
  }
  const query = params.toString() ? `?${params.toString()}` : '';

  for (let attempt = 0; attempt < 2; attempt++) {
    try {
      const res = await fetchWithTimeout(`${API_BASE_URL}/api/products${query}`);
      if (!res.ok) {
        throw new Error(`HTTP ${res.status}: Failed to fetch products`);
      }
      const data: BackendProductRaw[] = await res.json();
      if (Array.isArray(data)) {
        return {
          ok: true,
          items: data.map(mapBackendProductToFrontend),
        };
      }
      return { ok: true, items: [] };
    } catch (error) {
      if (attempt === 0) continue;
      console.warn('[API] fetchProducts error:', error);
      return { ok: false, items: [] };
    }
  }
  return { ok: false, items: [] };
}

export async function fetchProducts(options?: {
  category?: string;
  search?: string;
}): Promise<Product[]> {
  const res = await fetchProductsWithStatus(options);
  return res.items;
}

export async function fetchProductById(id: number): Promise<Product | null> {
  try {
    const all = await fetchProducts();
    return all.find((p) => p.id === id) || null;
  } catch (error) {
    console.warn('[API] fetchProductById error:', error);
    return null;
  }
}

// ==========================================
// Mobile Order & Stock Reservation APIs
// ==========================================

export interface CreateOrderItemPayload {
  product_id: number;
  qty: number;
  shopper_note?: string;
}

export interface CreateOrderPayload {
  member_id?: string;
  customer_name: string;
  customer_phone: string;
  fulfillment_type: 'delivery' | 'pickup';
  address_text: string;
  delivery_lat?: number;
  delivery_lng?: number;
  infaq_amount?: number;
  voucher_discount?: number;
  delivery_fee?: number;
  payment_method?: 'qris' | 'va' | 'cod';
  shopper_notes?: string;
  push_token?: string;
  items: CreateOrderItemPayload[];
}

export interface CreateOrderResponse {
  success: boolean;
  order_no?: string;
  order_id?: number;
  order_token?: string;
  total_amount?: number;
  distance_km?: number;
  max_delivery_km?: number;
  expires_at?: string;
  message?: string;
  error?: string;
  code?: string;
  out_of_stock_item?: string;
  available_online?: number;
}

export interface PayOrderResponse {
  success: boolean;
  order_no?: string;
  status?: string;
  message?: string;
  error?: string;
}

export async function createMobileOrder(payload: CreateOrderPayload): Promise<CreateOrderResponse> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/orders`, 10000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify(payload),
    });

    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return {
        success: false,
        error: data.error || data.message || `HTTP error ${res.status}`,
        code: data.code,
        distance_km: data.distance_km,
        max_delivery_km: data.max_delivery_km,
        out_of_stock_item: data.out_of_stock_item,
        available_online: data.available_online,
      };
    }
    if (data?.order_no && data?.order_token) {
      orderTokens[data.order_no] = data.order_token;
    }
    return data;
  } catch (err: any) {
    console.warn('[API] createMobileOrder failed:', err);
    return {
      success: false,
      error: err.message || 'Gagal terhubung ke server',
    };
  }
}

export async function cancelMobileOrder(orderNo: string): Promise<{ success: boolean; message?: string; error?: string }> {
  try {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Accept: 'application/json',
    };
    if (orderTokens[orderNo]) {
      headers['X-Order-Token'] = orderTokens[orderNo];
    }
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/orders/cancel`, 10000, {
      method: 'POST',
      headers,
      body: JSON.stringify({ order_no: orderNo }),
    });
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return { success: false, error: data.error || data.message || `HTTP ${res.status}` };
    }
    return data;
  } catch (err: any) {
    return { success: false, error: err.message || 'Gagal batalkan pesanan' };
  }
}

export interface BackendAddressPayload {
  id?: number;
  member_id?: string;
  phone: string;
  label: string;
  recipient_name: string;
  address_line: string;
  benchmark_note?: string;
  latitude?: number;
  longitude?: number;
  is_primary?: boolean;
}

export async function fetchCustomerAddresses(phone: string, memberId?: string): Promise<any[]> {
  try {
    const params = new URLSearchParams();
    if (phone) params.append('phone', phone);
    if (memberId) params.append('member_id', memberId);
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/addresses?${params.toString()}`);
    if (!res.ok) return [];
    const data = await res.json();
    return Array.isArray(data) ? data : [];
  } catch (e) {
    console.warn('[API] fetchCustomerAddresses error:', e);
    return [];
  }
}

export async function saveCustomerAddress(payload: BackendAddressPayload): Promise<{ success: boolean; id?: string; message?: string; error?: string }> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/addresses`, 10000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify(payload),
    });
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return { success: false, error: data.error || data.message || `HTTP ${res.status}` };
    }
    return data;
  } catch (e: any) {
    console.warn('[API] saveCustomerAddress error:', e);
    return { success: false, error: e.message || 'Gagal menyimpan alamat' };
  }
}

export async function deleteCustomerAddress(id: string | number): Promise<{ success: boolean; message?: string; error?: string }> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/addresses?id=${encodeURIComponent(id)}`, 10000, {
      method: 'DELETE',
      headers: { Accept: 'application/json' },
    });
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return { success: false, error: data.error || data.message || `HTTP ${res.status}` };
    }
    return data;
  } catch (e: any) {
    console.warn('[API] deleteCustomerAddress error:', e);
    return { success: false, error: e.message || 'Gagal menghapus alamat' };
  }
}

export interface BackendOrderItem {
  product_id: number;
  product_name: string;
  price: number;
  qty: number;
  subtotal: number;
  shopper_note?: string;
}

export interface BackendOrder {
  id: number;
  order_no: string;
  member_id: string;
  customer_name: string;
  customer_phone: string;
  fulfillment_type: 'delivery' | 'pickup';
  address_text: string;
  delivery_lat?: number;
  delivery_lng?: number;
  status:
    | 'pending_payment'
    | 'awaiting_verification'
    | 'paid'
    | 'processing'
    | 'ready'
    | 'delivering'
    | 'completed'
    | 'cancelled';
  items_subtotal: number;
  delivery_fee: number;
  discount_amount: number;
  infaq_amount: number;
  total_amount: number;
  payment_method: string;
  payment_status: string;
  shopper_notes?: string;
  driver_name?: string;
  driver_phone?: string;
  eta_minutes?: number;
  expires_at?: string;
  created_at: string;
  items: BackendOrderItem[];
}

export async function fetchOrderDetails(orderNo: string): Promise<BackendOrder | null> {
  try {
    const headers: Record<string, string> = {};
    if (orderTokens[orderNo]) {
      headers['X-Order-Token'] = orderTokens[orderNo];
    }
    const res = await fetchWithTimeout(
      `${API_BASE_URL}/api/mobile/orders?order_no=${encodeURIComponent(orderNo)}`,
      8000,
      { headers }
    );
    if (!res.ok) return null;
    const data: BackendOrder[] = await res.json();
    return data && data.length > 0 ? data[0] : null;
  } catch (err) {
    console.warn('[API] fetchOrderDetails failed:', err);
    return null;
  }
}

export async function fetchOrdersHistory(params: { phone?: string; member_id?: string }): Promise<BackendOrder[]> {
  try {
    let url = `${API_BASE_URL}/api/mobile/orders`;
    const query = new URLSearchParams();
    if (params.phone) query.append('phone', params.phone);
    if (params.member_id) query.append('member_id', params.member_id);
    const qs = query.toString();
    if (qs) url += `?${qs}`;

    const res = await fetchWithTimeout(url, 8000);
    if (!res.ok) return [];
    return await res.json();
  } catch (err) {
    console.warn('[API] fetchOrdersHistory failed:', err);
    return [];
  }
}

export async function registerPushToken(
  customerPhone: string,
  pushToken: string,
  deviceName?: string
): Promise<{ success: boolean; error?: string }> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/push-token`, 8000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify({
        customer_phone: customerPhone,
        push_token: pushToken,
        device_name: deviceName || 'Mobile App',
      }),
    });
    const data = await parseJsonSafe(res);
    return { success: res.ok, error: data.error };
  } catch (err: any) {
    return { success: false, error: err.message || 'Network error' };
  }
}

export async function fetchStoreDeliveryConfig(): Promise<{
  storeLat: number;
  storeLng: number;
  maxDeliveryKm: number;
  qrisImageData: string;
  qrisMerchantName: string;
  storePhone: string;
  courierName: string;
  courierPhone: string;
  courierVehicle: string;
}> {
  const fallback = {
    storeLat: -6.4042,
    storeLng: 106.8415,
    maxDeliveryKm: 2,
    qrisImageData: '',
    qrisMerchantName: 'BMart (ShopeePay QRIS)',
    storePhone: '',
    courierName: 'Kurir BMart',
    courierPhone: '',
    courierVehicle: '',
  };
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/settings`, 6000);
    if (!res.ok) return fallback;
    const data = await parseJsonSafe(res);
    const lat = parseFloat(data?.store_lat);
    const lng = parseFloat(data?.store_lng);
    const maxKm = parseFloat(data?.max_delivery_km);
    return {
      storeLat: Number.isFinite(lat) && lat !== 0 ? lat : fallback.storeLat,
      storeLng: Number.isFinite(lng) && lng !== 0 ? lng : fallback.storeLng,
      maxDeliveryKm: Number.isFinite(maxKm) && maxKm > 0 ? maxKm : fallback.maxDeliveryKm,
      qrisImageData: typeof data?.qris_image_data === 'string' ? data.qris_image_data : '',
      qrisMerchantName:
        typeof data?.qris_merchant_name === 'string' && data.qris_merchant_name.trim()
          ? data.qris_merchant_name.trim()
          : fallback.qrisMerchantName,
      storePhone: typeof data?.store_phone === 'string' ? data.store_phone.trim() : '',
      courierName:
        typeof data?.courier_name === 'string' && data.courier_name.trim()
          ? data.courier_name.trim()
          : fallback.courierName,
      courierPhone:
        typeof data?.courier_phone === 'string' && data.courier_phone.trim()
          ? data.courier_phone.trim()
          : typeof data?.store_phone === 'string'
          ? data.store_phone.trim()
          : '',
      courierVehicle:
        typeof data?.courier_vehicle === 'string' ? data.courier_vehicle.trim() : '',
    };
  } catch (err) {
    console.warn('[API] fetchStoreDeliveryConfig fallback:', err);
    return fallback;
  }
}

export async function confirmMobileOrderTransfer(
  orderNo: string
): Promise<{ success: boolean; status?: string; message?: string; error?: string }> {
  try {
    const headers: Record<string, string> = {
      'Content-Type': 'application/json',
      Accept: 'application/json',
    };
    if (orderTokens[orderNo]) {
      headers['X-Order-Token'] = orderTokens[orderNo];
    }
    const res = await fetchWithTimeout(
      `${API_BASE_URL}/api/mobile/orders/confirm-transfer`,
      10000,
      {
        method: 'POST',
        headers,
        body: JSON.stringify({ order_no: orderNo }),
      }
    );
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return { success: false, error: data.error || data.message || `HTTP error ${res.status}` };
    }
    return data;
  } catch (err: any) {
    return { success: false, error: err?.message || 'Gagal mengirim konfirmasi pembayaran' };
  }
}

// ==========================================
// Mobile Member Auth APIs (Real Backend)
// ==========================================

export interface MobileMemberDTO {
  member_id: string;
  name: string;
  phone: string;
  email?: string;
  points: number;
  tier: 'REGULER' | 'SILVER' | 'VIP GOLD' | 'PLATINUM';
  joined_date?: string;
}

export interface MobileAuthResponse {
  success: boolean;
  message?: string;
  error?: string;
  code?: string;
  token?: string;
  member?: MobileMemberDTO;
  httpStatus?: number;
}

export async function registerMobileMember(payload: {
  name: string;
  phone: string;
  pin: string;
  email?: string;
  member_id?: string;
}): Promise<MobileAuthResponse> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/auth/register`, 20000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify(payload),
    });
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return {
        success: false,
        error: data.error || `Gagal mendaftar (${res.status})`,
        code: data.code,
      };
    }
    return data;
  } catch (err: any) {
    return {
      success: false,
      error:
        err?.name === 'AbortError'
          ? 'Koneksi ke server melebihi batas waktu. Silakan coba lagi.'
          : err?.message || 'Gagal terhubung ke server. Periksa koneksi internet Anda.',
    };
  }
}

export async function loginMobileMember(
  phone: string,
  pin: string
): Promise<MobileAuthResponse> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/auth/login`, 20000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify({ phone, pin }),
    });
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return {
        success: false,
        error: data.error || `Gagal masuk (${res.status})`,
        code: data.code,
      };
    }
    return data;
  } catch (err: any) {
    return {
      success: false,
      error:
        err?.name === 'AbortError'
          ? 'Koneksi ke server melebihi batas waktu. Silakan coba tekan Masuk sekali lagi.'
          : err?.message || 'Gagal terhubung ke server. Periksa koneksi internet Anda.',
    };
  }
}

export async function fetchMobileMemberProfile(
  memberId?: string,
  phone?: string
): Promise<MobileAuthResponse> {
  try {
    const params = new URLSearchParams();
    if (memberId) params.append('member_id', memberId);
    if (phone) params.append('phone', phone);
    const res = await fetchWithTimeout(
      `${API_BASE_URL}/api/mobile/auth/profile?${params.toString()}`,
      15000
    );
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return { success: false, error: data.error || `HTTP ${res.status}`, httpStatus: res.status };
    }
    return data;
  } catch (err: any) {
    return { success: false, error: err?.message || 'Network error' };
  }
}

export async function updateMobileProfile(payload: {
  name: string;
  email?: string;
}): Promise<MobileAuthResponse> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/auth/profile`, 15000, {
      method: 'PUT',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify(payload),
    });
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return { success: false, error: data.error || `HTTP ${res.status}` };
    }
    return data;
  } catch (err: any) {
    return { success: false, error: err?.message || 'Network error' };
  }
}

export async function changeMobilePin(payload: {
  old_pin: string;
  new_pin: string;
}): Promise<{ success: boolean; message?: string; error?: string }> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/auth/change-pin`, 15000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify(payload),
    });
    const data = await parseJsonSafe(res);
    if (!res.ok) {
      return { success: false, error: data.error || `HTTP ${res.status}` };
    }
    return data;
  } catch (err: any) {
    return { success: false, error: err?.message || 'Network error' };
  }
}


