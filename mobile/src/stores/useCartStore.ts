import { create } from 'zustand';
import AsyncStorage from '@react-native-async-storage/async-storage';
import { Product } from '@/types/product';

const CART_STORAGE_KEY = 'ymb_mart_cart_v1';

export interface CartItem {
  product: Product;
  qty: number;
  shopperNote?: string;
}

export type OrderStatus = 'active' | 'completed' | 'cancelled';

export interface PlacedOrder {
  orderId: string;
  items: CartItem[];
  subtotal: number;
  deliveryFee: number;
  discount: number;
  infaq: number;
  grandTotal: number;
  fulfillment: 'delivery' | 'pickup';
  paymentMethod: string;
  paymentStatus?: string;
  rawStatus?: string;
  recipientName: string;
  address: string;
  createdAt: string;
  dateStr?: string;
  status: OrderStatus;
  driverName?: string;
  driverPhone?: string;
  etaMinutes?: number;
}

function persistCartItems(items: Record<number, CartItem>) {
  try {
    const safe: Record<number, CartItem> = {};
    for (const [key, entry] of Object.entries(items)) {
      const img = entry.product.imageUrl || '';
      safe[Number(key)] = {
        ...entry,
        product:
          img.startsWith('data:') && img.length > 8192
            ? { ...entry.product, imageUrl: '' }
            : entry.product,
      };
    }
    AsyncStorage.setItem(CART_STORAGE_KEY, JSON.stringify(safe)).catch(() => {});
  } catch {
    // ignore storage errors
  }
}

interface CartState {
  items: Record<number, CartItem>;
  lastOrder: PlacedOrder | null;
  orders: PlacedOrder[];
  hydrateCart: () => Promise<void>;
  setLastOrder: (order: PlacedOrder) => void;
  addOrder: (order: PlacedOrder) => void;
  updateOrderStatus: (orderId: string, status: OrderStatus) => void;
  getOrderById: (orderId: string) => PlacedOrder | undefined;
  reorderItems: (orderId: string) => void;
  reorderFromItems: (
    orderItems: {
      product_id: number;
      product_name: string;
      price: number;
      qty: number;
      shopper_note?: string;
    }[],
    catalogProducts: Product[]
  ) => { added: number; skipped: number };
  setItem: (product: Product, qty: number, shopperNote?: string) => void;
  addItem: (product: Product, qty?: number, shopperNote?: string) => void;
  updateQty: (productId: number, qty: number) => void;
  removeItem: (productId: number) => void;
  setShopperNote: (productId: number, note: string) => void;
  clearCart: () => void;
  resetAll: () => void;
  getTotalItems: () => number;
  getSubtotal: () => number;
}

