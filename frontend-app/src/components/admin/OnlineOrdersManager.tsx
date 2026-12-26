import React, { useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  fetchOnlineOrders,
  confirmOnlineOrderPayment,
  updateOnlineOrderStatus,
  cancelOnlineOrder,
  type OnlineOrder,
} from '@/services/api'
import { showConfirmAlert, showErrorAlert, showSuccessAlert } from '@/utils/alert'
import {
  Smartphone,
  RefreshCw,
  CheckCircle2,
  Truck,
  PackageCheck,
  XCircle,
  Clock,
  MapPin,
  Store,
  QrCode,
  Phone,
  Loader2,
} from 'lucide-react'

const formatRp = (n: number) => `Rp ${(n || 0).toLocaleString('id-ID')}`

type FilterTab = 'all' | 'verify' | 'active' | 'completed'

export const OnlineOrdersManager: React.FC = () => {
  const queryClient = useQueryClient()
  const [filter, setFilter] = useState<FilterTab>('all')
  const [busyOrderNo, setBusyOrderNo] = useState<string | null>(null)

  const { data: orders = [], isLoading, isFetching, refetch } = useQuery({
    queryKey: ['admin-online-orders'],
    queryFn: fetchOnlineOrders,
    refetchInterval: 10000,
  })

  const confirmPayMutation = useMutation({
    mutationFn: confirmOnlineOrderPayment,
    onSuccess: (res) => {
      queryClient.invalidateQueries({ queryKey: ['admin-online-orders'] })
      queryClient.invalidateQueries({ queryKey: ['admin-stats'] })
      queryClient.invalidateQueries({ queryKey: ['transactions'] })
      queryClient.invalidateQueries({ queryKey: ['daily-report'] })
      queryClient.invalidateQueries({ queryKey: ['products'] })
      queryClient.invalidateQueries({ queryKey: ['pos-products'] })
      showSuccessAlert('Pembayaran Dikonfirmasi', res.message)
    },
    onError: (err: Error) => {
      showErrorAlert('Gagal Konfirmasi', err.message)
    },
    onSettled: () => setBusyOrderNo(null),
  })

  const statusMutation = useMutation({
    mutationFn: ({ orderNo, status }: { orderNo: string; status: string }) =>
      updateOnlineOrderStatus(orderNo, status),
    onSuccess: (res) => {
      queryClient.invalidateQueries({ queryKey: ['admin-online-orders'] })
      showSuccessAlert('Status Diperbarui', res.message)
    },
    onError: (err: Error) => {
      showErrorAlert('Gagal Update Status', err.message)
    },
    onSettled: () => setBusyOrderNo(null),
  })

  const cancelMutation = useMutation({
    mutationFn: cancelOnlineOrder,
    onSuccess: (res) => {
      queryClient.invalidateQueries({ queryKey: ['admin-online-orders'] })
      queryClient.invalidateQueries({ queryKey: ['admin-stats'] })
      queryClient.invalidateQueries({ queryKey: ['transactions'] })
      queryClient.invalidateQueries({ queryKey: ['daily-report'] })
      queryClient.invalidateQueries({ queryKey: ['products'] })
      queryClient.invalidateQueries({ queryKey: ['pos-products'] })
      showSuccessAlert('Pesanan Dibatalkan', res.message)
    },
    onError: (err: Error) => {
      showErrorAlert('Gagal Membatalkan', err.message)
    },
    onSettled: () => setBusyOrderNo(null),
  })

  const handleConfirmPayment = async (order: OnlineOrder) => {
    const ok = await showConfirmAlert({
      title: 'Konfirmasi Pembayaran Masuk?',
      text: `Pastikan dana ${formatRp(order.total_amount)} untuk pesanan ${order.order_no} sudah masuk di Shopee Partner / kas toko. Stok akan otomatis dipotong.`,
      confirmButtonText: 'Ya, Konfirmasi Lunas',
      cancelButtonText: 'Batal',
      icon: 'question',
    })
    if (!ok) return
    setBusyOrderNo(order.order_no)
    confirmPayMutation.mutate(order.order_no)
  }

  const handleSetStatus = async (order: OnlineOrder, nextStatus: string, label: string) => {
    const ok = await showConfirmAlert({
      title: `Ubah Status ke "${label}"?`,
      text: `Pesanan ${order.order_no} (${order.customer_name}) akan diperbarui ke status ${label}.`,
      confirmButtonText: `Ya, ${label}`,
      cancelButtonText: 'Batal',
      icon: 'question',
    })
    if (!ok) return
    setBusyOrderNo(order.order_no)
    statusMutation.mutate({ orderNo: order.order_no, status: nextStatus })
  }

  const handleCancel = async (order: OnlineOrder) => {
    const ok = await showConfirmAlert({
      title: 'Batalkan Pesanan Online?',
      text: `Pesanan ${order.order_no} akan dibatalkan dan alokasi stok dikembalikan.`,
      confirmButtonText: 'Ya, Batalkan',
      cancelButtonText: 'Tutup',
      icon: 'warning',
    })
    if (!ok) return
    setBusyOrderNo(order.order_no)
    cancelMutation.mutate(order.order_no)
  }

  const verifyCount = orders.filter(
    (o) => o.status === 'awaiting_verification' || o.status === 'pending_payment'
  ).length
  const activeCount = orders.filter(
    (o) =>
      o.status === 'paid' ||
      o.status === 'processing' ||
      o.status === 'ready' ||
      o.status === 'delivering'
  ).length

  const filteredOrders = orders.filter((o) => {
    if (filter === 'verify') {
      return o.status === 'awaiting_verification' || o.status === 'pending_payment'
    }
    if (filter === 'active') {
      return (
        o.status === 'paid' ||
        o.status === 'processing' ||
        o.status === 'ready' ||
        o.status === 'delivering'
      )
    }
    if (filter === 'completed') {
      return o.status === 'completed' || o.status === 'cancelled'
    }
    return true
  })

  const renderStatusBadge = (order: OnlineOrder) => {
    switch (order.status) {
      case 'awaiting_verification':
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-amber-100 text-amber-800 border border-amber-200">
            Menunggu Cek Shopee QRIS
          </span>
        )
      case 'pending_payment':
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-slate-100 text-slate-600 border border-slate-200">
            Menunggu Pembayaran
          </span>
        )
      case 'paid':
      case 'processing':
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-blue-100 text-blue-800 border border-blue-200">
            Disiapkan di Toko
          </span>
        )
      case 'ready':
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-teal-100 text-teal-800 border border-teal-200">
            {order.fulfillment_type === 'pickup' ? 'Siap Diambil' : 'Siap Dikirim'}
          </span>
        )
      case 'delivering':
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-indigo-100 text-indigo-800 border border-indigo-200">
            Sedang Diantar Kurir
          </span>
        )
      case 'completed':
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-emerald-100 text-emerald-800 border border-emerald-200">
            Selesai
          </span>
        )
      case 'cancelled':
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-rose-100 text-rose-700 border border-rose-200">
            Dibatalkan
          </span>
        )
      default:
        return (
          <span className="px-2.5 py-1 rounded-full text-[11px] font-bold bg-slate-100 text-slate-700">
            {order.status}
          </span>
        )
    }
  }

  return (
    <div className="space-y-5">
      {/* Header & Refresh */}
      <div className="bg-white rounded-xl border border-slate-200 p-5 flex flex-wrap items-center justify-between gap-4 shadow-xs">
        <div className="flex items-center gap-3">
          <div className="w-10 h-10 rounded-xl bg-[#8b1538] text-white flex items-center justify-center">
            <Smartphone className="w-5 h-5" />
          </div>
          <div>
            <h2 className="text-base font-bold text-slate-800">
              Pesanan Online (Aplikasi Mobile)
            </h2>
            <p className="text-xs text-slate-500">
              Verifikasi QRIS Shopee Merchant dan update status pengantaran untuk peta pembeli.
            </p>
          </div>
        </div>

        <button
          type="button"
          onClick={() => refetch()}
          disabled={isFetching}
          className="px-3.5 py-2 rounded-lg bg-slate-100 hover:bg-slate-200 text-slate-700 text-xs font-bold flex items-center gap-2 transition-colors cursor-pointer"
        >
          <RefreshCw className={`w-3.5 h-3.5 ${isFetching ? 'animate-spin' : ''}`} />
          <span>Muat Ulang</span>
        </button>
      </div>

      {/* Filter Tabs */}
      <div className="flex flex-wrap gap-2">
        {(
          [
            { id: 'all', label: `Semua (${orders.length})` },
            { id: 'verify', label: `Perlu Verifikasi Bayar (${verifyCount})` },
            { id: 'active', label: `Disiapkan / Diantar (${activeCount})` },
            { id: 'completed', label: 'Selesai / Batal' },
          ] as { id: FilterTab; label: string }[]
        ).map((tab) => (
          <button
            key={tab.id}
            type="button"
            onClick={() => setFilter(tab.id)}
            className={`px-3.5 py-2 rounded-lg text-xs font-bold transition-colors cursor-pointer ${
              filter === tab.id
                ? 'bg-[#8b1538] text-white shadow-xs'
                : 'bg-white text-slate-600 border border-slate-200 hover:bg-slate-50'
            }`}
          >
            {tab.label}
          </button>
        ))}
      </div>

      {/* Orders List */}
      {isLoading ? (
        <div className="bg-white rounded-xl border border-slate-200 p-12 text-center text-xs text-slate-400">
          Memuat daftar pesanan online...
        </div>
      ) : filteredOrders.length === 0 ? (
        <div className="bg-white rounded-xl border border-slate-200 p-12 text-center text-xs text-slate-400">
          Belum ada pesanan online pada kategori ini.
        </div>
      ) : (
        <div className="space-y-3">
          {filteredOrders.map((order) => {
            const isBusy = busyOrderNo === order.order_no
            const needsPaymentConfirm =
              order.payment_status !== 'paid' &&
              order.status !== 'cancelled' &&
              order.status !== 'completed'

            return (
              <div
                key={order.order_no}
                className={`bg-white rounded-xl border p-5 shadow-xs space-y-4 ${
                  order.status === 'awaiting_verification'
                    ? 'border-amber-300 ring-1 ring-amber-200'
                    : 'border-slate-200'
                }`}
              >
                {/* Top Row */}
                <div className="flex flex-wrap items-start justify-between gap-3 border-b border-slate-100 pb-3">
                  <div>
                    <div className="flex flex-wrap items-center gap-2">
                      <span className="font-mono font-bold text-sm text-slate-900">
                        {order.order_no}
                      </span>
                      {renderStatusBadge(order)}
                      <span className="px-2 py-0.5 rounded-md text-[10px] font-bold flex items-center gap-1 bg-orange-50 text-orange-700 border border-orange-200">
                        <QrCode className="w-3 h-3" /> QRIS Shopee
                      </span>
                      <span className="px-2 py-0.5 rounded-md text-[10px] font-bold bg-slate-100 text-slate-600 flex items-center gap-1">
                        {order.fulfillment_type === 'pickup' ? (
                          <>
                            <Store className="w-3 h-3" /> Ambil di Toko
                          </>
                        ) : (
                          <>
                            <Truck className="w-3 h-3" /> Antar Kurir
                          </>
                        )}
                      </span>
                    </div>
                    <div className="flex flex-wrap items-center gap-3 mt-1.5 text-xs text-slate-600">
                      <span className="font-bold text-slate-800">{order.customer_name}</span>
                      <span className="flex items-center gap-1 text-slate-500">
                        <Phone className="w-3 h-3" /> {order.customer_phone}
                      </span>
                      <span className="flex items-center gap-1 text-slate-400">
                        <Clock className="w-3 h-3" /> {order.created_at}
                      </span>
                    </div>
                    {order.fulfillment_type === 'delivery' && order.address_text && (
                      <div className="flex items-start gap-1.5 mt-1 text-xs text-slate-500">
                        <MapPin className="w-3.5 h-3.5 text-[#8b1538] shrink-0 mt-0.5" />
                        <span>{order.address_text}</span>
                      </div>
                    )}
                  </div>

                  <div className="text-right">
                    <div className="text-[11px] text-slate-400 font-semibold">Total Tagihan</div>
                    <div className="text-lg font-extrabold text-[#8b1538]">
                      {formatRp(order.total_amount)}
                    </div>
                    <div className="text-[10px] text-slate-400">
                      Status bayar:{' '}
                      <strong className="uppercase text-slate-600">{order.payment_status}</strong>
                    </div>
                  </div>
                </div>

                {/* Items List */}
                {order.items && order.items.length > 0 && (
                  <div className="bg-slate-50 rounded-lg p-3 space-y-1.5">
                    {order.items.map((it, idx) => (
                      <div key={idx} className="flex justify-between text-xs">
                        <span className="text-slate-700">
                          <strong className="text-slate-900">{it.qty}x</strong> {it.product_name}
                          {it.shopper_note ? (
                            <span className="text-slate-400 italic"> ({it.shopper_note})</span>
                          ) : null}
                        </span>
                        <span className="font-semibold text-slate-800">
                          {formatRp(it.subtotal)}
                        </span>
                      </div>
                    ))}
                  </div>
                )}

                {/* Action Buttons */}
                {order.status !== 'completed' && order.status !== 'cancelled' && (
                  <div className="flex flex-wrap items-center gap-2 pt-1">
                    {needsPaymentConfirm && (
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => handleConfirmPayment(order)}
                        className="px-3.5 py-2 rounded-lg bg-emerald-600 hover:bg-emerald-700 text-white text-xs font-bold flex items-center gap-1.5 shadow-xs cursor-pointer disabled:opacity-60"
                      >
                        {isBusy ? (
                          <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        ) : (
                          <CheckCircle2 className="w-3.5 h-3.5" />
                        )}
                        <span>Konfirmasi Lunas (Shopee QRIS)</span>
                      </button>
                    )}

                    {(order.status === 'paid' || order.status === 'processing') && (
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() =>
                          order.fulfillment_type === 'pickup'
                            ? handleSetStatus(order, 'ready', 'Siap Diambil')
                            : handleSetStatus(order, 'delivering', 'Sedang Diantar')
                        }
                        className="px-3.5 py-2 rounded-lg bg-indigo-600 hover:bg-indigo-700 text-white text-xs font-bold flex items-center gap-1.5 shadow-xs cursor-pointer disabled:opacity-60"
                      >
                        <Truck className="w-3.5 h-3.5" />
                        <span>
                          {order.fulfillment_type === 'pickup'
                            ? 'Siap Diambil'
                            : 'Kirim / Sedang Diantar'}
                        </span>
                      </button>
                    )}

                    {(order.status === 'paid' ||
                      order.status === 'processing' ||
                      order.status === 'ready' ||
                      order.status === 'delivering') && (
                      <button
                        type="button"
                        disabled={isBusy}
                        onClick={() => handleSetStatus(order, 'completed', 'Selesai')}
                        className="px-3.5 py-2 rounded-lg bg-[#8b1538] hover:bg-[#70102d] text-white text-xs font-bold flex items-center gap-1.5 shadow-xs cursor-pointer disabled:opacity-60"
                      >
                        <PackageCheck className="w-3.5 h-3.5" />
                        <span>Tandai Selesai</span>
                      </button>
                    )}

                    <button
                      type="button"
                      disabled={isBusy}
                      onClick={() => handleCancel(order)}
                      className="px-3 py-2 rounded-lg bg-rose-50 hover:bg-rose-100 text-rose-700 border border-rose-200 text-xs font-bold flex items-center gap-1.5 ml-auto cursor-pointer disabled:opacity-60"
                    >
                      <XCircle className="w-3.5 h-3.5" />
                      <span>Batalkan</span>
                    </button>
                  </div>
                )}
              </div>
            )
          })}
        </div>
      )}
    </div>
  )
}
