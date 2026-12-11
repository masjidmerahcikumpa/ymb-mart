import { Category, Product } from '@/types/product';
import { MOCK_CATEGORIES, MOCK_PRODUCTS } from '@/constants/mockData';

// Configurable API URL. Defaults to live cloud backend, fallback to localhost.
export const API_BASE_URL =
  process.env.EXPO_PUBLIC_API_URL || 'https://ymb-mart.vercel.app';

export const PAYMENT_CLIENT_SECRET =
  process.env.EXPO_PUBLIC_PAYMENT_SECRET || 'ymb-mart-secret-webhook-key-2026';

const REQUEST_TIMEOUT_MS = 8000;

interface BackendProductRaw {
  id: number;
  sku: string;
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
}

interface BackendCategoryRaw {
  id: number;
  name: string;
  icon: string;
}

// Curated grocery images mapping by category / keyword for visual excellence
function resolveProductImage(name: string, category: string): string {
  const n = name.toLowerCase();
  const c = category.toLowerCase();

  if (n.includes('le mineral') || n.includes('mineral') || n.includes('aqua') || n.includes('air')) {
    return 'https://images.unsplash.com/photo-1548839140-29a749e1bc4e?w=500&q=80';
  }
  if (n.includes('beras') || c.includes('sembako')) {
    return 'https://images.unsplash.com/photo-1586201375761-83865001e31c?w=500&q=80';
  }
  if (n.includes('minyak') || n.includes('goreng')) {
    return 'https://images.unsplash.com/photo-1474979266404-7eaacbcd87c5?w=500&q=80';
  }
  if (n.includes('telur')) {
    return 'https://images.unsplash.com/photo-1582722872445-44dc5f7e3c8f?w=500&q=80';
  }
  if (n.includes('ayam') || c.includes('daging')) {
    return 'https://images.unsplash.com/photo-1587593810167-a84920ea0781?w=500&q=80';
  }
  if (n.includes('susu') || c.includes('susu')) {
    return 'https://images.unsplash.com/photo-1550583724-b2692b85b150?w=500&q=80';
  }
  if (n.includes('mie') || n.includes('indomie')) {
    return 'https://images.unsplash.com/photo-1612927601601-6638404737ce?w=500&q=80';
  }
  if (c.includes('snack') || c.includes('camilan')) {
    return 'https://images.unsplash.com/photo-1621996346565-e3d5d6281729?w=500&q=80';
  }
  if (c.includes('minuman')) {
    return 'https://images.unsplash.com/photo-1513558161293-cdaf765ed2fd?w=500&q=80';
  }
  return 'https://images.unsplash.com/photo-1542838132-92c53300491e?w=500&q=80';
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
    name: raw.name,
    description: raw.description || `${raw.name} kualitas terbaik tersedia di Baiturrahman Mart.`,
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
    imageUrl: resolveProductImage(raw.name, raw.category),
    isHalal: true,
    isBestSeller: onlineStock > 5,
  };
}

async function fetchWithTimeout(
  url: string,
  timeoutMs = REQUEST_TIMEOUT_MS,
  init?: RequestInit
): Promise<Response> {
  const controller = new AbortController();
  const id = setTimeout(() => controller.abort(), timeoutMs);
  try {
    const response = await fetch(url, {
      ...init,
      signal: controller.signal,
      headers: {
        Accept: 'application/json',
        ...(init?.headers || {}),
      },
    });
    return response;
  } finally {
    clearTimeout(id);
  }
}

export async function fetchCategories(): Promise<Category[]> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/categories`);
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}: Failed to fetch categories`);
    }
    const data: BackendCategoryRaw[] = await res.json();
    if (Array.isArray(data) && data.length > 0) {
      return data.map((cat) => ({
        id: cat.name.toLowerCase(),
        name: cat.name,
        icon: cat.icon || '📦',
      }));
    }
    return MOCK_CATEGORIES;
  } catch (error) {
    console.warn('[API] fetchCategories fallback to mock:', error);
    return MOCK_CATEGORIES;
  }
}