export const useCartStore = create<CartState>((set, get) => ({
  items: {},
  lastOrder: null,
  orders: [],

  hydrateCart: async () => {
    try {
      const raw = await AsyncStorage.getItem(CART_STORAGE_KEY);
      if (!raw) return;
      const parsed = JSON.parse(raw);
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        set({ items: parsed });
      }
    } catch {
      // ignore corrupted cache
    }
  },

  setLastOrder: (order: PlacedOrder) => set({ lastOrder: order }),
  addOrder: (order: PlacedOrder) =>
    set((state) => ({
      orders: [order, ...state.orders.filter((o) => o.orderId !== order.orderId)],
      lastOrder: order,
    })),
  updateOrderStatus: (orderId: string, status: OrderStatus) =>
    set((state) => ({
      orders: state.orders.map((o) => (o.orderId === orderId ? { ...o, status } : o)),
      lastOrder: state.lastOrder?.orderId === orderId ? { ...state.lastOrder, status } : state.lastOrder,
    })),
  getOrderById: (orderId: string) => {
    return get().orders.find((o) => o.orderId === orderId) || (get().lastOrder?.orderId === orderId ? get().lastOrder || undefined : undefined);
  },
  reorderItems: (orderId: string) => {
    const order = get().orders.find((o) => o.orderId === orderId);
    if (!order) return;
    set((state) => {
      const nextItems = { ...state.items };
      order.items.forEach((item) => {
        if (item.product.stock <= 0) return;
        const existing = nextItems[item.product.id];
        const newQty = existing ? existing.qty + item.qty : item.qty;
        nextItems[item.product.id] = {
          product: item.product,
          qty: Math.min(newQty, item.product.stock),
          shopperNote: item.shopperNote || '',
        };
      });
      persistCartItems(nextItems);
      return { items: nextItems };
    });
  },
  reorderFromItems: (orderItems, catalogProducts) => {
    let added = 0;
    let skipped = 0;
    set((state) => {
      const nextItems = { ...state.items };
      for (const it of orderItems) {
        const live = catalogProducts.find((p) => p.id === it.product_id);
        if (!live || live.stock <= 0) {
          skipped += 1;
          continue;
        }
        const existing = nextItems[live.id];
        const desiredQty = existing ? existing.qty + it.qty : it.qty;
        const finalQty = Math.min(desiredQty, live.stock);
        if (finalQty <= 0) {
          skipped += 1;
          continue;
        }
        nextItems[live.id] = {
          product: live,
          qty: finalQty,
          shopperNote: it.shopper_note || existing?.shopperNote || '',
        };
        added += 1;
      }
      persistCartItems(nextItems);
      return { items: nextItems };
    });
    return { added, skipped };
  },

  setItem: (product: Product, qty: number, shopperNote = '') => {
    set((state) => {
      const next = { ...state.items };
      const finalQty = Math.min(qty, product.stock);
      if (finalQty <= 0) {
        delete next[product.id];
      } else {
        next[product.id] = {
          product,
          qty: finalQty,
          shopperNote,
        };
      }
      persistCartItems(next);
      return { items: next };
    });
  },

  addItem: (product: Product, qty = 1, shopperNote = '') => {
    set((state) => {
      const existing = state.items[product.id];
      const newQty = existing ? existing.qty + qty : qty;
      const finalQty = Math.min(newQty, product.stock);
      const next = { ...state.items };
      if (finalQty <= 0) {
        delete next[product.id];
      } else {
        next[product.id] = {
          product,
          qty: finalQty,
          shopperNote: shopperNote || existing?.shopperNote || '',
        };
      }
      persistCartItems(next);
      return { items: next };
    });
  },

  updateQty: (productId: number, qty: number) => {
    set((state) => {
      const next = { ...state.items };
      if (qty <= 0) {
        delete next[productId];
        persistCartItems(next);
        return { items: next };
      }
      const existing = state.items[productId];
      if (!existing) return state;

      next[productId] = {
        ...existing,
        qty: Math.min(qty, existing.product.stock),
      };
      persistCartItems(next);
      return { items: next };
    });
  },

  removeItem: (productId: number) => {
    set((state) => {
      const next = { ...state.items };
      delete next[productId];
      persistCartItems(next);
      return { items: next };
    });
  },

  setShopperNote: (productId: number, note: string) => {
    set((state) => {
      const existing = state.items[productId];
      if (!existing) return state;
      const next = {
        ...state.items,
        [productId]: {
          ...existing,
          shopperNote: note,
        },
      };
      persistCartItems(next);
      return { items: next };
    });
  },

  clearCart: () => {
    AsyncStorage.removeItem(CART_STORAGE_KEY).catch(() => {});
    set({ items: {} });
  },

  resetAll: () => {
    AsyncStorage.removeItem(CART_STORAGE_KEY).catch(() => {});
    set({ items: {}, orders: [], lastOrder: null });
  },

  getTotalItems: () => {
    return Object.values(get().items).reduce((acc, item) => acc + item.qty, 0);
  },

  getSubtotal: () => {
    return Object.values(get().items).reduce((acc, item) => {
      const price = item.product.promoActive && item.product.promoPrice
        ? item.product.promoPrice
        : item.product.price;
      return acc + price * item.qty;
    }, 0);
  },
}));
