import { create } from 'zustand';
import { Product } from '@/types/product';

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
  recipientName: string;
  address: string;
  createdAt: string;
  dateStr?: string;
  status: OrderStatus;
  driverName?: string;
  driverPhone?: string;
  etaMinutes?: number;
}

interface CartState {
  items: Record<number, CartItem>;
  lastOrder: PlacedOrder | null;
  orders: PlacedOrder[];
  setLastOrder: (order: PlacedOrder) => void;
  addOrder: (order: PlacedOrder) => void;
  updateOrderStatus: (orderId: string, status: OrderStatus) => void;
  getOrderById: (orderId: string) => PlacedOrder | undefined;
  reorderItems: (orderId: string) => void;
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
  setLastOrder: (order: PlacedOrder) => set({ lastOrder: order }),
  addOrder: (order: PlacedOrder) =>
    set((state) => ({
      orders: [order, ...state.orders],
      lastOrder: order,
    })),
  updateOrderStatus: (orderId: string, status: OrderStatus) =>
    set((state) => ({
      orders: state.orders.map((o) => (o.orderId === orderId ? { ...o, status } : o)),
      lastOrder: state.lastOrder?.orderId === orderId ? { ...state.lastOrder, status } : state.lastOrder,
    })),
  getOrderById: (orderId: string) => {
    return get().orders.find((o) => o.orderId === orderId) || get().lastOrder || undefined;
  },
  reorderItems: (orderId: string) => {
    const order = get().orders.find((o) => o.orderId === orderId);
    if (!order) return;
    set((state) => {
      const nextItems = { ...state.items };
      order.items.forEach((item) => {
        const existing = nextItems[item.product.id];
        const newQty = existing ? existing.qty + item.qty : item.qty;
        nextItems[item.product.id] = {
          product: item.product,
          qty: Math.min(newQty, item.product.stock),
          shopperNote: item.shopperNote || '',
        };
      });
      return { items: nextItems };
    });
  },

  addItem: (product: Product, qty = 1, shopperNote = '') => {
    set((state) => {
      const existing = state.items[product.id];
      const newQty = existing ? existing.qty + qty : qty;
      const finalQty = Math.min(newQty, product.stock);
      if (finalQty <= 0) {
        const next = { ...state.items };
        delete next[product.id];
        return { items: next };
      }

      return {
        items: {
          ...state.items,
          [product.id]: {
            product,
            qty: finalQty,
            shopperNote: shopperNote || existing?.shopperNote || '',
          },
        },
      };
    });
  },

  updateQty: (productId: number, qty: number) => {
    set((state) => {
      if (qty <= 0) {
        const next = { ...state.items };
        delete next[productId];
        return { items: next };
      }
      const existing = state.items[productId];
      if (!existing) return state;

      return {
        items: {
          ...state.items,
          [productId]: {
            ...existing,
            qty: Math.min(qty, existing.product.stock),
          },
        },
      };
    });
  },

  removeItem: (productId: number) => {
    set((state) => {
      const next = { ...state.items };
      delete next[productId];
      return { items: next };
    });
  },

  setShopperNote: (productId: number, note: string) => {
    set((state) => {
      const existing = state.items[productId];
      if (!existing) return state;
      return {
        items: {
          ...state.items,
          [productId]: {
            ...existing,
            shopperNote: note,
          },
        },
      };
    });
  },

  clearCart: () => set({ items: {} }),

  resetAll: () => set({ items: {}, orders: [], lastOrder: null }),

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
