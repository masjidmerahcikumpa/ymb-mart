import { create } from 'zustand'
import type { Product } from '@/types/product'
import type { POSCartItem } from '@/types/transaction'
import type { Member } from '@/types/member'
import { useAuthStore } from '@/stores/useAuthStore'
import { broadcastCartUpdate, broadcastResetDisplay } from '@/utils/customerDisplay'

interface POSState {
  items: POSCartItem[]
  selectedMember: Member | null
  taxRate: number // default 0%
  infaqAmount: number
  cartDiscount: number

  addItem: (product: Product, qty?: number) => void
  removeItem: (productId: number) => void
  updateQty: (productId: number, qty: number) => void
  setDiscount: (productId: number, discount: number) => void
  setCartDiscount: (discount: number) => void
  setItemOverride: (
    productId: number,
    overridePrice: number,
    overrideToken: string,
    overrideReason: string,
    overrideManager: string
  ) => void
  setMember: (member: Member | null) => void
  setInfaq: (amount: number) => void
  clearCart: (silentDisplay?: boolean) => void
  loadCart: (items: POSCartItem[]) => void

  getSubtotal: () => number
  getTotalDiscount: () => number
  getGrandTotal: () => number
  getTotalItems: () => number
}

function getActiveCashierName(): string {
  const user = useAuthStore.getState().kasirSession?.user
  return user?.displayName || user?.username || 'Kasir'
}

export const usePOSStore = create<POSState>((set, get) => {
  const notifyCustomer = () => {
    const items = get().items
    const total = get().getGrandTotal()
    const memberName = get().selectedMember?.name || '-'
    broadcastCartUpdate(items, total, getActiveCashierName(), memberName)
  }

  return {
    items: [],
    selectedMember: null,
    taxRate: 0,
    infaqAmount: 0,
    cartDiscount: 0,

    addItem: (product: Product, qty = 1) => {
      set((state) => {
        const existingIndex = state.items.findIndex((it) => it.product.id === product.id)
        const effectivePrice =
          product.promo_active && product.promo_price ? product.promo_price : product.price
        const isPhysical = product.id > 0

        if (existingIndex > -1) {
          const next = [...state.items]
          const current = next[existingIndex]
          let newQty = current.qty + qty
          if (isPhysical && product.stock >= 0 && newQty > product.stock) {
            newQty = Math.max(current.qty, product.stock)
          }
          next[existingIndex] = {
            ...current,
            qty: newQty,
            subtotal: Math.max(0, newQty * current.price - current.discount),
          }
          return { items: next }
        }

        const initialQty = isPhysical && product.stock >= 0 ? Math.min(qty, product.stock) : qty
        if (initialQty <= 0) return state

        const newItem: POSCartItem = {
          product,
          qty: initialQty,
          price: effectivePrice,
          originalPrice: effectivePrice,
          discount: 0,
          subtotal: initialQty * effectivePrice,
        }
        return { items: [newItem, ...state.items] }
      })
      notifyCustomer()
    },

    removeItem: (productId: number) => {
      set((state) => ({
        items: state.items.filter((it) => it.product.id !== productId),
      }))
      notifyCustomer()
    },

    updateQty: (productId: number, qty: number) => {
      if (qty <= 0) {
        get().removeItem(productId)
        return
      }
      set((state) => ({
        items: state.items.map((it) => {
          if (it.product.id === productId) {
            const clampedQty =
              it.product.id > 0 && it.product.stock >= 0 ? Math.min(qty, it.product.stock) : qty
            return {
              ...it,
              qty: clampedQty,
              subtotal: Math.max(0, clampedQty * it.price - it.discount),
            }
          }
          return it
        }),
      }))
      notifyCustomer()
    },

    setDiscount: (productId: number, discount: number) => {
      set((state) => ({
        items: state.items.map((it) => {
          if (it.product.id === productId) {
            const safeDisc = Math.max(0, Math.min(discount, it.qty * it.price))
            return {
              ...it,
              discount: safeDisc,
              subtotal: Math.max(0, it.qty * it.price - safeDisc),
            }
          }
          return it
        }),
      }))
      notifyCustomer()
    },

    setCartDiscount: (discount: number) => {
      set({ cartDiscount: Math.max(0, discount) })
      notifyCustomer()
    },

    setItemOverride: (productId, overridePrice, overrideToken, overrideReason, overrideManager) => {
      set((state) => ({
        items: state.items.map((it) => {
          if (it.product.id === productId) {
            return {
              ...it,
              price: overridePrice,
              overridePrice,
              overrideToken,
              overrideReason,
              overrideManager,
              subtotal: Math.max(0, it.qty * overridePrice - it.discount),
            }
          }
          return it
        }),
      }))
      notifyCustomer()
    },

    setMember: (member: Member | null) => {
      set({ selectedMember: member })
      notifyCustomer()
    },

    setInfaq: (amount: number) => {
      set({ infaqAmount: Math.max(0, amount) })
      notifyCustomer()
    },

    clearCart: (silentDisplay = false) => {
      set({ items: [], selectedMember: null, infaqAmount: 0, cartDiscount: 0 })
      if (!silentDisplay) {
        broadcastResetDisplay(getActiveCashierName())
      }
    },

    loadCart: (items: POSCartItem[]) => {
      set({ items })
      notifyCustomer()
    },

    getSubtotal: () => {
      return get().items.reduce((sum, it) => sum + it.qty * it.price, 0)
    },

    getTotalDiscount: () => {
      const itemDisc = get().items.reduce((sum, it) => sum + it.discount, 0)
      return itemDisc + get().cartDiscount
    },

    getGrandTotal: () => {
      const sub = get().getSubtotal()
      const disc = get().getTotalDiscount()
      const infaq = get().infaqAmount
      return Math.max(0, sub - disc + infaq)
    },

    getTotalItems: () => {
      return get().items.reduce((sum, it) => sum + it.qty, 0)
    },
  }
})
