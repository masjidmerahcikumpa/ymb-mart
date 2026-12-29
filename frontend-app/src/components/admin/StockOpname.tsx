import React, { useState } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  fetchStockOpnameSessions,
  createStockOpnameSession,
  fetchStockOpnameSession,
  submitStockOpname,
  applyStockOpname,
  fetchSettings,
} from '@/services/api'
import type { StockOpnameSession, StockOpnameItem } from '@/types/admin'
import { showSuccessAlert, showErrorAlert, showConfirmAlert } from '@/utils/alert'
import {
  ClipboardCheck,
  Plus,
  ArrowLeft,
  Search,
  CheckCircle2,
  Save,
  AlertCircle,
  X,
  Printer,
  CheckCheck,
} from 'lucide-react'

function escHtml(val: unknown): string {
  return String(val ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;')
}

export const StockOpname: React.FC = () => {
  const queryClient = useQueryClient()
  const [activeSessionId, setActiveSessionId] = useState<number | null>(null)
  const [isNewModalOpen, setIsNewModalOpen] = useState(false)
  const [newOpnameDate, setNewOpnameDate] = useState(new Date().toISOString().split('T')[0])
  const [newNotes, setNewNotes] = useState('')

  // Sesi list query
  const { data: sessions = [], isLoading: sessionsLoading } = useQuery({
    queryKey: ['stock-opname-sessions'],
    queryFn: fetchStockOpnameSessions,
  })

  // Sesi detail query
  const { data: sessionDetail, isLoading: detailLoading } = useQuery({
    queryKey: ['stock-opname-detail', activeSessionId],
    queryFn: () => (activeSessionId ? fetchStockOpnameSession(activeSessionId) : null),
    enabled: !!activeSessionId,
  })

  // Local physical quantities state for active session
  const [countedMap, setCountedMap] = useState<Record<number, number | ''>>({})
  const [itemSearch, setItemSearch] = useState('')

  // Synchronize countedMap when sessionDetail loads
  React.useEffect(() => {
    if (sessionDetail && sessionDetail.items) {
      const map: Record<number, number | ''> = {}
      sessionDetail.items.forEach((item: StockOpnameItem) => {
        map[item.product_id] = item.physical_qty != null ? item.physical_qty : ''
      })
      setCountedMap(map)
    }
  }, [sessionDetail])

  // Create Session Mutation
  const createMutation = useMutation({
    mutationFn: createStockOpnameSession,
    onSuccess: (data) => {
      queryClient.invalidateQueries({ queryKey: ['stock-opname-sessions'] })
      queryClient.invalidateQueries({ queryKey: ['pos-products'] })
      setIsNewModalOpen(false)
      setActiveSessionId(data.session_id)
      setNewNotes('')
    },
    onError: (err: Error) => {
      showErrorAlert('Gagal Membuat Sesi', `Gagal membuat sesi opname: ${err.message}`)
    },
  })

  // Submit Draft Mutation
  const submitMutation = useMutation({
    mutationFn: ({ sessionId, items }: { sessionId: number; items: { product_id: number; physical_qty: number }[] }) =>
      submitStockOpname(sessionId, items),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['stock-opname-detail', activeSessionId] })
      queryClient.invalidateQueries({ queryKey: ['stock-opname-sessions'] })
      showSuccessAlert('Sukses', 'Draft hitungan fisik berhasil disimpan!')
    },
    onError: (err: Error) => {
      showErrorAlert('Gagal Menyimpan', `Gagal menyimpan hitungan: ${err.message}`)
    },
  })

  // Apply Opname Mutation
  const applyMutation = useMutation({
    mutationFn: (sessionId: number) => applyStockOpname(sessionId),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['stock-opname-detail', activeSessionId] })
      queryClient.invalidateQueries({ queryKey: ['stock-opname-sessions'] })
      queryClient.invalidateQueries({ queryKey: ['admin-products'] })
      queryClient.invalidateQueries({ queryKey: ['products'] })
      queryClient.invalidateQueries({ queryKey: ['pos-products'] })
      showSuccessAlert('Sukses', 'Stok fisik berhasil diterapkan ke seluruh master produk toko!')
    },
    onError: (err: Error) => {
      showErrorAlert('Gagal Menerapkan', `Gagal menerapkan hasil opname: ${err.message}`)
    },
  })

  const handleCreateSession = (e: React.FormEvent) => {
    e.preventDefault()
    createMutation.mutate({
      opname_date: newOpnameDate,
      notes: newNotes.trim() || 'Pemeriksaan rutin rak toko',
    })
  }

  const handleCountChange = (productId: number, val: string) => {
    const digits = val.replace(/\D/g, '')
    if (!digits) {
      setCountedMap((prev) => ({ ...prev, [productId]: '' }))
      return
    }
    const num = parseInt(digits, 10)
    setCountedMap((prev) => ({
      ...prev,
      [productId]: Number.isFinite(num) && num >= 0 ? Math.min(num, 999_999_999) : '',
    }))
  }

  const handleFillUncountedWithSystem = () => {
    const items = sessionDetail?.items || []
    if (items.length === 0) return
    setCountedMap((prev) => {
      const next = { ...prev }
      items.forEach((item: StockOpnameItem) => {
        if (next[item.product_id] === '' || next[item.product_id] === undefined) {
          next[item.product_id] = item.system_qty
        }
      })
      return next
    })
  }

  const handlePrintOpname = async (sessionId: number) => {
    try {
      const d = await fetchStockOpnameSession(sessionId)
      const session = d.session
      const items = d.items || []

      let storeName = 'BMart'
      let storeAddress = '-'
      let storePhone = ''
      try {
        const sData = await fetchSettings(false)
        storeName = String(sData.store_name || storeName)
        storeAddress = String(sData.store_address || storeAddress)
        storePhone = String(sData.store_phone || '')
      } catch {
        // Fallback to default store metadata if settings fail offline
      }

      const totalItems = items.length
      const countedItems = items.filter((i) => i.physical_qty !== null && i.physical_qty !== undefined).length
      const uncountedItems = totalItems - countedItems
      const matchItems = items.filter(
        (i) => i.physical_qty !== null && i.physical_qty !== undefined && i.difference === 0
      ).length
      const diffMinusItems = items.filter(
        (i) => i.physical_qty !== null && i.physical_qty !== undefined && (i.difference ?? 0) < 0
      ).length
      const diffPlusItems = items.filter(
        (i) => i.physical_qty !== null && i.physical_qty !== undefined && (i.difference ?? 0) > 0
      ).length

      const sumSystem = items.reduce((a, b) => a + (b.system_qty || 0), 0)
      const sumPhysical = items.reduce(
        (a, b) => a + (b.physical_qty !== null && b.physical_qty !== undefined ? b.physical_qty : 0),
        0
      )
      const sumDiff = items.reduce(
        (a, b) => a + (b.difference !== null && b.difference !== undefined ? b.difference : 0),
        0
      )

      const opDate = session.opname_date || (session.created_at ? session.created_at.slice(0, 10) : '-')
      const isClosed = session.status === 'closed'
      const statusLabel = isClosed ? 'SELESAI (CLOSED)' : 'TERBUKA (OPEN)'

      const rowsHtml = items
        .map((item, idx) => {
          let diffText = '-'
          let diffClass = ''
          let statusBadge = '<span class="badge badge-gray">Belum Cek</span>'

          if (item.physical_qty !== null && item.physical_qty !== undefined) {
            const diff = item.difference ?? item.physical_qty - item.system_qty
            if (diff === 0) {
              diffText = '0'
              diffClass = 'diff-zero'
              statusBadge = '<span class="badge badge-green">Cocok</span>'
            } else if (diff > 0) {
              diffText = `+${diff}`
              diffClass = 'diff-plus'
              statusBadge = '<span class="badge badge-blue">Lebih</span>'
            } else {
              diffText = String(diff)
              diffClass = 'diff-minus'
              statusBadge = '<span class="badge badge-red">Kurang</span>'
            }
          }

          const physQty =
            item.physical_qty !== null && item.physical_qty !== undefined
              ? String(item.physical_qty)
              : '<span style="color:#94a3b8;font-style:italic">-</span>'
          return `<tr>
            <td class="text-center">${idx + 1}</td>
            <td class="font-mono">${escHtml(item.barcode || '-')}</td>
            <td class="font-mono">${escHtml(item.planogram || '-')}</td>
            <td style="font-weight:600">${escHtml(item.product_name || item.name || '-')}</td>
            <td>${escHtml(item.category || '-')}</td>
            <td class="text-right font-mono">${item.system_qty}</td>
            <td class="text-right font-mono">${physQty}</td>
            <td class="text-right font-mono ${diffClass}"><b>${diffText}</b></td>
            <td class="text-center">${statusBadge}</td>
          </tr>`
        })
        .join('')

      const printHtml = `<!DOCTYPE html>
<html lang="id">
<head>
  <meta charset="UTF-8">
  <title>Laporan Stock Opname - Sesi #${session.id}</title>
  <style>
    * { box-sizing: border-box; margin: 0; padding: 0; }
    body { font-family: 'Segoe UI', -apple-system, BlinkMacSystemFont, Roboto, Arial, sans-serif; color: #1e293b; background: #f8fafc; padding: 20px; font-size: 11.5px; }
    .no-print { display: flex; justify-content: flex-end; gap: 8px; margin-bottom: 16px; max-width: 1050px; margin-left: auto; margin-right: auto; }
    .btn-action { padding: 8px 16px; border-radius: 6px; font-weight: 600; cursor: pointer; font-size: 12px; border: none; }
    .btn-print { background: #8b1538; color: #fff; }
    .btn-close { background: #e2e8f0; color: #334155; }
    .report-card { max-width: 1050px; margin: 0 auto; background: #fff; border: 1px solid #e2e8f0; border-radius: 8px; padding: 24px 28px; }
    .header { text-align: center; border-bottom: 2px solid #0f172a; padding-bottom: 12px; margin-bottom: 16px; }
    .store-name { font-size: 20px; font-weight: 800; color: #0f172a; text-transform: uppercase; letter-spacing: 0.5px; }
    .store-sub { font-size: 11px; color: #64748b; margin-top: 2px; }
    .doc-title { font-size: 15px; font-weight: 700; color: #1e293b; margin-top: 10px; letter-spacing: 0.5px; }
    .meta-box { display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px 16px; background: #f8fafc; border: 1px solid #e2e8f0; border-radius: 6px; padding: 10px 14px; margin-bottom: 16px; font-size: 11.5px; }
    .meta-row b { color: #475569; display: inline-block; min-width: 105px; }
    .summary-grid { display: grid; grid-template-columns: repeat(6, 1fr); gap: 8px; margin-bottom: 16px; }
    .sum-box { border: 1px solid #e2e8f0; border-radius: 6px; padding: 8px; text-align: center; background: #fff; }
    .sum-title { font-size: 10px; color: #64748b; text-transform: uppercase; font-weight: 600; }
    .sum-val { font-size: 16px; font-weight: 700; margin-top: 2px; }
    .c-green { color: #16a34a; }
    .c-red { color: #dc2626; }
    .c-blue { color: #2563eb; }
    table.data-table { width: 100%; border-collapse: collapse; margin-bottom: 18px; font-size: 11px; }
    table.data-table th { background: #f1f5f9; border: 1px solid #cbd5e1; padding: 7px 6px; font-weight: 700; color: #334155; }
    table.data-table td { border: 1px solid #cbd5e1; padding: 5px 6px; vertical-align: middle; }
    table.data-table tfoot td { background: #f8fafc; font-weight: 700; border: 1px solid #cbd5e1; padding: 6px; }
    .text-center { text-align: center; }
    .text-right { text-align: right; }
    .font-mono { font-family: monospace; }
    .diff-plus { color: #2563eb; }
    .diff-minus { color: #dc2626; }
    .diff-zero { color: #16a34a; }
    .badge { display: inline-block; padding: 2px 6px; border-radius: 4px; font-size: 10px; font-weight: 600; }
    .badge-green { background: #dcfce7; color: #15803d; }
    .badge-red { background: #fee2e2; color: #b91c1c; }
    .badge-blue { background: #dbeafe; color: #1d4ed8; }
    .badge-gray { background: #f1f5f9; color: #64748b; }
    .signatures { display: grid; grid-template-columns: repeat(3, 1fr); gap: 20px; margin-top: 28px; text-align: center; }
    .sig-role { font-size: 11px; font-weight: 600; color: #475569; margin-bottom: 55px; }
    .sig-line { font-size: 11px; font-weight: 700; color: #1e293b; border-bottom: 1px solid #64748b; display: inline-block; min-width: 150px; padding-bottom: 3px; }
    @media print {
      body { background: #fff; padding: 0; }
      .no-print { display: none !important; }
      .report-card { border: none; padding: 0; max-width: 100%; }
      @page { size: A4 landscape; margin: 10mm; }
      table.data-table th { background: #e2e8f0 !important; -webkit-print-color-adjust: exact; print-color-adjust: exact; }
      .sum-box, .badge { -webkit-print-color-adjust: exact; print-color-adjust: exact; }
      tr { page-break-inside: avoid; }
    }
  </style>
</head>
<body>
  <div class="no-print">
    <button class="btn-action btn-print" onclick="window.print()">Cetak Dokumen</button>
    <button class="btn-action btn-close" onclick="window.close()">Tutup</button>
  </div>
  <div class="report-card">
    <div class="header">
      <div class="store-name">${escHtml(storeName)}</div>
      <div class="store-sub">${escHtml(storeAddress)}${storePhone ? ' • Telp: ' + escHtml(storePhone) : ''}</div>
      <div class="doc-title">LAPORAN HASIL STOCK OPNAME</div>
    </div>
    <div class="meta-box">
      <div class="meta-row"><b>No. Sesi:</b> #${session.id}</div>
      <div class="meta-row"><b>Tgl Opname:</b> ${escHtml(opDate)}</div>
      <div class="meta-row"><b>Status Sesi:</b> ${statusLabel}</div>
      <div class="meta-row"><b>Petugas Buat:</b> ${escHtml(session.created_by || '-')}</div>
      <div class="meta-row"><b>Waktu Buat:</b> ${escHtml(session.created_at || '-')}</div>
      <div class="meta-row"><b>Selesai:</b> ${escHtml(session.closed_at || (isClosed ? 'Selesai' : 'Belum Ditutup'))}</div>
      <div class="meta-row" style="grid-column: span 3"><b>Catatan:</b> ${escHtml(session.notes || '-')}</div>
    </div>
    <div class="summary-grid">
      <div class="sum-box"><div class="sum-title">Total Produk</div><div class="sum-val">${totalItems}</div></div>
      <div class="sum-box"><div class="sum-title">Sudah Dicek</div><div class="sum-val c-blue">${countedItems}</div></div>
      <div class="sum-box"><div class="sum-title">Belum Dicek</div><div class="sum-val" style="color:#64748b">${uncountedItems}</div></div>
      <div class="sum-box"><div class="sum-title">Stok Cocok</div><div class="sum-val c-green">${matchItems}</div></div>
      <div class="sum-box"><div class="sum-title">Selisih Kurang (-)</div><div class="sum-val c-red">${diffMinusItems}</div></div>
      <div class="sum-box"><div class="sum-title">Selisih Lebih (+)</div><div class="sum-val c-blue">${diffPlusItems}</div></div>
    </div>
    <table class="data-table">
      <thead>
        <tr>
          <th style="width:30px" class="text-center">No</th>
          <th style="width:110px">Barcode</th>
          <th style="width:120px">Planogram</th>
          <th>Nama Produk</th>
          <th style="width:90px">Kategori</th>
          <th style="width:70px" class="text-right">Sistem</th>
          <th style="width:70px" class="text-right">Fisik</th>
          <th style="width:70px" class="text-right">Selisih</th>
          <th style="width:75px" class="text-center">Status</th>
        </tr>
      </thead>
      <tbody>${rowsHtml}</tbody>
      <tfoot>
        <tr>
          <td colspan="5" class="text-right"><b>TOTAL:</b></td>
          <td class="text-right font-mono"><b>${sumSystem}</b></td>
          <td class="text-right font-mono"><b>${sumPhysical}</b></td>
          <td class="text-right font-mono ${sumDiff > 0 ? 'diff-plus' : sumDiff < 0 ? 'diff-minus' : 'diff-zero'}"><b>${sumDiff > 0 ? '+' + sumDiff : sumDiff}</b></td>
          <td class="text-center"><b>${matchItems}/${totalItems} Cocok</b></td>
        </tr>
      </tfoot>
    </table>
    <div class="signatures">
      <div><div class="sig-role">Petugas Opname / Penghitung</div><div class="sig-line">${escHtml(session.created_by || 'Petugas')}</div></div>
      <div><div class="sig-role">Kepala Gudang / Checker</div><div class="sig-line">&nbsp;</div></div>
      <div><div class="sig-role">Penanggung Jawab / Manajer</div><div class="sig-line">&nbsp;</div></div>
    </div>
  </div>
</body>
</html>`

      const win = window.open('', '_blank', 'width=1120,height=780')
      if (!win) {
        showErrorAlert('Popup Diblokir', 'Izinkan popup di browser untuk mencetak laporan stock opname.')
        return
      }
      win.document.open()
      win.document.write(printHtml)
      win.document.close()
    } catch (err) {
      showErrorAlert(
        'Gagal Memuat Laporan',
        err instanceof Error ? err.message : 'Gagal menyiapkan laporan stock opname.'
      )
    }
  }

  const handleSaveDraft = () => {
    if (!activeSessionId) return
    const itemsToSubmit: { product_id: number; physical_qty: number }[] = []
    Object.entries(countedMap).forEach(([pidStr, qty]) => {
      if (qty !== '') {
        itemsToSubmit.push({
          product_id: parseInt(pidStr, 10),
          physical_qty: Number(qty),
        })
      }
    })
    submitMutation.mutate({ sessionId: activeSessionId, items: itemsToSubmit })
  }

  const handleApplyFinal = async () => {
    if (!activeSessionId) return
    const allItems = sessionDetail?.items || []
    const uncountedCount = allItems.filter(
      (item: StockOpnameItem) => countedMap[item.product_id] === '' || countedMap[item.product_id] === undefined
    ).length
    if (uncountedCount > 0) {
      showErrorAlert(
        'Opname Belum Lengkap',
        `Masih ada ${uncountedCount} produk yang belum diisi stok fisiknya. Lengkapi hitungan atau klik "Samakan Kosong = Sistem" terlebih dahulu.`
      )
      return
    }
    const confirmed = await showConfirmAlert({
      title: 'Terapkan Hasil Opname?',
      text: 'PERINGATAN: Stok semua produk di toko akan disesuaikan dengan stok fisik yang dihitung. Tindakan ini tidak dapat dibatalkan.',
      confirmButtonText: 'Ya, Terapkan Stok',
      cancelButtonText: 'Batal',
      icon: 'warning',
    })
    if (!confirmed) return

    const itemsToSubmit: { product_id: number; physical_qty: number }[] = []
    Object.entries(countedMap).forEach(([pidStr, qty]) => {
      if (qty !== '') {
        itemsToSubmit.push({
          product_id: parseInt(pidStr, 10),
          physical_qty: Number(qty),
        })
      }
    })
    if (itemsToSubmit.length > 0) {
      try {
        await submitStockOpname(activeSessionId, itemsToSubmit)
      } catch (err) {
        const msg = err instanceof Error ? err.message : 'Gagal menyimpan hitungan fisik'
        showErrorAlert('Gagal Menyimpan Hitungan', msg)
        return
      }
    }
    applyMutation.mutate(activeSessionId)
  }

  // Filter and sort items in active session (Planogram ascending, empty last, then Name)
  const filteredItems = (sessionDetail?.items || [])
    .filter((item: StockOpnameItem) => {
      if (!itemSearch) return true
      const q = itemSearch.toLowerCase()
      const name = (item.product_name || item.name || '').toLowerCase()
      const plano = (item.planogram || '').toLowerCase()
      const sku = (item.product_sku || item.sku || '').toLowerCase()
      const barcode = (item.barcode || '').toLowerCase()
      return name.includes(q) || plano.includes(q) || sku.includes(q) || barcode.includes(q)
    })
    .slice()
    .sort((a: StockOpnameItem, b: StockOpnameItem) => {
      const pa = (a.planogram || '').trim()
      const pb = (b.planogram || '').trim()
      if (pa && !pb) return -1
      if (!pa && pb) return 1
      if (pa !== pb) return pa.localeCompare(pb)
      return (a.product_name || a.name || '').localeCompare(b.product_name || b.name || '')
    })

  // ================= VIEW: DETAIL SESI AKTIF =================
  if (activeSessionId) {
    const isSessionOpen = sessionDetail?.session?.status === 'open'
    const uncountedCount = (sessionDetail?.items || []).filter(
      (item: StockOpnameItem) => countedMap[item.product_id] === '' || countedMap[item.product_id] === undefined
    ).length

    return (
      <div className="space-y-4">
        {/* Detail Header */}
        <div className="bg-white p-4 rounded-xl border border-slate-200 shadow-xs flex flex-wrap items-center justify-between gap-4">
          <div className="flex items-center gap-3">
            <button
              onClick={() => setActiveSessionId(null)}
              className="p-2 hover:bg-slate-100 rounded-lg text-slate-600 transition-colors"
            >
              <ArrowLeft className="w-5 h-5" />
            </button>
            <div>
              <div className="flex items-center gap-2">
                <h3 className="font-bold text-sm text-slate-800">
                  Sesi Opname #{activeSessionId} ({sessionDetail?.session?.opname_date || '...'})
                </h3>
                <span
                  className={`px-2 py-0.5 rounded-full text-[10px] font-bold ${
                    isSessionOpen ? 'bg-emerald-100 text-emerald-800' : 'bg-slate-200 text-slate-700'
                  }`}
                >
                  {isSessionOpen ? 'SEDANG BERJALAN' : 'SELESAI (CLOSED)'}
                </span>
              </div>
              <p className="text-xs text-slate-400">
                {sessionDetail?.session?.notes || 'Tidak ada catatan'} • Oleh: {sessionDetail?.session?.created_by || 'Admin'}
              </p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            <button
              type="button"
              onClick={() => handlePrintOpname(activeSessionId)}
              className="flex items-center gap-1.5 px-3.5 py-2 border border-slate-300 hover:bg-slate-50 text-slate-700 rounded-lg text-xs font-bold transition-colors cursor-pointer"
            >
              <Printer className="w-4 h-4 text-slate-600" />
              <span>Cetak Laporan</span>
            </button>
            {isSessionOpen && uncountedCount > 0 && (
              <button
                type="button"
                onClick={handleFillUncountedWithSystem}
                className="flex items-center gap-1.5 px-3.5 py-2 bg-amber-50 hover:bg-amber-100 text-amber-800 border border-amber-200 rounded-lg text-xs font-bold transition-colors cursor-pointer"
                title="Isi otomatis semua produk yang belum dihitung dengan nilai stok sistem"
              >
                <CheckCheck className="w-4 h-4" />
                <span>Samakan Kosong = Sistem ({uncountedCount})</span>
              </button>
            )}
            {isSessionOpen && (
              <>
                <button
                  onClick={handleSaveDraft}
                  disabled={submitMutation.isPending}
                  className="flex items-center gap-1.5 px-4 py-2 border border-slate-300 hover:bg-slate-50 text-slate-700 rounded-lg text-xs font-bold transition-colors cursor-pointer"
                >
                  <Save className="w-4 h-4 text-slate-500" />
                  <span>{submitMutation.isPending ? 'Menyimpan...' : 'Simpan Hitungan'}</span>
                </button>
                <button
                  onClick={handleApplyFinal}
                  disabled={applyMutation.isPending}
                  className="flex items-center gap-1.5 px-4 py-2 bg-emerald-600 hover:bg-emerald-700 text-white rounded-lg text-xs font-bold transition-colors shadow-xs cursor-pointer"
                >
                  <CheckCircle2 className="w-4 h-4" />
                  <span>{applyMutation.isPending ? 'Menerapkan...' : 'Terapkan Stok ke Toko'}</span>
                </button>
              </>
            )}
          </div>
        </div>

        {/* Search Bar for Opname Items */}
        <div className="bg-white p-3 rounded-xl border border-slate-200 shadow-xs flex items-center gap-3">
          <div className="relative flex-1">
            <Search className="w-4 h-4 text-slate-400 absolute left-3 top-1/2 -translate-y-1/2" />
            <input
              type="text"
              placeholder="Scan barcode atau ketik nama produk / Planogram..."
              value={itemSearch}
              onChange={(e) => setItemSearch(e.target.value)}
              className="w-full pl-9 pr-3 py-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
            />
          </div>
          <span className="text-xs text-slate-500 font-medium">
            {filteredItems.length} dari {sessionDetail?.items?.length || 0} produk
          </span>
        </div>

        {/* Items Table */}
        <div className="bg-white rounded-xl border border-slate-200 shadow-xs overflow-hidden">
          <div className="overflow-x-auto">
            <table className="w-full text-left text-xs">
              <thead className="bg-slate-50 text-slate-600 font-bold border-b border-slate-200 text-[11px] uppercase">
                <tr>
                  <th className="py-3 px-3">Produk</th>
                  <th className="py-3 px-3">Planogram / Barcode</th>
                  <th className="py-3 px-3">Kategori</th>
                  <th className="py-3 px-3 text-center">Stok Sistem</th>
                  <th className="py-3 px-3 text-center">Stok Fisik Rak</th>
                  <th className="py-3 px-3 text-center">Selisih</th>
                </tr>
              </thead>
              <tbody className="divide-y divide-slate-100">
                {detailLoading ? (
                  <tr>
                    <td colSpan={6} className="py-8 text-center text-slate-400">
                      Memuat daftar produk opname...
                    </td>
                  </tr>
                ) : filteredItems.length === 0 ? (
                  <tr>
                    <td colSpan={6} className="py-8 text-center text-slate-400">
                      Tidak ada produk ditemukan.
                    </td>
                  </tr>
                ) : (
                  filteredItems.map((item: StockOpnameItem) => {
                    const currentCount = countedMap[item.product_id]
                    const hasCount = currentCount !== '' && currentCount !== undefined
                    const diff = hasCount ? (currentCount as number) - item.system_qty : null

                    return (
                      <tr key={item.id} className="hover:bg-slate-50/70 transition-colors">
                        <td className="py-3 px-3 font-semibold text-slate-800">{item.product_name || item.name}</td>
                        <td className="py-3 px-3 font-mono text-slate-600 text-[11px]">
                          <div className="font-semibold text-slate-700">{item.planogram || '-'}</div>
                          {item.barcode && <div className="text-slate-400 text-[10px]">{item.barcode}</div>}
                        </td>
                        <td className="py-3 px-3">
                          <span className="px-2 py-0.5 rounded-full text-[10px] bg-slate-100 text-slate-600">
                            {item.category}
                          </span>
                        </td>
                        <td className="py-3 px-3 text-center font-bold text-slate-600">
                          {item.system_qty} {item.unit || 'pcs'}
                        </td>
                        <td className="py-3 px-3 text-center">
                          {isSessionOpen ? (
                            <input
                              type="text"
                              inputMode="numeric"
                              placeholder="-"
                              value={currentCount === undefined || currentCount === '' ? '' : String(currentCount)}
                              onChange={(e) => handleCountChange(item.product_id, e.target.value)}
                              className="w-20 text-center py-1.5 px-2 bg-slate-50 border border-slate-300 rounded-lg font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                            />
                          ) : (
                            <span className="font-bold text-slate-800">
                              {item.physical_qty != null ? item.physical_qty : '-'}
                            </span>
                          )}
                        </td>
                        <td className="py-3 px-3 text-center">
                          {diff !== null ? (
                            <span
                              className={`font-bold px-2 py-0.5 rounded-full text-[11px] ${
                                diff === 0
                                  ? 'bg-slate-100 text-slate-600'
                                  : diff < 0
                                  ? 'bg-red-100 text-red-700'
                                  : 'bg-emerald-100 text-emerald-700'
                              }`}
                            >
                              {diff > 0 ? `+${diff}` : diff}
                            </span>
                          ) : (
                            <span className="text-slate-400 text-[11px]">Belum dihitung</span>
                          )}
                        </td>
                      </tr>
                    )
                  })
                )}
              </tbody>
            </table>
          </div>
        </div>
      </div>
    )
  }

  // ================= VIEW: LIST SESI OPNAME =================
  return (
    <div className="space-y-4">
      {/* Header Banner */}
      <div className="bg-white p-4 rounded-xl border border-slate-200 shadow-xs flex items-center justify-between">
        <div>
          <h3 className="font-bold text-sm text-slate-800 flex items-center gap-2">
            <ClipboardCheck className="w-5 h-5 text-[#8b1538]" />
            <span>Manajemen Stock Opname Fisik</span>
          </h3>
          <p className="text-xs text-slate-400">
            Rekonsiliasi dan verifikasi stok fisik rak toko vs database sistem POS
          </p>
        </div>
        <button
          onClick={() => setIsNewModalOpen(true)}
          className="flex items-center gap-2 px-4 py-2 bg-[#8b1538] hover:bg-[#a31a43] text-white rounded-lg text-xs font-bold transition-colors shadow-xs"
        >
          <Plus className="w-4 h-4" />
          <span>Buat Sesi Opname Baru</span>
        </button>
      </div>

      {/* Sesi List Table */}
      <div className="bg-white rounded-xl border border-slate-200 shadow-xs overflow-hidden">
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-50 text-slate-600 font-bold border-b border-slate-200 text-[11px] uppercase tracking-wider">
              <tr>
                <th className="py-3 px-3">Sesi ID</th>
                <th className="py-3 px-3">Tanggal Pelaksanaan</th>
                <th className="py-3 px-3">Catatan / Keterangan</th>
                <th className="py-3 px-3">Petugas</th>
                <th className="py-3 px-3 text-center">Progress Hitung</th>
                <th className="py-3 px-3 text-center">Item Selisih</th>
                <th className="py-3 px-3 text-center">Status</th>
                <th className="py-3 px-3 text-right">Aksi</th>
              </tr>
            </thead>
            <tbody className="divide-y divide-slate-100">
              {sessionsLoading ? (
                <tr>
                  <td colSpan={8} className="py-8 text-center text-slate-400">
                    Memuat riwayat sesi opname...
                  </td>
                </tr>
              ) : sessions.length === 0 ? (
                <tr>
                  <td colSpan={8} className="py-8 text-center text-slate-400">
                    Belum ada sesi stock opname. Buat sesi baru untuk mulai menghitung stok fisik rak toko.
                  </td>
                </tr>
              ) : (
                sessions.map((s: StockOpnameSession) => {
                  const isOpen = s.status === 'open'
                  return (
                    <tr key={s.id} className="hover:bg-slate-50/70 transition-colors">
                      <td className="py-3 px-3 font-mono font-bold text-slate-800">#{s.id}</td>
                      <td className="py-3 px-3 font-medium text-slate-700">{s.opname_date}</td>
                      <td className="py-3 px-3 text-slate-600">{s.notes || '-'}</td>
                      <td className="py-3 px-3 text-slate-600">{s.created_by}</td>
                      <td className="py-3 px-3 text-center font-medium">
                        {s.counted_items} / {s.total_items}
                      </td>
                      <td className="py-3 px-3 text-center">
                        <span
                          className={`font-bold px-2 py-0.5 rounded-full text-[10px] ${
                            s.difference_items > 0 ? 'bg-amber-100 text-amber-800' : 'bg-slate-100 text-slate-600'
                          }`}
                        >
                          {s.difference_items} item
                        </span>
                      </td>
                      <td className="py-3 px-3 text-center">
                        <span
                          className={`px-2 py-0.5 rounded-full text-[10px] font-bold ${
                            isOpen ? 'bg-emerald-100 text-emerald-800' : 'bg-slate-200 text-slate-700'
                          }`}
                        >
                          {isOpen ? 'OPEN' : 'CLOSED'}
                        </span>
                      </td>
                      <td className="py-3 px-3 text-right">
                        <div className="flex items-center justify-end gap-1.5">
                          <button
                            type="button"
                            onClick={() => handlePrintOpname(s.id)}
                            className="inline-flex items-center gap-1 px-2.5 py-1.5 bg-white hover:bg-slate-50 text-slate-700 border border-slate-300 rounded-lg text-xs font-semibold transition-colors cursor-pointer"
                            title="Cetak Laporan Stock Opname"
                          >
                            <Printer className="w-3.5 h-3.5" />
                            <span>Cetak</span>
                          </button>
                          <button
                            onClick={() => setActiveSessionId(s.id)}
                            className="px-3 py-1.5 bg-slate-800 hover:bg-slate-900 text-white rounded-lg text-xs font-semibold transition-colors cursor-pointer"
                          >
                            {isOpen ? 'Input Hitungan →' : 'Lihat Hasil →'}
                          </button>
                        </div>
                      </td>
                    </tr>
                  )
                })
              )}
            </tbody>
          </table>
        </div>
      </div>

      {/* Modal: Buat Sesi Baru */}
      {isNewModalOpen && (
        <div className="fixed inset-0 bg-slate-900/60 backdrop-blur-xs z-50 flex items-center justify-center p-4">
          <div className="bg-white rounded-2xl w-full max-w-md shadow-2xl border border-slate-200 overflow-hidden">
            <div className="px-5 py-4 bg-[#8b1538] text-white flex justify-between items-center">
              <div>
                <h3 className="font-bold text-sm">Buat Sesi Stock Opname Baru</h3>
                <p className="text-xs text-white/80">Kloning snapshot stok sistem saat ini</p>
              </div>
              <button
                onClick={() => setIsNewModalOpen(false)}
                className="p-1 rounded-lg hover:bg-white/20 text-white transition-colors"
              >
                <X className="w-5 h-5" />
              </button>
            </div>

            <form onSubmit={handleCreateSession} className="p-5 space-y-4">
              <div>
                <label className="block text-xs font-bold text-slate-700 mb-1">Tanggal Pelaksanaan *</label>
                <input
                  type="date"
                  required
                  value={newOpnameDate}
                  onChange={(e) => setNewOpnameDate(e.target.value)}
                  className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-medium focus:outline-none focus:border-[#8b1538]"
                />
              </div>

              <div>
                <label className="block text-xs font-bold text-slate-700 mb-1">Catatan Sesi</label>
                <textarea
                  rows={3}
                  placeholder="Misal: Opname bulanan rak sembako & snack..."
                  value={newNotes}
                  onChange={(e) => setNewNotes(e.target.value)}
                  className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
                />
              </div>

              <div className="p-3 bg-amber-50 rounded-xl border border-amber-200 flex gap-2.5 text-xs text-amber-800">
                <AlertCircle className="w-4 h-4 shrink-0 text-amber-600 mt-0.5" />
                <p>
                  Sistem akan merekam stok buku semua produk aktif saat ini sebagai baseline perbandingan fisik.
                </p>
              </div>

              <div className="flex justify-end gap-2 pt-3 border-t border-slate-200">
                <button
                  type="button"
                  onClick={() => setIsNewModalOpen(false)}
                  className="px-4 py-2 border border-slate-200 text-slate-600 rounded-lg text-xs font-semibold hover:bg-slate-50"
                >
                  Batal
                </button>
                <button
                  type="submit"
                  disabled={createMutation.isPending}
                  className="px-5 py-2 bg-[#8b1538] hover:bg-[#a31a43] text-white rounded-lg text-xs font-bold shadow-xs"
                >
                  {createMutation.isPending ? 'Membuat Sesi...' : 'Mulai Sesi Opname'}
                </button>
              </div>
            </form>
          </div>
        </div>
      )}
    </div>
  )
}

