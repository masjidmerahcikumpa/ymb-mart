import React, { useState, useRef, useCallback, useEffect } from 'react'
import { Link, useNavigate } from 'react-router-dom'
import {
  Search,
  User,
  Clock,
  ArrowRight,
  Maximize2,
  Minimize2,
  ArrowDownCircle,
  ArrowUpCircle,
  AlertCircle,
  AlertTriangle,
  CheckCircle2,
  Zap,
  LogOut,
  Smartphone,
  X,
  RefreshCw,
  HelpCircle,
  ShieldAlert,
  Loader2,
  Cloud,
  CloudOff,
} from 'lucide-react'
import { useQuery, useQueryClient } from '@tanstack/react-query'

import type { Product } from '@/types/product'
import type { Shift } from '@/types/shift'
import type { Member } from '@/types/member'
import type { POSCartItem } from '@/types/transaction'
import { usePOSStore } from '@/stores/usePOSStore'
import { useAuthStore } from '@/stores/useAuthStore'
import {
  fetchProducts,
  fetchCategories,
  fetchCurrentShift,
  submitCheckout,
  logoutUser,
  fetchOnlineOrders,
  fetchSyncStatus,
  approvePriceOverride,
  type OnlineOrder,
} from '@/services/api'
import { showConfirmAlert } from '@/utils/alert'
import { playBeep } from '@/utils/audio'
import { formatRupiah } from '@/utils/currency'
import { broadcastNewTransaction } from '@/utils/customerDisplay'
import { useBarcodeScanner } from '@/hooks/useBarcodeScanner'
import { usePOSShortcuts } from '@/hooks/usePOSShortcuts'

import { ProductGrid } from '@/components/pos/ProductGrid'
import { CartTable } from '@/components/pos/CartTable'
import { PaymentModal } from '@/components/pos/PaymentModal'
import { ReceiptPrint } from '@/components/pos/ReceiptPrint'
import { HoldCartModal } from '@/components/pos/HoldCartModal'
import { MemberModal } from '@/components/pos/MemberModal'
import { ShiftModal } from '@/components/pos/ShiftModal'
import { ETransModal } from '@/components/pos/ETransModal'
import { OnlineOrdersManager } from '@/components/admin/OnlineOrdersManager'

const ENABLE_ETRANS_POS = false