export async function fetchProducts(options?: {
  category?: string;
  search?: string;
}): Promise<Product[]> {
  try {
    const params = new URLSearchParams();
    if (options?.category && options.category !== 'Semua' && options.category !== 'all') {
      params.append('category', options.category);
    }
    if (options?.search) {
      params.append('search', options.search);
    }

    const query = params.toString() ? `?${params.toString()}` : '';
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/products${query}`);
    if (!res.ok) {
      throw new Error(`HTTP ${res.status}: Failed to fetch products`);
    }
    const data: BackendProductRaw[] = await res.json();
    if (Array.isArray(data) && data.length > 0) {
      const backendProducts = data.map(mapBackendProductToFrontend);
      const existingIds = new Set(backendProducts.map((p) => p.id));
      const remainingMocks = MOCK_PRODUCTS.filter((p) => !existingIds.has(p.id));
      return [...backendProducts, ...remainingMocks];
    }
    return MOCK_PRODUCTS;
  } catch (error) {
    console.warn('[API] fetchProducts fallback to mock:', error);
    return MOCK_PRODUCTS;
  }
}

export async function fetchProductById(id: number): Promise<Product | null> {
  try {
    const all = await fetchProducts();
    const found = all.find((p) => p.id === id);
    if (found) return found;

    const mockFound = MOCK_PRODUCTS.find((p) => p.id === id);
    return mockFound || null;
  } catch (error) {
    console.warn('[API] fetchProductById fallback to mock:', error);
    return MOCK_PRODUCTS.find((p) => p.id === id) || null;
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
  total_amount?: number;
  distance_km?: number;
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

    const data = await res.json();
    if (!res.ok) {
      return {
        success: false,
        error: data.error || `HTTP error ${res.status}`,
        code: data.code,
        distance_km: data.distance_km,
        out_of_stock_item: data.out_of_stock_item,
        available_online: data.available_online,
      };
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

export async function payMobileOrder(orderNo: string): Promise<PayOrderResponse> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/orders/pay`, 10000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
        'X-Payment-Secret': PAYMENT_CLIENT_SECRET,
      },
      body: JSON.stringify({ order_no: orderNo }),
    });

    const data = await res.json();
    if (!res.ok) {
      return {
        success: false,
        error: data.error || `HTTP error ${res.status}`,
      };
    }
    return data;
  } catch (err: any) {
    console.warn('[API] payMobileOrder failed:', err);
    return {
      success: false,
      error: err.message || 'Gagal terhubung ke server',
    };
  }
}

export async function cancelMobileOrder(orderNo: string): Promise<{ success: boolean; message?: string; error?: string }> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/orders/cancel`, 10000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify({ order_no: orderNo }),
    });
    return await res.json();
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
    return await res.json();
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
    return await res.json();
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
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/orders?order_no=${encodeURIComponent(orderNo)}`, 8000);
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
    const data = await res.json();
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
}> {
  const fallback = {
    storeLat: -6.4042,
    storeLng: 106.8415,
    maxDeliveryKm: 2,
    qrisImageData: '',
    qrisMerchantName: 'Baiturrahman Mart (ShopeePay QRIS)',
  };
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/settings`, 6000);
    if (!res.ok) return fallback;
    const data = await res.json();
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
    const res = await fetchWithTimeout(
      `${API_BASE_URL}/api/mobile/orders/confirm-transfer`,
      10000,
      {
        method: 'POST',
        headers: {
          'Content-Type': 'application/json',
          Accept: 'application/json',
        },
        body: JSON.stringify({ order_no: orderNo }),
      }
    );
    const data = await res.json();
    if (!res.ok) {
      return { success: false, error: data.error || `HTTP error ${res.status}` };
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
  member?: MobileMemberDTO;
}

export async function registerMobileMember(payload: {
  name: string;
  phone: string;
  pin: string;
  email?: string;
}): Promise<MobileAuthResponse> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/auth/register`, 10000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify(payload),
    });
    const data = await res.json();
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
      error: err?.message || 'Gagal terhubung ke server. Periksa koneksi internet Anda.',
    };
  }
}

export async function loginMobileMember(
  phone: string,
  pin: string
): Promise<MobileAuthResponse> {
  try {
    const res = await fetchWithTimeout(`${API_BASE_URL}/api/mobile/auth/login`, 10000, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
      },
      body: JSON.stringify({ phone, pin }),
    });
    const data = await res.json();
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
      error: err?.message || 'Gagal terhubung ke server. Periksa koneksi internet Anda.',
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
      8000
    );
    const data = await res.json();
    if (!res.ok) {
      return { success: false, error: data.error || `HTTP ${res.status}` };
    }
    return data;
  } catch (err: any) {
    return { success: false, error: err?.message || 'Network error' };
  }
}


