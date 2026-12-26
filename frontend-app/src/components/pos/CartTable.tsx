import React, { useMemo, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Trash2, Plus, Minus, HeartHandshake, User, ShoppingBag, X, Edit3, Percent } from 'lucide-react'
import type { POSCartItem } from '@/types/transaction'
import type { Member } from '@/types/member'
import { fetchSettings } from '@/services/api'
import { formatRupiah } from '@/utils/currency'

interface CartTableProps {
  items: POSCartItem[];
  selectedMember: Member | null;
  infaqAmount: number;
  cartDiscount?: number;
  subtotal: number;
  totalDiscount: number;
  grandTotal: number;
  onUpdateQty: (productId: number, qty: number) => void;
  onUpdateDiscount?: (productId: number, discount: number) => void;
  onUpdateCartDiscount?: (discount: number) => void;
  onRequestOverride?: (item: POSCartItem) => void;
  onRemoveItem: (productId: number) => void;
  onClearCart: () => void;
  onOpenPayment: () => void;
  onOpenHoldModal: () => void;
  onOpenMemberModal: () => void;
  onToggleInfaq: (amount: number) => void;
  onRemoveMember: () => void;
  isShiftOpen?: boolean;
}

export const CartTable: React.FC<CartTableProps> = ({
  items,
  selectedMember,
  infaqAmount,
  cartDiscount = 0,
  subtotal,
  totalDiscount,
  grandTotal,
  onUpdateQty,
  onUpdateDiscount,
  onUpdateCartDiscount,
  onRequestOverride,
  onRemoveItem,
  onClearCart,
  onOpenPayment,
  onOpenHoldModal,
  onOpenMemberModal,
  onToggleInfaq,
  onRemoveMember,
  isShiftOpen = true,
}) => {
  const totalItems = items.reduce((sum, it) => sum + it.qty, 0)
  const [editingDiscountId, setEditingDiscountId] = useState<number | null>(null)
  const [showCartDiscInput, setShowCartDiscInput] = useState(false)

  const { data: settings = {} } = useQuery({
    queryKey: ['system-settings'],
    queryFn: () => fetchSettings(false),
    staleTime: 60000,
  })

  const infaqPresets = useMemo(() => {
    const rawDefault = parseInt(settings['default_infaq'] || '', 10)
    const set = new Set<number>([0, 1000, 2000, 5000])
    if (Number.isFinite(rawDefault) && rawDefault > 0) {
      set.add(rawDefault)
    }
    return Array.from(set).sort((a, b) => a - b)
  }, [settings])

  return (
    <div className="flex-1 flex flex-col h-full bg-white select-none">
      {/* Member Bar */}
      <div className="p-2.5 bg-slate-50 border-b border-slate-200 flex items-center justify-between">
        {selectedMember ? (
          <div className="flex items-center gap-2">
            <div className="w-6 h-6 rounded-full bg-emerald-100 text-emerald-700 flex items-center justify-center font-bold text-xs">
              <User className="w-3.5 h-3.5" />
            </div>
            <div>
              <p className="text-xs font-bold text-slate-800 leading-tight">
                {selectedMember.name} <span className="text-[10px] text-emerald-600 font-semibold uppercase">({selectedMember.tier})</span>
              </p>
              <p className="text-[10px] text-slate-500">Poin: {selectedMember.points} • #{selectedMember.member_id}</p>
            </div>
          </div>
        ) : (
          <button
            type="button"
            onClick={onOpenMemberModal}
            className="flex items-center gap-1.5 text-xs text-slate-600 hover:text-[#8b1538] font-semibold"
          >
            <User className="w-3.5 h-3.5" />
            <span>Pilih Member (F4)</span>
          </button>
        )}

        {selectedMember && (
          <button
            type="button"
            onClick={onRemoveMember}
            className="text-slate-400 hover:text-rose-600 p-1"
            title="Hapus Member"
          >
            <X className="w-3.5 h-3.5" />
          </button>
        )}
      </div>

      {/* Cart Items List */}
      <div className="flex-1 overflow-y-auto no-scrollbar divide-y divide-slate-100">
        {items.length === 0 ? (
          <div className="h-full flex flex-col items-center justify-center text-slate-400 p-6 text-center">
            <ShoppingBag className="w-12 h-12 text-slate-300 stroke-1 mb-2" />
            <p className="text-sm font-semibold text-slate-600">Keranjang Masih Kosong</p>
            <p className="text-xs text-slate-400 mt-1 max-w-[200px]">
              Pindai barcode produk atau klik barang dari katalog di sebelah kiri.
            </p>
          </div>
        ) : (
          items.map((item) => {
            const isPhysical = item.product.id > 0
            return (
              <div key={item.product.id} className="p-3 hover:bg-slate-50/70 transition-colors flex flex-col gap-1.5">
                <div className="flex justify-between items-start gap-1">
                  <div className="flex-1 pr-1 min-w-0">
                    <h4 className="font-semibold text-xs text-slate-800 line-clamp-1">
                      {item.product.name}
                    </h4>
                    <div className="flex flex-wrap items-center gap-1.5 text-[10px] text-slate-400">
                      <span>{formatRupiah(item.price)} / {item.product.unit || 'pcs'}</span>
                      {item.overrideManager && (
                        <span className="px-1 py-0.2 rounded bg-amber-100 text-amber-800 font-bold">
                          OVR @{item.overrideManager}
                        </span>
                      )}
                    </div>
                  </div>
                  <div className="flex items-center gap-0.5 shrink-0">
                    {isPhysical && onRequestOverride && (
                      <button
                        type="button"
                        onClick={() => onRequestOverride(item)}
                        className="text-slate-300 hover:text-amber-600 p-1 transition-colors"
                        title="Override Harga (Approval Manajer)"
                      >
                        <Edit3 className="w-3.5 h-3.5" />
                      </button>
                    )}
                    {onUpdateDiscount && (
                      <button
                        type="button"
                        onClick={() =>
                          setEditingDiscountId((cur) =>
                            cur === item.product.id ? null : item.product.id
                          )
                        }
                        className={`p-1 transition-colors ${
                          item.discount > 0
                            ? 'text-rose-600'
                            : 'text-slate-300 hover:text-rose-600'
                        }`}
                        title="Diskon Item (Rp)"
                      >
                        <Percent className="w-3.5 h-3.5" />
                      </button>
                    )}
                    <button
                      type="button"
                      onClick={() => onRemoveItem(item.product.id)}
                      className="text-slate-300 hover:text-rose-600 p-1 transition-colors"
                      title="Hapus Item"
                    >
                      <Trash2 className="w-3.5 h-3.5" />
                    </button>
                  </div>
                </div>

                {/* Inline Item Discount Editor */}
                {editingDiscountId === item.product.id && onUpdateDiscount && (
                  <div className="flex items-center gap-2 bg-rose-50 border border-rose-200 rounded-lg px-2 py-1 text-[10px]">
                    <span className="font-bold text-rose-700 shrink-0">Diskon (Rp):</span>
                    <input
                      type="number"
                      min={0}
                      max={item.qty * item.price}
                      value={item.discount || ''}
                      onChange={(e) => {
                        const val = parseInt(e.target.value, 10) || 0
                        onUpdateDiscount(item.product.id, val)
                      }}
                      placeholder="0"
                      className="flex-1 bg-white border border-rose-200 rounded px-1.5 py-0.5 text-right font-mono font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>
                )}

                {/* Qty & Line Total Controls */}
                <div className="flex justify-between items-center pt-1">
                  <div className="flex items-center gap-1 bg-slate-100 rounded-lg p-0.5">
                    <button
                      type="button"
                      onClick={() => onUpdateQty(item.product.id, item.qty - 1)}
                      className="w-6 h-6 rounded bg-white text-slate-700 flex items-center justify-center hover:bg-slate-200 transition-colors shadow-xs active:scale-95"
                    >
                      <Minus className="w-3 h-3" />
                    </button>
                    <input
                      type="number"
                      min={1}
                      max={isPhysical && item.product.stock > 0 ? item.product.stock : undefined}
                      value={item.qty}
                      onChange={(e) => {
                        const parsed = parseInt(e.target.value, 10)
                        if (Number.isFinite(parsed) && parsed > 0) {
                          onUpdateQty(item.product.id, parsed)
                        }
                      }}
                      className="w-10 text-center font-bold text-xs text-slate-800 bg-transparent focus:outline-none focus:bg-white rounded"
                    />
                    <button
                      type="button"
                      onClick={() => onUpdateQty(item.product.id, item.qty + 1)}
                      className="w-6 h-6 rounded bg-white text-slate-700 flex items-center justify-center hover:bg-slate-200 transition-colors shadow-xs active:scale-95"
                    >
                      <Plus className="w-3 h-3" />
                    </button>
                  </div>

                  <div className="text-right">
                    {item.discount > 0 && (
                      <span className="text-[10px] text-rose-600 line-through mr-1">
                        {formatRupiah(item.qty * item.price)}
                      </span>
                    )}
                    <span className="font-extrabold text-xs text-slate-900">
                      {formatRupiah(item.subtotal)}
                    </span>
                  </div>
                </div>
              </div>
            )
          })
        )}
      </div>

      {/* Cart Summary & Sticky Checkout Bar */}
      <div className="border-t border-slate-200 bg-slate-50/80 p-3 space-y-2.5">
        {/* Quick Infaq Toggle */}
        <div className="flex items-center justify-between text-xs py-1 border-b border-slate-200 gap-1">
          <div className="flex items-center gap-1.5 text-slate-600 shrink-0">
            <HeartHandshake className="w-3.5 h-3.5 text-rose-600" />
            <span className="font-medium">Infaq</span>
          </div>
          <div className="flex flex-wrap gap-1 justify-end">
            {infaqPresets.map((amt) => (
              <button
                key={amt}
                type="button"
                onClick={() => onToggleInfaq(infaqAmount === amt ? 0 : amt)}
                className={`px-2 py-0.5 rounded text-[10px] font-semibold transition-colors ${
                  infaqAmount === amt && amt > 0
                    ? 'bg-[#8b1538] text-white'
                    : 'bg-white border border-slate-300 text-slate-600 hover:bg-slate-100'
                }`}
              >
                {amt === 0 ? 'Off' : `+${amt >= 1000 ? `${amt / 1000}k` : amt}`}
              </button>
            ))}
          </div>
        </div>

        {/* Optional Cart-Level Discount */}
        {onUpdateCartDiscount && (
          <div className="flex items-center justify-between text-xs">
            <button
              type="button"
              onClick={() => setShowCartDiscInput((v) => !v)}
              className="text-[11px] font-semibold text-slate-600 hover:text-[#8b1538] flex items-center gap-1"
            >
              <Percent className="w-3 h-3" />
              <span>Diskon Keranjang</span>
            </button>
            {showCartDiscInput || cartDiscount > 0 ? (
              <input
                type="number"
                min={0}
                value={cartDiscount || ''}
                onChange={(e) => onUpdateCartDiscount(parseInt(e.target.value, 10) || 0)}
                placeholder="Rp 0"
                className="w-24 px-2 py-0.5 text-right text-xs font-mono font-bold bg-white border border-slate-300 rounded focus:outline-none focus:border-[#8b1538]"
              />
            ) : (
              <span className="text-[10px] text-slate-400">Rp 0</span>
            )}
          </div>
        )}

        {/* Price Breakdown */}
        <div className="space-y-1 text-xs">
          <div className="flex justify-between text-slate-500">
            <span>Subtotal ({totalItems} item)</span>
            <span className="font-semibold text-slate-700">{formatRupiah(subtotal)}</span>
          </div>

          {totalDiscount > 0 && (
            <div className="flex justify-between text-rose-600 font-semibold">
              <span>Diskon</span>
              <span>-{formatRupiah(totalDiscount)}</span>
            </div>
          )}

          {infaqAmount > 0 && (
            <div className="flex justify-between text-emerald-700 font-semibold">
              <span>Infaq Masjid</span>
              <span>+{formatRupiah(infaqAmount)}</span>
            </div>
          )}

          <div className="flex justify-between items-baseline pt-1.5 border-t border-slate-200">
            <span className="font-bold text-slate-800 text-sm">Total Tagihan</span>
            <span className="font-extrabold text-lg text-[#8b1538]">{formatRupiah(grandTotal)}</span>
          </div>
        </div>

        {/* Quick Action Buttons */}
        <div className="flex gap-2 pt-1">
          <button
            type="button"
            onClick={onOpenHoldModal}
            className="flex-1 py-2 bg-white border border-slate-300 hover:bg-slate-100 text-slate-700 font-bold rounded-lg text-xs transition-colors shadow-xs"
          >
            Parkir (F8)
          </button>
          <button
            type="button"
            onClick={onClearCart}
            disabled={items.length === 0}
            className="px-3 py-2 bg-white border border-slate-300 hover:bg-rose-50 hover:text-rose-600 hover:border-rose-300 text-slate-600 rounded-lg text-xs transition-colors disabled:opacity-40 disabled:cursor-not-allowed"
            title="Kosongkan Keranjang"
          >
            <Trash2 className="w-3.5 h-3.5" />
          </button>
        </div>

        {/* Main Tender / Pay Button */}
        <button
          type="button"
          onClick={onOpenPayment}
          disabled={items.length === 0}
          className={`w-full py-3 text-white font-extrabold rounded-xl text-sm transition-all shadow-md active:scale-[0.99] disabled:opacity-50 disabled:cursor-not-allowed flex items-center justify-center gap-2 ${
            !isShiftOpen
              ? 'bg-amber-600 hover:bg-amber-500'
              : 'bg-[#8b1538] hover:bg-[#6b0f2a]'
          }`}
        >
          {!isShiftOpen ? (
            <span>Buka Shift Dahulu untuk Bayar</span>
          ) : (
            <>
              <span>Bayar Sekarang (F9)</span>
              <span className="text-rose-200">•</span>
              <span>{formatRupiah(grandTotal)}</span>
            </>
          )}
        </button>
      </div>
    </div>
  )
}