export const POSScreen: React.FC = () => {
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const searchInputRef = useRef<HTMLInputElement>(null)
  const toastTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null)

  // Auth & Shift State
  const authUser = useAuthStore((state) => state.kasirSession?.user ?? null)
  const logout = useAuthStore((state) => state.logout)
  const [shiftModalMode, setShiftModalMode] = useState<'open' | 'close' | 'cash_in' | 'cash_drop' | null>(null)
  const [toastMsg, setToastMsg] = useState<{ type: 'success' | 'error'; text: string } | null>(null)
  const [isFullscreen, setIsFullscreen] = useState(false)
  const [isETransOpen, setIsETransOpen] = useState(false)
  const [isOnlineOrdersOpen, setIsOnlineOrdersOpen] = useState(false)
  const [isHelpOpen, setIsHelpOpen] = useState(false)
  const [paymentInitialMethod, setPaymentInitialMethod] = useState<'CASH' | 'QRIS'>('CASH')
  const prevOnlineOrderNosRef = useRef<Set<string> | null>(null)

  // Price Override Approval Modal State
  const [overrideTarget, setOverrideTarget] = useState<POSCartItem | null>(null)
  const [ovrUsername, setOvrUsername] = useState('')
  const [ovrPassword, setOvrPassword] = useState('')
  const [ovrPrice, setOvrPrice] = useState('')
  const [ovrReason, setOvrReason] = useState('')
  const [ovrError, setOvrError] = useState('')
  const [isOvrSubmitting, setIsOvrSubmitting] = useState(false)

  // Toast Helper
  const showToast = useCallback((text: string, type: 'success' | 'error' = 'success') => {
    if (toastTimerRef.current) {
      clearTimeout(toastTimerRef.current)
    }
    setToastMsg({ text, type })
    toastTimerRef.current = setTimeout(() => {
      setToastMsg((cur) => (cur?.text === text ? null : cur))
    }, 3000)
  }, [])

  useEffect(() => {
    return () => {
      if (toastTimerRef.current) clearTimeout(toastTimerRef.current)
    }
  }, [])

  const playDoubleChime = useCallback(() => {
    playBeep(true)
    setTimeout(() => playBeep(true), 180)
  }, [])

  const handleLogout = async () => {
    if (currentShift) {
      const wantClose = await showConfirmAlert({
        title: 'Shift Kasir Masih Aktif!',
        text: 'Apakah Anda ingin merekap & menutup shift kasir terlebih dahulu?',
        confirmButtonText: 'Tutup Shift Sekarang',
        cancelButtonText: 'Abaikan',
        icon: 'warning',
      })
      if (wantClose) {
        setShiftModalMode('close')
        return
      }
    }
    const confirmed = await showConfirmAlert({
      title: 'Konfirmasi Logout',
      text: 'Keluar dari sesi terminal kasir BMart?',
      confirmButtonText: 'Ya, Logout',
      cancelButtonText: 'Batal',
      icon: 'question',
    })
    if (confirmed) {
      await logoutUser('kasir')
      logout('kasir')
      navigate('/login?redirect=/kasir', { replace: true })
    }
  }

  const handleShiftCloseLogout = async () => {
    await logoutUser('kasir')
    logout('kasir')
    navigate('/login?redirect=/kasir', { replace: true })
  }

  // POS Store
  const {
    items: cartItems,
    selectedMember,
    infaqAmount,
    cartDiscount,
    addItem,
    removeItem,
    updateQty,
    setDiscount,
    setCartDiscount,
    setItemOverride,
    clearCart,
    loadCart,
    setMember,
    setInfaq,
    getSubtotal,
    getTotalDiscount,
    getGrandTotal,
  } = usePOSStore()

  // Local Filter & Search State
  const [searchQuery, setSearchQuery] = useState('')
  const [selectedCategory, setSelectedCategory] = useState('Semua')

  // Modals state
  const [isPaymentOpen, setIsPaymentOpen] = useState(false)
  const [isHoldOpen, setIsHoldOpen] = useState(false)
  const [isMemberOpen, setIsMemberOpen] = useState(false)

  // Completed Transaction State for Receipt Printing
  const [lastTxReceipt, setLastTxReceipt] = useState<{
    txId: string
    items: POSCartItem[]
    subtotal: number
    discount: number
    infaq: number
    grandTotal: number
    amountPaid: number
    changeAmount: number
    paymentMethod: string
    customerName?: string
    member?: Member | null
  } | null>(null)

  const anyModalOpen =
    isPaymentOpen ||
    isHoldOpen ||
    isMemberOpen ||
    isETransOpen ||
    isOnlineOrdersOpen ||
    isHelpOpen ||
    Boolean(overrideTarget) ||
    Boolean(shiftModalMode) ||
    Boolean(lastTxReceipt)

  // Queries
  const { data: products = [], isLoading: isLoadingProducts } = useQuery<Product[]>({
    queryKey: ['pos-products'],
    queryFn: () => fetchProducts(false),
  })

  const { data: syncStatus } = useQuery({
    queryKey: ['sync-status'],
    queryFn: fetchSyncStatus,
    refetchInterval: 30000,
    retry: 1,
  })

  const { data: onlineOrders = [] } = useQuery<OnlineOrder[]>({
    queryKey: ['admin-online-orders'],
    queryFn: fetchOnlineOrders,
    refetchInterval: 60000,
  })

  const activeOnlineOrders = onlineOrders.filter(
    (o) => o.status !== 'completed' && o.status !== 'cancelled'
  )
  const verifyOnlineCount = onlineOrders.filter(
    (o) =>
      o.status === 'awaiting_verification' ||
      (o.status === 'pending_payment' && o.payment_status !== 'paid')
  ).length

  useEffect(() => {
    const currentNos = new Set(activeOnlineOrders.map((o) => o.order_no))
    if (prevOnlineOrderNosRef.current === null) {
      prevOnlineOrderNosRef.current = currentNos
      return
    }
    let hasNew = false
    for (const no of currentNos) {
      if (!prevOnlineOrderNosRef.current.has(no)) {
        hasNew = true
        break
      }
    }
    prevOnlineOrderNosRef.current = currentNos
    if (hasNew) {
      playDoubleChime()
      showToast('Pesanan Online (Mobile) baru masuk! Klik tombol Order Online untuk memproses.')
    }
  }, [activeOnlineOrders, playDoubleChime, showToast])

  // Real-time WebSocket listener for online orders & stock opname status changes
  useEffect(() => {
    let isMounted = true
    let ws: WebSocket | null = null
    let reconnectTimer: ReturnType<typeof setTimeout> | null = null
    let attempt = 0

    const connect = () => {
      if (!isMounted) return
      const protocol = window.location.protocol === 'https:' ? 'wss:' : 'ws:'
      const wsUrl = `${protocol}//${window.location.host}/ws`

      try {
        ws = new WebSocket(wsUrl)
      } catch {
        scheduleReconnect()
        return
      }

      ws.onopen = () => {
        attempt = 0
      }

      ws.onmessage = (event) => {
        if (!isMounted) return
        try {
          const msg = JSON.parse(event.data)
          const type = String(msg?.type || '')
          if (
            type === 'NEW_ONLINE_ORDER' ||
            type === 'ONLINE_ORDER_AWAITING_VERIFICATION' ||
            type === 'ONLINE_ORDER_PAID' ||
            type === 'ONLINE_ORDER_UPDATED' ||
            type === 'ONLINE_ORDER_CANCELLED'
          ) {
            queryClient.invalidateQueries({ queryKey: ['admin-online-orders'] })
            queryClient.invalidateQueries({ queryKey: ['pos-products'] })
            if (type === 'NEW_ONLINE_ORDER' || type === 'ONLINE_ORDER_AWAITING_VERIFICATION') {
              playDoubleChime()
              const orderNo = msg?.data?.order_no ? ` #${msg.data.order_no}` : ''
              showToast(
                type === 'ONLINE_ORDER_AWAITING_VERIFICATION'
                  ? `Order Online${orderNo} menunggu verifikasi pembayaran QRIS!`
                  : `Pesanan Online${orderNo} baru masuk!`
              )
            }
          } else if (type === 'opname_status_changed') {
            queryClient.invalidateQueries({ queryKey: ['pos-products'] })
            const isClosed = msg?.data?.status === 'closed'
            showToast(
              isClosed
                ? 'Sesi Stock Opname selesai — kunci produk dilepas.'
                : 'Sesi Stock Opname aktif — sebagian produk dikunci sementara.'
            )
          }
        } catch {
          // Ignore malformed WS payload
        }
      }

      ws.onclose = () => {
        if (!isMounted) return
        scheduleReconnect()
      }

      ws.onerror = () => {
        try {
          ws?.close()
        } catch {
          // ignore
        }
      }
    }

    const scheduleReconnect = () => {
      if (!isMounted || reconnectTimer) return
      const delay = Math.min(16000, 1000 * Math.pow(2, attempt))
      attempt = Math.min(attempt + 1, 5)
      reconnectTimer = setTimeout(() => {
        reconnectTimer = null
        connect()
      }, delay)
    }

    connect()

    return () => {
      isMounted = false
      if (reconnectTimer) {
        clearTimeout(reconnectTimer)
        reconnectTimer = null
      }
      if (ws) {
        ws.onclose = null
        ws.onerror = null
        ws.onmessage = null
        try {
          ws.close()
        } catch {
          // ignore
        }
      }
    }
  }, [queryClient, playDoubleChime, showToast])

  const { data: categories = [] } = useQuery({
    queryKey: ['pos-categories'],
    queryFn: fetchCategories,
  })

  const { data: currentShift, isLoading: isLoadingShift, refetch: refetchShift } = useQuery<Shift | null>({
    queryKey: ['pos-shift-current'],
    queryFn: fetchCurrentShift,
  })

  // Auto-prompt cashier to open shift if no shift is currently active
  const [hasAutoPromptedShift, setHasAutoPromptedShift] = useState(false)
  React.useEffect(() => {
    if (!isLoadingShift && currentShift === null && !hasAutoPromptedShift) {
      setHasAutoPromptedShift(true)
      setShiftModalMode('open')
    }
  }, [isLoadingShift, currentShift, hasAutoPromptedShift])

  // Guarded product addition (prevents exceeding stock or adding opname-locked items)
  const handleAddProductChecked = useCallback(
    (p: Product) => {
      if (!currentShift) {
        playBeep(false)
        showToast('Shift kasir belum dibuka! Silakan buka shift kerja kasir terlebih dahulu.', 'error')
        setShiftModalMode('open')
        return
      }
      if (p.is_opname_locked) {
        playBeep(false)
        showToast(`${p.name} sedang dikunci oleh sesi Stock Opname!`, 'error')
        return
      }
      if (p.stock <= 0) {
        playBeep(false)
        showToast(`Stok ${p.name} habis!`, 'error')
        return
      }
      const existing = cartItems.find((it) => it.product.id === p.id)
      if (existing && existing.qty >= p.stock) {
        playBeep(false)
        showToast(`Stok ${p.name} hanya tersisa ${p.stock} ${p.unit || 'pcs'}!`, 'error')
        return
      }
      playBeep(true)
      addItem(p, 1)
      showToast(`+1 ${p.name}`)
    },
    [currentShift, cartItems, addItem, showToast]
  )

  // Barcode Scanner Handler (global keyboard wedge, disabled inside modals/inputs)
  const handleBarcodeScan = useCallback(
    (barcode: string) => {
      if (!currentShift) {
        playBeep(false)
        showToast('Shift kasir belum dibuka! Silakan buka shift kerja kasir terlebih dahulu.', 'error')
        setShiftModalMode('open')
        return
      }

      const match = products.find(
        (p) =>
          p.barcode === barcode ||
          p.sku.toLowerCase() === barcode.toLowerCase() ||
          (p.planogram && p.planogram.toLowerCase() === barcode.toLowerCase())
      )

      if (match) {
        handleAddProductChecked(match)
      } else {
        playBeep(false)
        showToast(`Barcode ${barcode} tidak terdaftar!`, 'error')
      }
    },
    [products, handleAddProductChecked, showToast, currentShift]
  )

  useBarcodeScanner({
    onScan: handleBarcodeScan,
    maxIntervalMs: 50,
    enabled: !anyModalOpen,
  })

  // Guarded Payment Modal opener
  const handleOpenPaymentModal = useCallback(
    (initialMethod: 'CASH' | 'QRIS' = 'CASH') => {
      if (!currentShift) {
        playBeep(false)
        showToast('Shift kasir belum dibuka! Silakan buka shift kasir terlebih dahulu.', 'error')
        setShiftModalMode('open')
        return
      }
      if (cartItems.length > 0) {
        setPaymentInitialMethod(initialMethod)
        setIsPaymentOpen(true)
      }
    },
    [currentShift, cartItems.length, showToast]
  )

  // Search input Enter handler (supports scanner aimed directly at search box)
  const handleSearchKeyDown = (e: React.KeyboardEvent<HTMLInputElement>) => {
    if (e.key !== 'Enter') return
    const q = searchQuery.trim()
    if (!q) return
    e.preventDefault()
    const exactMatch = products.find(
      (p) =>
        p.barcode === q ||
        p.sku.toLowerCase() === q.toLowerCase() ||
        (p.planogram && p.planogram.toLowerCase() === q.toLowerCase())
    )
    if (exactMatch) {
      handleAddProductChecked(exactMatch)
      setSearchQuery('')
      return
    }
    const nameMatches = products.filter(
      (p) =>
        p.name.toLowerCase().includes(q.toLowerCase()) ||
        (p.planogram && p.planogram.toLowerCase().includes(q.toLowerCase())) ||
        p.sku.toLowerCase().includes(q.toLowerCase()) ||
        p.barcode.includes(q)
    )
    if (nameMatches.length === 1) {
      handleAddProductChecked(nameMatches[0])
      setSearchQuery('')
    } else if (nameMatches.length === 0) {
      playBeep(false)
      showToast(`Produk "${q}" tidak ditemukan!`, 'error')
    }
  }

  // Keyboard Shortcuts Handler
  usePOSShortcuts({
    disabled: anyModalOpen,
    onHelpModal: () => setIsHelpOpen(true),
    onSearchFocus: () => {
      searchInputRef.current?.focus()
      searchInputRef.current?.select()
    },
    onETransModal: () => {
      if (ENABLE_ETRANS_POS) setIsETransOpen(true)
    },
    onMemberModal: () => setIsMemberOpen(true),
    onShiftModal: () => setShiftModalMode(currentShift ? 'close' : 'open'),
    onCashModal: () => {
      if (currentShift) {
        setShiftModalMode('cash_in')
      } else {
        setShiftModalMode('open')
      }
    },
    onHoldModal: () => setIsHoldOpen(true),
    onPaymentModal: () => handleOpenPaymentModal('CASH'),
    onQRISPayment: () => handleOpenPaymentModal('QRIS'),
    onEscape: () => {
      setIsPaymentOpen(false)
      setIsHoldOpen(false)
      setIsMemberOpen(false)
      setIsETransOpen(false)
      setIsOnlineOrdersOpen(false)
      setIsHelpOpen(false)
      setOverrideTarget(null)
      setShiftModalMode(null)
      setSearchQuery('')
    },
  })

  // Manager Price Override handlers
  const handleOpenOverrideModal = (item: POSCartItem) => {
    setOverrideTarget(item)
    setOvrUsername('')
    setOvrPassword('')
    setOvrPrice(String(item.price))
    setOvrReason('')
    setOvrError('')
  }

  const handleSubmitOverride = async (e: React.FormEvent) => {
    e.preventDefault()
    if (!overrideTarget) return
    const newPrice = parseInt(ovrPrice, 10)
    if (!Number.isFinite(newPrice) || newPrice <= 0) {
      setOvrError('Harga override harus lebih dari Rp 0')
      return
    }
    if (!ovrUsername.trim() || !ovrPassword) {
      setOvrError('Username dan Password/PIN Manajer wajib diisi')
      return
    }
    if (!ovrReason.trim()) {
      setOvrError('Alasan perubahan harga wajib diisi')
      return
    }

    setIsOvrSubmitting(true)
    setOvrError('')
    try {
      const originalPrice = overrideTarget.originalPrice ?? overrideTarget.product.price
      const res = await approvePriceOverride({
        manager_username: ovrUsername.trim(),
        manager_password: ovrPassword,
        product_id: overrideTarget.product.id,
        original_price: originalPrice,
        override_price: newPrice,
        reason: ovrReason.trim(),
      })
      setItemOverride(
        overrideTarget.product.id,
        res.override_price,
        res.override_token,
        res.reason,
        res.manager_username
      )
      playBeep(true)
      showToast(`Override disetujui @${res.manager_username}: ${formatRupiah(res.override_price)}`)
      setOverrideTarget(null)
    } catch (err: any) {
      playBeep(false)
      setOvrError(err?.message || 'Approval manajer gagal')
    } finally {
      setIsOvrSubmitting(false)
    }
  }

  // E-Trans addition handler
  const handleAddETransToCart = (item: {
    name: string
    nominal: number
    adminFee: number
    total: number
    category: string
    targetNumber: string
  }) => {
    if (!currentShift) {
      playBeep(false)
      showToast('Shift kasir belum dibuka! Silakan buka shift kerja kasir terlebih dahulu.', 'error')
      setShiftModalMode('open')
      return
    }

    const virtualProduct: Product = {
      id: -((Date.now() % 10000000) + Math.floor(Math.random() * 1000) + 1),
      name: item.name,
      barcode: 'ETRANS',
      sku: `ET-${item.category}`,
      price: item.total,
      cost: item.nominal,
      stock: 999,
      unit: 'trx',
      category: 'ETRANS',
    }

    playBeep(true)
    addItem(virtualProduct, 1)
    showToast(`⚡ ${item.name} berhasil ditambahkan!`)
  }

  // Toggle Fullscreen mode
  const toggleFullscreen = () => {
    if (!document.fullscreenElement) {
      document.documentElement.requestFullscreen().catch(() => {})
      setIsFullscreen(true)
    } else {
      document.exitFullscreen().catch(() => {})
      setIsFullscreen(false)
    }
  }

  // Handle Checkout submission
  const handleSubmitCheckout = async (params: {
    paymentMethod: string
    amountPaid: number
    changeAmount: number
    customerName: string
  }) => {
    if (!currentShift) {
      playBeep(false)
      showToast('Shift kasir belum dibuka! Silakan buka shift terlebih dahulu.', 'error')
      setShiftModalMode('open')
      return
    }

    const subtotal = getSubtotal()
    const receiptDiscount = getTotalDiscount()
    const grandTotal = getGrandTotal()
    const memberSnapshot = selectedMember
    const cashierName = authUser?.displayName || authUser?.username || 'Kasir Toko'
    const cartSnapshot = [...cartItems]

    const payload = {
      items: cartItems.map((it) => ({
        product_id: it.product.id <= 0 ? 0 : it.product.id,
        name: it.product.name,
        qty: it.qty,
        price: it.price,
        discount: it.discount,
        discount_type: 'line_nominal' as const,
        subtotal: it.subtotal,
        override_price: it.overridePrice,
        override_token: it.overrideToken,
        override_reason: it.overrideReason,
      })),
      total: subtotal,
      // Backend already deducts per-item discounts; send only cart-level discount here
      discount: cartDiscount,
      tax: 0,
      infaq: infaqAmount,
      grand_total: grandTotal,
      payment: params.paymentMethod,
      amount_paid: params.amountPaid,
      change_amount: params.changeAmount,
      customer_name: params.customerName || memberSnapshot?.name || '',
      member_id: memberSnapshot?.member_id || undefined,
      cashier: cashierName,
      shift_id: currentShift.id,
      notes: 'Transaksi Kasir POS React',
    }

    const res = await submitCheckout(payload)

    // Broadcast completed tx summary to Customer Display BEFORE clearing cart silently
    broadcastNewTransaction({
      grand_total: grandTotal,
      payment: params.paymentMethod,
      amount_paid: params.amountPaid,
      change: params.changeAmount,
      cashier: cashierName,
      member: memberSnapshot?.name || '-',
      items: cartSnapshot.map((it) => ({
        name: it.product.name,
        qty: it.qty,
        price: it.price,
      })),
    })

    // Save for receipt before clearing cart state
    setLastTxReceipt({
      txId: res.tx_id,
      items: cartSnapshot,
      subtotal,
      discount: receiptDiscount,
      infaq: infaqAmount,
      grandTotal,
      amountPaid: params.amountPaid,
      changeAmount: params.changeAmount,
      paymentMethod: params.paymentMethod,
      customerName: params.customerName || memberSnapshot?.name,
      member: memberSnapshot,
    })

    // Invalidate queries so stock updates immediately in grid
    queryClient.invalidateQueries({ queryKey: ['pos-products'] })
    queryClient.invalidateQueries({ queryKey: ['sync-status'] })
    refetchShift()

    setIsPaymentOpen(false)
    clearCart(true)
    playBeep(true)
  }

  const isCloudOnline = Boolean(syncStatus?.cloud_connected && syncStatus?.is_online !== false)
  const pendingSyncCount = syncStatus?.pending_count ?? 0

  return (
    <div className="flex flex-col h-screen bg-slate-100 font-sans select-none overflow-hidden">
      {/* 1. Header Bar */}
      <header className="h-14 bg-[#8b1538] text-white px-4 flex items-center justify-between shadow-md z-10 shrink-0">
        <div className="flex items-center gap-3">
          <img
            src="/logo-bmart.png"
            alt="BMart"
            className="h-9 w-auto object-contain shrink-0"
          />
          <div>
            <h1 className="font-extrabold text-sm sm:text-base leading-tight tracking-wide">
              BMart
            </h1>
            <p className="text-[10px] text-rose-200">Terminal Kasir Toko & Masjid</p>
          </div>
        </div>

        {/* Shift & Cash Controls */}
        <div className="flex items-center gap-2 text-xs">
          {/* Turso Sync Indicator Pill */}
          <div
            className={`hidden xl:flex items-center gap-1 px-2 py-1 rounded-full text-[10px] font-bold border ${
              isCloudOnline
                ? pendingSyncCount > 0
                  ? 'bg-amber-400/20 border-amber-300/40 text-amber-100'
                  : 'bg-emerald-500/20 border-emerald-300/40 text-emerald-100'
                : 'bg-slate-900/40 border-white/20 text-rose-200'
            }`}
            title={
              syncStatus
                ? `Sync: ${isCloudOnline ? 'Online' : 'Offline'} • Pending: ${pendingSyncCount}`
                : 'Memeriksa status sinkronisasi...'
            }
          >
            {syncStatus?.is_syncing ? (
              <RefreshCw className="w-3 h-3 animate-spin" />
            ) : isCloudOnline ? (
              <Cloud className="w-3 h-3" />
            ) : (
              <CloudOff className="w-3 h-3" />
            )}
            <span>
              {syncStatus?.is_syncing
                ? 'Sync...'
                : isCloudOnline
                ? pendingSyncCount > 0
                  ? `Pending ${pendingSyncCount}`
                  : 'Synced'
                : 'Offline'}
            </span>
          </div>

          {currentShift ? (
            <div
              className="flex items-center gap-1.5 bg-black/20 hover:bg-black/30 px-3 py-1.5 rounded-full cursor-pointer transition-colors"
              onClick={() => setShiftModalMode('close')}
              title="Kelola / Tutup Shift (F6)"
            >
              <span className="w-2 h-2 rounded-full bg-emerald-400 animate-pulse"></span>
              <span className="font-semibold">{currentShift.shift_name}</span>
              <span className="text-[10px] text-rose-200 ml-1">Tutup</span>
            </div>
          ) : (
            <button
              type="button"
              onClick={() => setShiftModalMode('open')}
              className="flex items-center gap-1 bg-amber-400 hover:bg-amber-300 text-slate-900 px-3 py-1.5 rounded-full font-bold shadow-xs transition-colors"
            >
              <Clock className="w-3.5 h-3.5" />
              <span>Buka Shift Baru</span>
            </button>
          )}

          {currentShift && (
            <div className="hidden lg:flex items-center gap-1">
              <button
                type="button"
                onClick={() => setShiftModalMode('cash_in')}
                className="px-2.5 py-1 bg-white/10 hover:bg-white/20 rounded-md font-semibold text-[11px] flex items-center gap-1 transition-colors"
                title="Input Kas Masuk (F7)"
              >
                <ArrowDownCircle className="w-3 h-3 text-emerald-300" />
                <span>Kas Masuk</span>
              </button>

              <button
                type="button"
                onClick={() => setShiftModalMode('cash_drop')}
                className="px-2.5 py-1 bg-white/10 hover:bg-white/20 rounded-md font-semibold text-[11px] flex items-center gap-1 transition-colors"
                title="Tarik Kas ke Brankas"
              >
                <ArrowUpCircle className="w-3 h-3 text-amber-300" />
                <span>Kas Drop</span>
              </button>
            </div>
          )}

          {/* User Profile */}
          <div className="flex items-center gap-1.5 pl-2 border-l border-rose-800/80">
            <User className="w-3.5 h-3.5 text-rose-200" />
            <span className="font-semibold hidden sm:inline">
              {authUser?.displayName || authUser?.username || 'Kasir'}
            </span>
          </div>

          {/* Online Orders (Mobile) Button with live badge */}
          <button
            type="button"
            onClick={() => setIsOnlineOrdersOpen(true)}
            className={`relative flex items-center gap-1.5 px-2.5 py-1 rounded-md text-xs font-extrabold transition-colors shadow-xs cursor-pointer ${
              verifyOnlineCount > 0
                ? 'bg-emerald-500 hover:bg-emerald-400 text-white animate-pulse'
                : activeOnlineOrders.length > 0
                ? 'bg-emerald-600 hover:bg-emerald-500 text-white'
                : 'bg-white/15 hover:bg-white/25 text-white'
            }`}
            title="Lihat & Proses Pesanan Online dari Aplikasi Mobile"
          >
            <Smartphone className="w-3.5 h-3.5" />
            <span>Order Online</span>
            {activeOnlineOrders.length > 0 && (
              <span className="ml-0.5 px-1.5 py-0.2 rounded-full bg-rose-600 text-white text-[10px] font-black leading-tight">
                {activeOnlineOrders.length}
              </span>
            )}
          </button>

          {/* E-Trans PPOB Button */}
          {ENABLE_ETRANS_POS && (
            <button
              type="button"
              onClick={() => setIsETransOpen(true)}
              className="flex items-center gap-1.5 bg-amber-400 hover:bg-amber-300 text-slate-950 px-2.5 py-1 rounded-md text-xs font-extrabold transition-colors shadow-xs"
              title="Layanan Transaksi Digital / PPOB (F3)"
            >
              <Zap className="w-3.5 h-3.5 fill-current" />
              <span>E-Trans (F3)</span>
            </button>
          )}

          {/* Shortcuts Help Button */}
          <button
            type="button"
            onClick={() => setIsHelpOpen(true)}
            className="p-1.5 rounded-lg bg-white/10 hover:bg-white/20 text-rose-100 transition-colors"
            title="Daftar Pintasan Keyboard (F1)"
          >
            <HelpCircle className="w-4 h-4" />
          </button>

          {/* Fullscreen Button */}
          <button
            type="button"
            onClick={toggleFullscreen}
            className="p-1.5 rounded-lg bg-white/10 hover:bg-white/20 text-rose-100 transition-colors"
            title={isFullscreen ? 'Keluar Fullscreen' : 'Layar Penuh'}
          >
            {isFullscreen ? <Minimize2 className="w-4 h-4" /> : <Maximize2 className="w-4 h-4" />}
          </button>

          {/* Link to Admin */}
          <Link
            to="/admin"
            className="flex items-center gap-1 bg-white text-[#8b1538] hover:bg-rose-50 px-2.5 py-1 rounded-md text-xs font-bold transition-colors shadow-xs"
          >
            <span>Admin</span>
            <ArrowRight className="w-3.5 h-3.5" />
          </Link>

          {/* Logout Button */}
          <button
            type="button"
            onClick={handleLogout}
            className="flex items-center gap-1 bg-rose-950/40 hover:bg-rose-950 text-rose-100 hover:text-white px-2 py-1 rounded-md text-xs font-semibold transition-colors cursor-pointer border border-rose-800/60"
            title="Keluar / Tutup Sesi Kasir"
          >
            <LogOut className="w-3.5 h-3.5" />
            <span className="hidden sm:inline">Logout</span>
          </button>
        </div>
      </header>

      {/* Shift Inactive Warning Banner */}
      {!currentShift && !isLoadingShift && (
        <div className="bg-gradient-to-r from-amber-500 to-amber-600 text-slate-950 px-4 py-2.5 flex items-center justify-between shadow-xs z-10 shrink-0 border-b border-amber-600">
          <div className="flex items-center gap-2.5 text-xs font-bold">
            <AlertTriangle className="w-4 h-4 text-slate-950 shrink-0 animate-bounce" />
            <span>Shift kasir belum aktif! Anda wajib membuka shift kerja kasir terlebih dahulu sebelum melayani transaksi customer.</span>
          </div>
          <button
            type="button"
            onClick={() => setShiftModalMode('open')}
            className="px-3.5 py-1.5 bg-slate-950 hover:bg-black text-white rounded-lg text-xs font-extrabold flex items-center gap-1.5 transition-all shadow-xs shrink-0 cursor-pointer"
          >
            <Clock className="w-3.5 h-3.5 text-amber-400" />
            <span>Buka Shift Sekarang</span>
          </button>
        </div>
      )}

      {/* 2. Main Workspace Layout */}
      <main className="flex-1 flex overflow-hidden p-2.5 gap-2.5">
        {/* Left Column: Product Search & Grid */}
        <section className="flex-1 flex flex-col bg-white rounded-xl shadow-xs border border-slate-200 overflow-hidden">
          {/* Top Search Bar */}
          <div className="p-2.5 border-b border-slate-200 bg-slate-50/70 flex gap-2 items-center">
            <div className="relative flex-1">
              <Search className="absolute left-3 top-2.5 w-4 h-4 text-slate-400" />
              <input
                ref={searchInputRef}
                type="text"
                value={searchQuery}
                onChange={(e) => setSearchQuery(e.target.value)}
                onKeyDown={handleSearchKeyDown}
                placeholder="Scan Barcode (Arahkan Scanner) atau Ketik Nama / Planogram (F2)..."
                className="w-full pl-9 pr-8 py-2 bg-white rounded-lg border border-slate-300 text-xs sm:text-sm font-medium focus:outline-none focus:ring-2 focus:ring-[#8b1538] focus:border-transparent placeholder:text-slate-400"
                autoFocus
              />
              {searchQuery && (
                <button
                  type="button"
                  onClick={() => setSearchQuery('')}
                  className="absolute right-2.5 top-2.5 text-slate-400 hover:text-slate-600 text-xs font-bold"
                >
                  ✕
                </button>
              )}
            </div>

            <button
              type="button"
              onClick={() => setIsHelpOpen(true)}
              className="hidden sm:flex items-center gap-1 text-[11px] text-slate-500 hover:text-[#8b1538] bg-slate-100 hover:bg-rose-50 px-2.5 py-1.5 rounded-lg border border-slate-200 font-mono transition-colors cursor-pointer"
            >
              <span>
                {ENABLE_ETRANS_POS
                  ? 'F1 Help • F2 Cari • F3 E-Trans • F9 Bayar • F10 QRIS'
                  : 'F1 Help • F2 Cari • F9 Bayar • F10 QRIS'}
              </span>
            </button>
          </div>

          {/* Product Grid */}
          <ProductGrid
            products={products}
            categories={categories}
            selectedCategory={selectedCategory}
            onSelectCategory={setSelectedCategory}
            searchQuery={searchQuery}
            onAddProduct={handleAddProductChecked}
            isLoading={isLoadingProducts}
          />
        </section>

        {/* Right Column: Active Cart & Totalizer */}
        <section className="w-80 sm:w-96 flex flex-col bg-white rounded-xl shadow-xs border border-slate-200 overflow-hidden shrink-0">
          <CartTable
            items={cartItems}
            selectedMember={selectedMember}
            infaqAmount={infaqAmount}
            cartDiscount={cartDiscount}
            subtotal={getSubtotal()}
            totalDiscount={getTotalDiscount()}
            grandTotal={getGrandTotal()}
            onUpdateQty={updateQty}
            onUpdateDiscount={setDiscount}
            onUpdateCartDiscount={setCartDiscount}
            onRequestOverride={handleOpenOverrideModal}
            onRemoveItem={removeItem}
            onClearCart={() => clearCart()}
            onOpenPayment={() => handleOpenPaymentModal('CASH')}
            isShiftOpen={Boolean(currentShift)}
            onOpenHoldModal={() => setIsHoldOpen(true)}
            onOpenMemberModal={() => setIsMemberOpen(true)}
            onToggleInfaq={setInfaq}
            onRemoveMember={() => setMember(null)}
          />
        </section>
      </main>

      {/* 3. Floating Notification Toast */}
      {toastMsg && (
        <div
          className={`fixed bottom-4 left-4 z-50 px-4 py-2.5 rounded-xl shadow-lg border flex items-center gap-2 text-xs font-bold animate-in fade-in slide-in-from-bottom-2 duration-150 ${
            toastMsg.type === 'success'
              ? 'bg-slate-900 text-white border-slate-800'
              : 'bg-rose-600 text-white border-rose-700'
          }`}
        >
          {toastMsg.type === 'success' ? (
            <CheckCircle2 className="w-4 h-4 text-emerald-400" />
          ) : (
            <AlertCircle className="w-4 h-4 text-white" />
          )}
          <span>{toastMsg.text}</span>
        </div>
      )}

      {/* 4. Payment Tender Modal */}
      <PaymentModal
        isOpen={isPaymentOpen}
        grandTotal={getGrandTotal()}
        initialMethod={paymentInitialMethod}
        onClose={() => setIsPaymentOpen(false)}
        onSubmitPayment={handleSubmitCheckout}
      />

      {/* 5. Printable Receipt Modal */}
      {lastTxReceipt && (
        <ReceiptPrint
          isOpen={Boolean(lastTxReceipt)}
          txId={lastTxReceipt.txId}
          items={lastTxReceipt.items}
          subtotal={lastTxReceipt.subtotal}
          discount={lastTxReceipt.discount}
          infaq={lastTxReceipt.infaq}
          grandTotal={lastTxReceipt.grandTotal}
          amountPaid={lastTxReceipt.amountPaid}
          changeAmount={lastTxReceipt.changeAmount}
          paymentMethod={lastTxReceipt.paymentMethod}
          cashierName={authUser?.displayName || authUser?.username || 'Kasir'}
          customerName={lastTxReceipt.customerName}
          member={lastTxReceipt.member}
          onNewTransaction={() => setLastTxReceipt(null)}
        />
      )}

      {/* 6. Hold / Parked Cart Modal */}
      <HoldCartModal
        isOpen={isHoldOpen}
        currentCartItems={cartItems}
        onClose={() => setIsHoldOpen(false)}
        onRecallCart={(recalledItems) => {
          loadCart(recalledItems)
          showToast('Keranjang tertunda dipulihkan!')
        }}
        onHoldSuccess={() => {
          clearCart()
          showToast('Keranjang berhasil diparkir!')
        }}
      />

      {/* 7. Member Modal */}
      <MemberModal
        isOpen={isMemberOpen}
        onClose={() => setIsMemberOpen(false)}
        onSelectMember={(m) => {
          setMember(m)
          showToast(`Member: ${m.name} diterapkan`)
        }}
      />

      {/* E-Trans PPOB Digital Modal */}
      {ENABLE_ETRANS_POS && (
        <ETransModal
          isOpen={isETransOpen}
          onClose={() => setIsETransOpen(false)}
          onAddETrans={handleAddETransToCart}
        />
      )}

      {/* Online Orders (Mobile) Modal for Kasir */}
      {isOnlineOrdersOpen && (
        <div className="fixed inset-0 z-50 bg-slate-900/60 backdrop-blur-xs flex items-center justify-center p-4">
          <div className="bg-slate-50 rounded-2xl w-full max-w-4xl max-h-[88vh] shadow-2xl border border-slate-200 overflow-hidden flex flex-col">
            <div className="px-5 py-3.5 bg-[#8b1538] text-white flex items-center justify-between shrink-0">
              <div className="flex items-center gap-2.5">
                <Smartphone className="w-5 h-5" />
                <div>
                  <h3 className="font-bold text-sm">Pesanan Online (Aplikasi Mobile)</h3>
                  <p className="text-[11px] text-rose-100">
                    Konfirmasi QRIS Shopee, siapkan barang, & update status antar langsung dari kasir
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={() => setIsOnlineOrdersOpen(false)}
                className="p-1.5 rounded-lg bg-white/10 hover:bg-white/20 text-white transition-colors cursor-pointer"
              >
                <X className="w-5 h-5" />
              </button>
            </div>
            <div className="p-4 overflow-y-auto no-scrollbar flex-1">
              <OnlineOrdersManager />
            </div>
          </div>
        </div>
      )}

      {/* Manager Price Override Approval Modal */}
      {overrideTarget && (
        <div className="fixed inset-0 z-50 bg-slate-900/60 backdrop-blur-xs flex items-center justify-center p-4">
          <form
            onSubmit={handleSubmitOverride}
            className="bg-white rounded-2xl w-full max-w-md shadow-2xl border border-slate-200 overflow-hidden"
          >
            <div className="px-5 py-3.5 bg-amber-500 text-slate-950 flex items-center justify-between">
              <div className="flex items-center gap-2">
                <ShieldAlert className="w-5 h-5" />
                <div>
                  <h3 className="font-extrabold text-sm">Approval Override Harga</h3>
                  <p className="text-[11px] font-medium text-amber-950/80">
                    {overrideTarget.product.name}
                  </p>
                </div>
              </div>
              <button
                type="button"
                onClick={() => setOverrideTarget(null)}
                className="p-1 rounded-lg hover:bg-black/10 transition-colors"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-3 text-xs">
              <div className="flex justify-between bg-slate-50 border border-slate-200 rounded-lg px-3 py-2">
                <span className="text-slate-500">Harga Katalog:</span>
                <span className="font-bold text-slate-800">
                  {formatRupiah(overrideTarget.originalPrice ?? overrideTarget.product.price)}
                </span>
              </div>

              <div>
                <label className="block font-bold text-slate-700 mb-1">Harga Baru (Rp)</label>
                <input
                  type="number"
                  min={1}
                  required
                  value={ovrPrice}
                  onChange={(e) => setOvrPrice(e.target.value)}
                  className="w-full px-3 py-2 rounded-lg border border-slate-300 font-mono font-bold focus:outline-none focus:ring-2 focus:ring-amber-500"
                />
              </div>

              <div>
                <label className="block font-bold text-slate-700 mb-1">Alasan Override</label>
                <input
                  type="text"
                  required
                  value={ovrReason}
                  onChange={(e) => setOvrReason(e.target.value)}
                  placeholder="Contoh: Kemasan penyok / diskon khusus jamaah"
                  className="w-full px-3 py-2 rounded-lg border border-slate-300 focus:outline-none focus:ring-2 focus:ring-amber-500"
                />
              </div>

              <div className="grid grid-cols-2 gap-2.5 pt-1">
                <div>
                  <label className="block font-bold text-slate-700 mb-1">Username Manajer/Admin</label>
                  <input
                    type="text"
                    required
                    value={ovrUsername}
                    onChange={(e) => setOvrUsername(e.target.value)}
                    placeholder="admin"
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 focus:outline-none focus:ring-2 focus:ring-amber-500"
                  />
                </div>
                <div>
                  <label className="block font-bold text-slate-700 mb-1">Password / PIN</label>
                  <input
                    type="password"
                    required
                    value={ovrPassword}
                    onChange={(e) => setOvrPassword(e.target.value)}
                    placeholder="••••••"
                    className="w-full px-3 py-2 rounded-lg border border-slate-300 focus:outline-none focus:ring-2 focus:ring-amber-500"
                  />
                </div>
              </div>

              {ovrError && (
                <div className="p-2.5 rounded-lg bg-rose-50 border border-rose-200 text-rose-700 font-semibold flex items-center gap-1.5">
                  <AlertCircle className="w-4 h-4 shrink-0" />
                  <span>{ovrError}</span>
                </div>
              )}

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => setOverrideTarget(null)}
                  className="px-4 py-2 rounded-lg bg-slate-100 hover:bg-slate-200 text-slate-700 font-bold"
                >
                  Batal
                </button>
                <button
                  type="submit"
                  disabled={isOvrSubmitting}
                  className="px-4 py-2 rounded-lg bg-amber-500 hover:bg-amber-600 text-slate-950 font-extrabold flex items-center gap-1.5 disabled:opacity-60"
                >
                  {isOvrSubmitting && <Loader2 className="w-3.5 h-3.5 animate-spin" />}
                  <span>Setujui Override</span>
                </button>
              </div>
            </div>
          </form>
        </div>
      )}

      {/* Keyboard Shortcuts Help Modal (F1) */}
      {isHelpOpen && (
        <div className="fixed inset-0 z-50 bg-slate-900/60 backdrop-blur-xs flex items-center justify-center p-4">
          <div className="bg-white rounded-2xl w-full max-w-md shadow-2xl border border-slate-200 overflow-hidden">
            <div className="px-5 py-3.5 bg-[#8b1538] text-white flex items-center justify-between">
              <div className="flex items-center gap-2">
                <HelpCircle className="w-5 h-5" />
                <h3 className="font-bold text-sm">Pintasan Keyboard Terminal Kasir</h3>
              </div>
              <button
                type="button"
                onClick={() => setIsHelpOpen(false)}
                className="p-1 rounded-lg hover:bg-white/20"
              >
                <X className="w-4 h-4" />
              </button>
            </div>
            <div className="p-5 grid grid-cols-1 gap-2 text-xs">
              {[
                ['F1', 'Tampilkan bantuan pintasan ini'],
                ['F2', 'Fokus kotak pencarian / scan barcode / Planogram'],
                ...(ENABLE_ETRANS_POS ? [['F3', 'Buka layanan digital E-Trans / PPOB']] : []),
                ['F4', 'Pilih / cari data Member'],
                ['F6', 'Buka / Tutup Shift kasir'],
                ['F7', 'Input Kas Masuk (saat shift aktif)'],
                ['F8', 'Parkir / Panggil keranjang (Hold)'],
                ['F9', 'Bayar Tunai (Cash)'],
                ['F10', 'Bayar QRIS'],
                ['Esc', 'Tutup modal / bersihkan pencarian'],
              ].map(([key, desc]) => (
                <div
                  key={key}
                  className="flex items-center justify-between py-1.5 border-b border-slate-100 last:border-0"
                >
                  <span className="text-slate-600">{desc}</span>
                  <kbd className="px-2 py-0.5 rounded bg-slate-100 border border-slate-300 font-mono font-bold text-slate-800">
                    {key}
                  </kbd>
                </div>
              ))}
            </div>
          </div>
        </div>
      )}

      {/* 8. Shift Management Modal */}
      {shiftModalMode && (
        <ShiftModal
          isOpen={Boolean(shiftModalMode)}
          mode={shiftModalMode}
          currentShift={currentShift || null}
          onClose={() => setShiftModalMode(null)}
          onShiftUpdated={() => {
            refetchShift()
            showToast('Data shift kasir berhasil diperbarui')
          }}
          onLogout={handleShiftCloseLogout}
        />
      )}
    </div>
  )
}
