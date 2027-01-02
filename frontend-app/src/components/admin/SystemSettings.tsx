import React, { useState, useRef } from 'react'
import { useQuery, useMutation, useQueryClient } from '@tanstack/react-query'
import {
  fetchSettings,
  updateSettings,
  fetchSyncStatus,
  triggerSync,
  downloadBackup,
  uploadRestore,
  checkAppUpdate,
  applyAppUpdate,
  fetchAppUpdateProgress,
  fetchWindowsPrinters,
  testThermalPrinter,
  openCashDrawerDirect,
} from '@/services/api'
import Swal, { showConfirmAlert, showErrorAlert, showSuccessAlert } from '@/utils/alert'
import {
  Settings,
  Cloud,
  RefreshCw,
  Check,
  Store,
  Receipt,
  HeartHandshake,
  Database,
  Download,
  Upload,
  AlertTriangle,
  Percent,
  Coins,
  Bot,
  Loader2,
  CheckCircle2,
  AlertCircle,
  X,
  ArrowUpCircle,
  QrCode,
  Trash2,
  ImagePlus,
  Printer,
} from 'lucide-react'

function classifySyncError(rawError?: string): {
  tone: 'amber' | 'rose'
  message: string
  detail?: string
} | null {
  if (!rawError || !rawError.trim()) return null
  const lower = rawError.toLowerCase()
  const isOffline =
    lower.includes('no such host') ||
    lower.includes('unreachable') ||
    lower.includes('dial tcp') ||
    lower.includes('timeout') ||
    lower.includes('offline') ||
    lower.includes('connection refused') ||
    lower.includes('connection reset') ||
    lower.includes('eof') ||
    lower.includes('dns')
  if (isOffline) {
    return {
      tone: 'amber',
      message:
        'Tidak ada koneksi internet. Data tetap aman tersimpan di PC ini dan akan otomatis tersinkron saat internet kembali.',
    }
  }
  const isAuth =
    lower.includes('401') ||
    lower.includes('unauthorized') ||
    lower.includes('forbidden') ||
    lower.includes('invalid token') ||
    lower.includes('jwt')
  if (isAuth) {
    return {
      tone: 'rose',
      message:
        'Koneksi cloud ditolak (token tidak valid atau kedaluwarsa). Periksa ulang config.json.',
    }
  }
  return {
    tone: 'rose',
    message: 'Kendala sinkronisasi cloud. Data lokal tetap aman.',
    detail: rawError,
  }
}

export const SystemSettings: React.FC = () => {
  const queryClient = useQueryClient()
  const restoreFileInputRef = useRef<HTMLInputElement>(null)

  const { data: settings = {}, isLoading: settingsLoading } = useQuery({
    queryKey: ['system-settings'],
    queryFn: () => fetchSettings(false),
  })

  const { data: syncStatus, isLoading: syncLoading, refetch: refetchSync } = useQuery({
    queryKey: ['sync-status'],
    queryFn: fetchSyncStatus,
    refetchInterval: 15000,
  })

  const {
    data: printerInfo,
    isFetching: printerFetching,
    refetch: refetchPrinters,
  } = useQuery({
    queryKey: ['windows-printers'],
    queryFn: fetchWindowsPrinters,
    retry: false,
    staleTime: 30000,
  })

  const testPrinterMutation = useMutation({
    mutationFn: () =>
      testThermalPrinter({
        printer_name: formData['thermal_printer_name'] || '',
        receipt_logo_data: formData['receipt_logo_data'],
      }),
    onSuccess: (res) => {
      showToast(`Tes cetak ESC/POS berhasil dikirim ke ${res.printer} (${res.bytes} byte)!`)
    },
    onError: (err: Error) => {
      showToast(`Gagal tes cetak ESC/POS: ${err.message}`, 'error')
    },
  })

  const openDrawerMutation = useMutation({
    mutationFn: () => openCashDrawerDirect(formData['thermal_printer_name'] || ''),
    onSuccess: (res) => {
      showToast(`Sinyal buka laci kasir dikirim ke ${res.printer}!`)
    },
    onError: (err: Error) => {
      showToast(`Gagal membuka laci kasir: ${err.message}`, 'error')
    },
  })

  const {
    data: updateInfo,
    isLoading: updateLoading,
    isFetching: updateFetching,
    refetch: refetchUpdate,
  } = useQuery({
    queryKey: ['app-update-check'],
    queryFn: checkAppUpdate,
    retry: false,
    staleTime: 60000,
  })

  const [isApplyingUpdate, setIsApplyingUpdate] = useState(false)

  const [formData, setFormData] = useState<Record<string, string>>({})
  const [isDownloadingBackup, setIsDownloadingBackup] = useState(false)
  const [isRestoring, setIsRestoring] = useState(false)
  const [selectedRestoreFile, setSelectedRestoreFile] = useState<File | null>(null)
  const [isConfirmRestoreOpen, setIsConfirmRestoreOpen] = useState(false)

  // Toast
  const [toastMsg, setToastMsg] = useState<{ text: string; type: 'success' | 'error' } | null>(null)

  const showToast = (text: string, type: 'success' | 'error' = 'success') => {
    setToastMsg({ text, type })
    setTimeout(() => {
      setToastMsg((cur) => (cur?.text === text ? null : cur))
    }, 3500)
  }

  // Initialize formData when settings load
  React.useEffect(() => {
    if (settings) {
      setFormData(settings)
    }
  }, [settings])

  const saveSettingsMutation = useMutation({
    mutationFn: updateSettings,
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['system-settings'] })
      queryClient.invalidateQueries({ queryKey: ['system-settings-ads'] })
      queryClient.invalidateQueries({ queryKey: ['pos-products'] })
      queryClient.invalidateQueries({ queryKey: ['ai-restock-candidates'] })
      showToast('Pengaturan toko berhasil disimpan & disinkronkan!')
    },
    onError: (err: Error) => {
      showToast(`Gagal menyimpan pengaturan: ${err.message}`, 'error')
    },
  })

  const triggerSyncMutation = useMutation({
    mutationFn: triggerSync,
    onSuccess: (res) => {
      refetchSync()
      queryClient.invalidateQueries({ queryKey: ['admin-products'] })
      queryClient.invalidateQueries({ queryKey: ['products'] })
      queryClient.invalidateQueries({ queryKey: ['pos-products'] })
      queryClient.invalidateQueries({ queryKey: ['users'] })
      queryClient.invalidateQueries({ queryKey: ['categories'] })
      showToast(res?.message || 'Sinkronisasi cloud Turso selesai!')
    },
    onError: (err: Error) => {
      refetchSync()
      showToast(`Gagal sinkronisasi: ${err.message}`, 'error')
    },
  })

  const handleChange = (key: string, value: string) => {
    setFormData((prev) => ({ ...prev, [key]: value }))
  }

  const handleQrisImageUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (!file) return
    if (!file.type.startsWith('image/')) {
      showToast('File harus berupa gambar (PNG/JPG/WEBP)', 'error')
      return
    }
    const reader = new FileReader()
    reader.onload = () => {
      const img = new window.Image()
      img.onload = () => {
        const maxDim = 520
        let w = img.width
        let h = img.height
        if (w > maxDim || h > maxDim) {
          if (w > h) {
            h = Math.round((h * maxDim) / w)
            w = maxDim
          } else {
            w = Math.round((w * maxDim) / h)
            h = maxDim
          }
        }
        const canvas = document.createElement('canvas')
        canvas.width = w
        canvas.height = h
        const ctx = canvas.getContext('2d')
        if (ctx) {
          ctx.fillStyle = '#FFFFFF'
          ctx.fillRect(0, 0, w, h)
          ctx.drawImage(img, 0, 0, w, h)
          const dataUrl = canvas.toDataURL('image/jpeg', 0.85)
          handleChange('qris_image_data', dataUrl)
          showToast('Gambar QRIS dimuat. Klik "Simpan Perubahan" di bawah untuk menyimpan ke server!')
        }
      }
      img.src = String(reader.result || '')
    }
    reader.readAsDataURL(file)
    e.target.value = ''
  }

  const handleReceiptLogoUpload = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (!file) return
    if (!file.type.startsWith('image/')) {
      showToast('File harus berupa gambar (PNG/JPG/WEBP)', 'error')
      return
    }
    const reader = new FileReader()
    reader.onload = () => {
      const img = new window.Image()
      img.onload = () => {
        const maxW = 220
        const maxH = 100
        let w = img.width
        let h = img.height
        const scale = Math.min(maxW / w, maxH / h, 1)
        w = Math.max(1, Math.round(w * scale))
        h = Math.max(1, Math.round(h * scale))

        const canvas = document.createElement('canvas')
        canvas.width = w
        canvas.height = h
        const ctx = canvas.getContext('2d')
        if (ctx) {
          ctx.fillStyle = '#FFFFFF'
          ctx.fillRect(0, 0, w, h)
          ctx.drawImage(img, 0, 0, w, h)

          // Optimize to high-contrast monochrome for crisp 58mm thermal printing
          const imageData = ctx.getImageData(0, 0, w, h)
          const d = imageData.data
          for (let i = 0; i < d.length; i += 4) {
            const lum = 0.299 * d[i] + 0.587 * d[i + 1] + 0.114 * d[i + 2]
            const boosted = lum < 150 ? 0 : lum > 220 ? 255 : Math.round(((lum - 150) * 255) / 70)
            d[i] = boosted
            d[i + 1] = boosted
            d[i + 2] = boosted
            d[i + 3] = 255
          }
          ctx.putImageData(imageData, 0, 0)

          let dataUrl = canvas.toDataURL('image/png')
          if (dataUrl.length > 55000) {
            dataUrl = canvas.toDataURL('image/jpeg', 0.8)
          }
          handleChange('receipt_logo_data', dataUrl)
          showToast('Logo struk dioptimalkan untuk thermal 58mm. Klik "Simpan Semua Pengaturan" untuk menerapkan!')
        }
      }
      img.src = String(reader.result || '')
    }
    reader.readAsDataURL(file)
    e.target.value = ''
  }

  const handleSave = (e: React.FormEvent) => {
    e.preventDefault()
    saveSettingsMutation.mutate(formData)
  }

  // Backup Download Handler
  const handleDownloadBackup = async () => {
    try {
      setIsDownloadingBackup(true)
      const blob = await downloadBackup()
      const url = window.URL.createObjectURL(blob)
      const a = document.createElement('a')
      a.href = url
      const timestamp = new Date().toISOString().replace(/[:.]/g, '-').slice(0, 19)
      a.download = `ymb_mart_backup_${timestamp}.db`
      document.body.appendChild(a)
      a.click()
      window.URL.revokeObjectURL(url)
      document.body.removeChild(a)
      showToast('File backup database SQLite berhasil diunduh!')
    } catch (err: unknown) {
      showToast(err instanceof Error ? err.message : 'Gagal mengunduh backup', 'error')
    } finally {
      setIsDownloadingBackup(false)
    }
  }

  // Restore File Selection Handler
  const handleRestoreFileChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0]
    if (!file) return
    if (!file.name.endsWith('.db') && !file.name.endsWith('.sqlite')) {
      showToast('Format file harus berupa file database SQLite (.db atau .sqlite)', 'error')
      if (restoreFileInputRef.current) restoreFileInputRef.current.value = ''
      return
    }
    setSelectedRestoreFile(file)
    setIsConfirmRestoreOpen(true)
  }

  // Execute App Self-Update Handler
  const handleInstallUpdate = async () => {
    if (!updateInfo?.update_available || !updateInfo.can_self_update) return

    const sizeMB = updateInfo.size ? `${(updateInfo.size / 1024 / 1024).toFixed(1)} MB` : ''
    const syncWarning =
      updateInfo.pending_sync > 0
        ? ` Masih ada ${updateInfo.pending_sync} antrean sinkronisasi lokal (database SQLite tetap aman tidak terhapus).`
        : ''

    const confirmed = await showConfirmAlert({
      title: `Update ke Versi v${updateInfo.latest_version}?`,
      text: `Aplikasi akan mengunduh file pembaruan${sizeMB ? ` (${sizeMB})` : ''}, memverifikasi keamanan SHA256, dan restart otomatis.${syncWarning}`,
      confirmButtonText: 'Unduh & Update Sekarang',
      cancelButtonText: 'Nanti Saja',
      icon: 'info',
    })
    if (!confirmed) return

    setIsApplyingUpdate(true)
    Swal.fire({
      title: 'Mengunduh Pembaruan...',
      html: 'Menyiapkan versi terbaru dari GitHub Releases. Jangan tutup aplikasi.',
      allowOutsideClick: false,
      allowEscapeKey: false,
      didOpen: () => {
        Swal.showLoading()
      },
      customClass: {
        popup: 'rounded-2xl shadow-2xl font-sans text-slate-800',
      },
    })

    let progressTimer: ReturnType<typeof setInterval> | null = null
    const stopProgressPolling = () => {
      if (progressTimer !== null) {
        clearInterval(progressTimer)
        progressTimer = null
      }
    }

    try {
      progressTimer = setInterval(async () => {
        try {
          const prog = await fetchAppUpdateProgress()
          if (prog.stage === 'verifying') {
            Swal.update({
              html: 'Memverifikasi keamanan file (SHA256 & tanda tangan Windows PE)...',
            })
          } else if (prog.stage === 'restarting') {
            Swal.update({
              title: 'Memulai Ulang Server...',
              html: 'File terverifikasi. Menunggu server POS aktif kembali...',
            })
          } else if (prog.stage === 'downloading') {
            const dlMB = (prog.downloaded_bytes / 1024 / 1024).toFixed(1)
            const totMB = prog.total_bytes > 0 ? (prog.total_bytes / 1024 / 1024).toFixed(1) : '?'
            const attemptTxt =
              prog.attempt > 1 ? ` • Coba ulang ${prog.attempt}/${prog.max_attempts}` : ''
            Swal.update({
              html: `Mengunduh: <b>${dlMB} MB / ${totMB} MB (${prog.percent}%)</b>${attemptTxt}<br/><span style="font-size:12px;color:#64748b">Otomatis melanjutkan jika koneksi sempat putus. Jangan tutup aplikasi.</span>`,
            })
          }
        } catch {
          // ignore transient poll errors while server restarts
        }
      }, 800)

      await applyAppUpdate()
      stopProgressPolling()
      Swal.update({
        title: 'Memulai Ulang Server...',
        html: 'File terverifikasi. Menunggu server POS aktif kembali...',
      })

      // Give current process time to close socket before polling /health
      await new Promise((r) => setTimeout(r, 1200))

      const targetVer = updateInfo.latest_version.replace(/^v/i, '')
      let restarted = false
      for (let attempt = 0; attempt < 35; attempt++) {
        try {
          const res = await fetch(`/health?t=${Date.now()}`, { cache: 'no-store' })
          if (res.ok) {
            const data = await res.json()
            const runningVer = String(data.version || '').replace(/^v/i, '')
            if (runningVer === targetVer || attempt >= 3) {
              restarted = true
              break
            }
          }
        } catch {
          // Server is restarting; ignore transient connection error
        }
        await new Promise((r) => setTimeout(r, 1200))
      }

      if (restarted) {
        await showSuccessAlert(
          `Berhasil Update ke v${targetVer}!`,
          'Aplikasi BMart telah diperbarui dan siap digunakan.'
        )
        window.location.reload()
      } else {
        await showErrorAlert(
          'Timeout Menunggu Restart',
          'File update sudah terpasang. Jika halaman belum merespons, jalankan ulang ymb-mart.exe secara manual lalu refresh browser.'
        )
      }
    } catch (err: unknown) {
      await showErrorAlert(
        'Gagal Memasang Update',
        err instanceof Error ? err.message : 'Terjadi kesalahan saat mengunduh pembaruan.'
      )
    } finally {
      stopProgressPolling()
      setIsApplyingUpdate(false)
    }
  }

  // Execute Restore Handler
  const handleExecuteRestore = async () => {
    if (!selectedRestoreFile) return
    try {
      setIsRestoring(true)
      const res = await uploadRestore(selectedRestoreFile)
      setIsConfirmRestoreOpen(false)
      setSelectedRestoreFile(null)
      if (restoreFileInputRef.current) restoreFileInputRef.current.value = ''
      showToast(res.message || 'Database berhasil direstore. Muat ulang aplikasi.', 'success')
      setTimeout(() => {
        window.location.reload()
      }, 2000)
    } catch (err: unknown) {
      showToast(err instanceof Error ? err.message : 'Gagal merestore database', 'error')
    } finally {
      setIsRestoring(false)
    }
  }

  return (
    <div className="space-y-6">
      {/* 1. Cloud Sync Status Banner */}
      <div className="bg-white p-5 rounded-xl border border-slate-200 shadow-xs flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <div className="p-3 bg-blue-50 text-blue-600 rounded-xl">
            <Cloud className="w-6 h-6" />
          </div>
          <div>
            <div className="flex items-center gap-2">
              <h3 className="font-bold text-sm text-slate-800">Turso Cloud Sync Engine</h3>
              <span
                className={`px-2 py-0.5 rounded-full text-[10px] font-bold ${
                  syncStatus?.cloud_connected
                    ? 'bg-emerald-100 text-emerald-800'
                    : 'bg-amber-100 text-amber-800'
                }`}
              >
                {syncStatus?.cloud_connected ? 'TERHUBUNG KE TURSO' : 'MODE OFFLINE / STANDALONE'}
              </span>
            </div>
            <p className="text-xs text-slate-400">
              Antrean data tertunda: <span className="font-bold text-slate-700">{syncStatus?.pending_count || 0} entri</span> • Sinkronisasi terakhir: {syncStatus?.last_sync || '-'}
            </p>
            {(() => {
              const syncNotice = classifySyncError(syncStatus?.last_error)
              if (!syncNotice) return null
              return (
                <div
                  className={`mt-2 px-3 py-2 rounded-lg border text-[11px] font-medium ${
                    syncNotice.tone === 'amber'
                      ? 'bg-amber-50 border-amber-200 text-amber-800'
                      : 'bg-rose-50 border-rose-200 text-rose-700'
                  }`}
                >
                  <p>{syncNotice.message}</p>
                  {syncNotice.detail && (
                    <details className="mt-1">
                      <summary className="cursor-pointer text-[10px] underline opacity-80">
                        Detail teknis
                      </summary>
                      <p className="mt-1 font-mono text-[10px] break-all opacity-90">
                        {syncNotice.detail}
                      </p>
                    </details>
                  )}
                </div>
              )
            })()}
          </div>
        </div>

        <button
          type="button"
          onClick={() => triggerSyncMutation.mutate()}
          disabled={triggerSyncMutation.isPending || syncLoading}
          className="flex items-center gap-2 px-4 py-2 bg-slate-900 hover:bg-black text-white rounded-lg text-xs font-bold transition-colors shadow-xs"
        >
          <RefreshCw className={`w-3.5 h-3.5 ${triggerSyncMutation.isPending ? 'animate-spin' : ''}`} />
          <span>{triggerSyncMutation.isPending ? 'Menyinkronkan...' : 'Sinkronkan Sekarang'}</span>
        </button>
      </div>

      {/* 1b. Desktop Application Auto-Update Banner */}
      <div className="bg-white p-5 rounded-xl border border-slate-200 shadow-xs flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-start gap-3">
          <div
            className={`p-3 rounded-xl ${
              updateInfo?.update_available
                ? 'bg-rose-50 text-[#8b1538]'
                : 'bg-slate-100 text-slate-600'
            }`}
          >
            <ArrowUpCircle className="w-6 h-6" />
          </div>
          <div>
            <div className="flex flex-wrap items-center gap-2">
              <h3 className="font-bold text-sm text-slate-800">Pembaruan Aplikasi Desktop (.exe)</h3>
              <span className="px-2 py-0.5 rounded-full text-[10px] font-mono font-bold bg-slate-100 text-slate-700">
                v{updateInfo?.current_version || '2.3.3'}
              </span>
              {updateInfo?.update_available ? (
                <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-emerald-100 text-emerald-800">
                  TERSEDIA v{updateInfo.latest_version}
                </span>
              ) : (
                !updateLoading &&
                updateInfo && (
                  <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-slate-100 text-slate-500">
                    VERSI TERBARU
                  </span>
                )
              )}
            </div>
            <p className="text-xs text-slate-500 mt-0.5">
              {updateLoading
                ? 'Memeriksa ketersediaan pembaruan di GitHub Releases...'
                : updateInfo?.update_available
                ? `Rilis baru v${updateInfo.latest_version}${
                    updateInfo.size ? ` (${(updateInfo.size / 1024 / 1024).toFixed(1)} MB)` : ''
                  }${updateInfo.notes ? ` — ${updateInfo.notes}` : ''}`
                : updateInfo?.reason || 'Aplikasi menggunakan versi terbaru. Database SQLite lokal tetap aman saat update.'}
            </p>
            {updateInfo?.update_available && !updateInfo.can_self_update && updateInfo.reason && (
              <p className="text-[11px] text-amber-700 font-medium mt-1">
                Info: {updateInfo.reason}
              </p>
            )}
          </div>
        </div>

        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => refetchUpdate()}
            disabled={updateFetching || isApplyingUpdate}
            className="flex items-center gap-1.5 px-3.5 py-2 bg-slate-100 hover:bg-slate-200 text-slate-700 rounded-lg text-xs font-bold transition-colors disabled:opacity-50"
          >
            <RefreshCw className={`w-3.5 h-3.5 ${updateFetching ? 'animate-spin' : ''}`} />
            <span>{updateFetching ? 'Mengecek...' : 'Cek Update'}</span>
          </button>

          {updateInfo?.update_available && updateInfo.can_self_update && (
            <button
              type="button"
              onClick={handleInstallUpdate}
              disabled={isApplyingUpdate}
              className="flex items-center gap-1.5 px-4 py-2 bg-[#8b1538] hover:bg-[#a31a43] text-white rounded-lg text-xs font-bold transition-colors shadow-xs disabled:opacity-50"
            >
              <Download className="w-3.5 h-3.5" />
              <span>{isApplyingUpdate ? 'Memperbarui...' : `Update ke v${updateInfo.latest_version}`}</span>
            </button>
          )}
        </div>
      </div>

      {/* 2. Database Backup & Restore Section */}
      <div className="bg-white rounded-xl border border-slate-200 shadow-xs overflow-hidden">
        <div className="px-5 py-4 bg-slate-900 text-white flex items-center justify-between">
          <div className="flex items-center gap-2">
            <Database className="w-4 h-4 text-emerald-400" />
            <h3 className="font-bold text-sm">Cadangan & Pemulihan Database (SQLite Local)</h3>
          </div>
          <span className="text-[11px] text-slate-400 font-mono">ymb-mart.db</span>
        </div>

        <div className="p-6 grid grid-cols-1 md:grid-cols-2 gap-6">
          {/* Download Backup */}
          <div className="p-4 bg-slate-50 border border-slate-200 rounded-xl space-y-3">
            <div className="flex items-center gap-2.5">
              <div className="p-2 bg-emerald-100 text-emerald-700 rounded-lg">
                <Download className="w-4 h-4" />
              </div>
              <div>
                <h4 className="font-bold text-xs text-slate-800">Unduh Cadangan Database (.db)</h4>
                <p className="text-[11px] text-slate-400">
                  Simpan salinan database lengkap (produk, transaksi, member, presensi, stok) ke komputer lokal.
                </p>
              </div>
            </div>

            <button
              type="button"
              onClick={handleDownloadBackup}
              disabled={isDownloadingBackup}
              className="w-full py-2.5 bg-emerald-700 hover:bg-emerald-800 text-white font-bold text-xs rounded-lg transition-colors flex items-center justify-center gap-2 shadow-xs disabled:opacity-50"
            >
              {isDownloadingBackup ? (
                <>
                  <Loader2 className="w-3.5 h-3.5 animate-spin" />
                  <span>Menyiapkan File Backup...</span>
                </>
              ) : (
                <>
                  <Download className="w-3.5 h-3.5" />
                  <span>Download Backup Database Sekarang</span>
                </>
              )}
            </button>
          </div>

          {/* Restore Database */}
          <div className="p-4 bg-slate-50 border border-slate-200 rounded-xl space-y-3">
            <div className="flex items-center gap-2.5">
              <div className="p-2 bg-rose-100 text-[#8b1538] rounded-lg">
                <Upload className="w-4 h-4" />
              </div>
              <div>
                <h4 className="font-bold text-xs text-slate-800">Pulihkan Database dari File (.db)</h4>
                <p className="text-[11px] text-slate-400">
                  Timpa database toko aktif dengan file cadangan SQLite yang telah disimpan sebelumnya.
                </p>
              </div>
            </div>

            <input
              ref={restoreFileInputRef}
              type="file"
              accept=".db,.sqlite"
              onChange={handleRestoreFileChange}
              className="hidden"
            />

            <button
              type="button"
              onClick={() => restoreFileInputRef.current?.click()}
              className="w-full py-2.5 bg-slate-800 hover:bg-slate-900 text-white font-bold text-xs rounded-lg transition-colors flex items-center justify-center gap-2 shadow-xs"
            >
              <Upload className="w-3.5 h-3.5" />
              <span>Pilih File Backup untuk Dipulihkan...</span>
            </button>
          </div>
        </div>
      </div>

      {/* 3. Store Settings Form */}
      <div className="bg-white rounded-xl border border-slate-200 shadow-xs overflow-hidden">
        <div className="px-5 py-4 bg-[#8b1538] text-white flex items-center gap-2">
          <Settings className="w-4 h-4" />
          <h3 className="font-bold text-sm">Konfigurasi Toko, Kebijakan Kas & Thermal Struk</h3>
        </div>

        <form onSubmit={handleSave} className="p-6 space-y-6">
          {settingsLoading ? (
            <div className="py-12 text-center text-xs text-slate-400">Memuat konfigurasi...</div>
          ) : (
            <>
              {/* Store Identity */}
              <div>
                <h4 className="font-bold text-xs text-slate-800 uppercase tracking-wider mb-3 flex items-center gap-1.5">
                  <Store className="w-4 h-4 text-slate-500" />
                  <span>Identitas Toko & Masjid</span>
                </h4>
                <div className="grid grid-cols-1 md:grid-cols-2 gap-4">
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1">Nama Toko *</label>
                    <input
                      type="text"
                      value={formData['store_name'] || 'BMart'}
                      onChange={(e) => handleChange('store_name', e.target.value)}
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-medium focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>

                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1">Nomor Telepon / CS</label>
                    <input
                      type="text"
                      value={formData['store_phone'] || ''}
                      onChange={(e) => handleChange('store_phone', e.target.value)}
                      placeholder="0812-xxxx-xxxx"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>

                  <div className="md:col-span-2">
                    <label className="block text-xs font-bold text-slate-700 mb-1">Alamat Toko / Masjid</label>
                    <input
                      type="text"
                      value={formData['store_address'] || ''}
                      onChange={(e) => handleChange('store_address', e.target.value)}
                      placeholder="Komplek Masjid Baiturrahman, Jl..."
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>

                  <div className="md:col-span-2 grid grid-cols-1 sm:grid-cols-3 gap-4 pt-1">
                    <div>
                      <label className="block text-xs font-bold text-slate-700 mb-1">Latitude Toko (GPS)</label>
                      <input
                        type="text"
                        value={formData['store_lat'] || '-6.4042'}
                        onChange={(e) => handleChange('store_lat', e.target.value)}
                        placeholder="-6.4042"
                        className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-mono focus:outline-none focus:border-[#8b1538]"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-bold text-slate-700 mb-1">Longitude Toko (GPS)</label>
                      <input
                        type="text"
                        value={formData['store_lng'] || '106.8415'}
                        onChange={(e) => handleChange('store_lng', e.target.value)}
                        placeholder="106.8415"
                        className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-mono focus:outline-none focus:border-[#8b1538]"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-bold text-slate-700 mb-1">Maks Radius Antar (km)</label>
                      <input
                        type="number"
                        step="0.1"
                        min="0.5"
                        value={formData['max_delivery_km'] || '2'}
                        onChange={(e) => handleChange('max_delivery_km', e.target.value)}
                        placeholder="2"
                        className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                      />
                    </div>
                  </div>
                </div>
              </div>

              {/* Financial & Operational Policy */}
              <div className="pt-4 border-t border-slate-100">
                <h4 className="font-bold text-xs text-slate-800 uppercase tracking-wider mb-3 flex items-center gap-1.5">
                  <Coins className="w-4 h-4 text-amber-600" />
                  <span>Kebijakan Operasional Kas & Finansial</span>
                </h4>

                <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
                  {/* Default Opening Cash */}
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1 flex items-center gap-1">
                      <span>Modal Awal Kasir Default (Rp)</span>
                    </label>
                    <input
                      type="number"
                      value={formData['opening_cash'] ?? formData['default_opening_cash'] ?? '500000'}
                      onChange={(e) => handleChange('opening_cash', e.target.value)}
                      placeholder="Contoh: 500000"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                    />
                    <p className="text-[10px] text-slate-400 mt-1">
                      Nominal kas laci awal yang disarankan saat kasir membuka shift baru.
                    </p>
                  </div>

                  {/* PPN Rate */}
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1 flex items-center gap-1">
                      <Percent className="w-3 h-3 text-slate-400" />
                      <span>Tarif Pajak PPN (%)</span>
                    </label>
                    <input
                      type="number"
                      min="0"
                      max="100"
                      step="0.5"
                      value={formData['ppn_rate'] || '0'}
                      onChange={(e) => handleChange('ppn_rate', e.target.value)}
                      placeholder="0"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                    />
                    <p className="text-[10px] text-slate-400 mt-1">
                      Persentase pajak PPN (0 jika bebas pajak bagi unit usaha masjid).
                    </p>
                  </div>

                  {/* Low Stock Threshold */}
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1 flex items-center gap-1">
                      <Bot className="w-3 h-3 text-indigo-500" />
                      <span>Threshold Stok Kritis Global (Unit)</span>
                    </label>
                    <input
                      type="number"
                      min="1"
                      value={formData['low_stock_threshold'] ?? formData['ai_stock_threshold'] ?? '10'}
                      onChange={(e) => handleChange('low_stock_threshold', e.target.value)}
                      placeholder="10"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                    />
                    <p className="text-[10px] text-slate-400 mt-1">
                      Batas stok default untuk peringatan restock (jika min_stock produk = 0).
                    </p>
                  </div>

                  {/* E-Trans Admin Fee */}
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1">
                      Biaya Admin E-Trans Default (Rp)
                    </label>
                    <input
                      type="number"
                      min="0"
                      value={formData['etrans_admin_fee'] || '1500'}
                      onChange={(e) => handleChange('etrans_admin_fee', e.target.value)}
                      placeholder="1500"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>

                  {/* Public Presensi URL */}
                  <div className="sm:col-span-2">
                    <label className="block text-xs font-bold text-slate-700 mb-1">
                      URL Publik Presensi QR
                    </label>
                    <input
                      type="text"
                      value={formData['public_presensi_url'] || ''}
                      onChange={(e) => handleChange('public_presensi_url', e.target.value)}
                      placeholder="https://ymb-mart.vercel.app"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-mono focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>

                  {/* Bank Transfer Info */}
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1">Nama Bank Transfer</label>
                    <input
                      type="text"
                      value={formData['bank_name'] || ''}
                      onChange={(e) => handleChange('bank_name', e.target.value)}
                      placeholder="Contoh: Bank Syariah Indonesia (BSI)"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1">No. Rekening</label>
                    <input
                      type="text"
                      value={formData['bank_account_no'] || ''}
                      onChange={(e) => handleChange('bank_account_no', e.target.value)}
                      placeholder="Nomor rekening toko"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-mono focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>
                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1">Atas Nama Rekening</label>
                    <input
                      type="text"
                      value={formData['bank_account_name'] || ''}
                      onChange={(e) => handleChange('bank_account_name', e.target.value)}
                      placeholder="Contoh: DKM Masjid Jami' Baiturrahman"
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
                    />
                  </div>
                </div>
              </div>

              {/* QRIS Merchant ShopeePay Upload */}
              <div className="pt-4 border-t border-slate-100">
                <h4 className="font-bold text-xs text-slate-800 uppercase tracking-wider mb-3 flex items-center gap-1.5">
                  <QrCode className="w-4 h-4 text-[#8b1538]" />
                  <span>QRIS Merchant Toko (ShopeePay / All E-Wallet)</span>
                </h4>
                <div className="grid grid-cols-1 md:grid-cols-2 gap-4 items-start">
                  <div className="space-y-3">
                    <div>
                      <label className="block text-xs font-bold text-slate-700 mb-1">
                        Nama Merchant QRIS
                      </label>
                      <input
                        type="text"
                        value={formData['qris_merchant_name'] || 'BMart (ShopeePay QRIS)'}
                        onChange={(e) => handleChange('qris_merchant_name', e.target.value)}
                        placeholder="BMart (ShopeePay QRIS)"
                        className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
                      />
                    </div>
                    <div>
                      <label className="block text-xs font-bold text-slate-700 mb-1">
                        Upload Gambar QRIS Merchant (PNG/JPG)
                      </label>
                      <input
                        type="file"
                        accept="image/*"
                        onChange={handleQrisImageUpload}
                        className="block w-full text-xs text-slate-600 file:mr-3 file:py-2 file:px-3 file:rounded-lg file:border-0 file:text-xs file:font-bold file:bg-[#8b1538] file:text-white hover:file:bg-[#70102d] cursor-pointer"
                      />
                      <p className="text-[10px] text-slate-400 mt-1">
                        Gambar QRIS ini otomatis muncul di aplikasi mobile saat pembeli memilih metode bayar QRIS. Kasir mengecek uang masuk di aplikasi Shopee Partner lalu klik Konfirmasi Lunas di menu Order Online.
                      </p>
                    </div>
                    {formData['qris_image_data'] && (
                      <button
                        type="button"
                        onClick={() => handleChange('qris_image_data', '')}
                        className="px-3 py-1.5 rounded-lg bg-rose-50 hover:bg-rose-100 text-rose-700 border border-rose-200 text-xs font-bold inline-flex items-center gap-1.5 cursor-pointer"
                      >
                        <Trash2 className="w-3.5 h-3.5" />
                        <span>Hapus Gambar QRIS</span>
                      </button>
                    )}
                  </div>

                  <div className="p-4 bg-slate-50 border border-dashed border-slate-300 rounded-xl flex flex-col items-center justify-center min-h-[170px]">
                    {formData['qris_image_data'] ? (
                      <>
                        <img
                          src={formData['qris_image_data']}
                          alt="Preview QRIS Merchant"
                          className="w-40 h-40 object-contain rounded-lg border border-slate-200 bg-white p-1"
                        />
                        <span className="text-[11px] font-bold text-emerald-700 mt-2">
                          QRIS Merchant Aktif
                        </span>
                      </>
                    ) : (
                      <div className="text-center text-xs text-slate-400 space-y-1">
                        <QrCode className="w-8 h-8 mx-auto text-slate-300" />
                        <p className="font-semibold text-slate-500">Belum ada gambar QRIS</p>
                        <p className="text-[10px]">
                          Upload QRIS Shopee Merchant jika sudah tersedia
                        </p>
                      </div>
                    )}
                  </div>
                </div>
              </div>

              {/* Receipt Logo & Footer */}
              <div className="pt-4 border-t border-slate-100">
                <h4 className="font-bold text-xs text-slate-800 uppercase tracking-wider mb-3 flex items-center gap-1.5">
                  <Receipt className="w-4 h-4 text-slate-500" />
                  <span>Format Cetak Struk Kasir (Thermal Printer 58mm)</span>
                </h4>
                <div className="space-y-4">
                  {/* Direct ESC/POS Windows Thermal Printer Selector */}
                  <div className="p-4 bg-slate-50 border border-slate-200 rounded-xl space-y-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <label className="block text-xs font-bold text-slate-800 flex items-center gap-1.5">
                          <Printer className="w-3.5 h-3.5 text-[#8b1538]" />
                          <span>Printer Thermal Windows (Direct ESC/POS 58mm)</span>
                        </label>
                        <p className="text-[10px] text-slate-500 mt-0.5">
                          Mengirim data RAW langsung ke printer (melewati bug driver Chrome) agar bebas karakter aneh & full lebar kertas 58mm.
                        </p>
                      </div>
                      {!printerInfo?.supported && (
                        <span className="px-2 py-0.5 rounded-full text-[10px] font-bold bg-amber-100 text-amber-800">
                          Mode Cloud: cetak via browser
                        </span>
                      )}
                    </div>

                    <div className="flex flex-wrap items-center gap-2">
                      <select
                        value={formData['thermal_printer_name'] || ''}
                        onChange={(e) => handleChange('thermal_printer_name', e.target.value)}
                        className="flex-1 min-w-[220px] p-2 bg-white border border-slate-300 rounded-lg text-xs font-semibold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                      >
                        <option value="">Mode Browser Chrome (Standar)</option>
                        {(printerInfo?.printers || []).map((p) => (
                          <option key={p} value={p}>
                            {p}
                            {printerInfo?.default_printer === p ? ' (Default Windows)' : ''}
                          </option>
                        ))}
                        {formData['thermal_printer_name'] &&
                          !(printerInfo?.printers || []).includes(formData['thermal_printer_name']) && (
                            <option value={formData['thermal_printer_name']}>
                              {formData['thermal_printer_name']} (Tersimpan)
                            </option>
                          )}
                      </select>

                      <button
                        type="button"
                        onClick={() => refetchPrinters()}
                        disabled={printerFetching}
                        className="px-3 py-2 bg-white hover:bg-slate-100 border border-slate-300 text-slate-700 rounded-lg text-xs font-bold inline-flex items-center gap-1.5 cursor-pointer disabled:opacity-60"
                        title="Scan ulang printer Windows yang terhubung"
                      >
                        <RefreshCw className={`w-3.5 h-3.5 ${printerFetching ? 'animate-spin' : ''}`} />
                        <span>Refresh</span>
                      </button>

                      <button
                        type="button"
                        onClick={() => testPrinterMutation.mutate()}
                        disabled={
                          !printerInfo?.supported ||
                          !formData['thermal_printer_name'] ||
                          testPrinterMutation.isPending
                        }
                        className="px-3.5 py-2 bg-emerald-600 hover:bg-emerald-700 text-white rounded-lg text-xs font-bold inline-flex items-center gap-1.5 shadow-xs cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
                      >
                        {testPrinterMutation.isPending ? (
                          <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        ) : (
                          <Printer className="w-3.5 h-3.5" />
                        )}
                        <span>Tes Cetak ESC/POS</span>
                      </button>

                      <button
                        type="button"
                        onClick={() => openDrawerMutation.mutate()}
                        disabled={
                          !printerInfo?.supported ||
                          !formData['thermal_printer_name'] ||
                          openDrawerMutation.isPending
                        }
                        className="px-3.5 py-2 bg-slate-800 hover:bg-slate-900 text-white rounded-lg text-xs font-bold inline-flex items-center gap-1.5 shadow-xs cursor-pointer disabled:opacity-50 disabled:cursor-not-allowed"
                        title="Kirim sinyal RJ11 (ESC p Pin 2 & Pin 5) untuk membuka laci kasir"
                      >
                        {openDrawerMutation.isPending ? (
                          <Loader2 className="w-3.5 h-3.5 animate-spin" />
                        ) : (
                          <Coins className="w-3.5 h-3.5" />
                        )}
                        <span>Tes Buka Laci</span>
                      </button>
                    </div>

                    <div className="pt-2 border-t border-slate-200/80 flex flex-wrap items-center justify-between gap-2">
                      <div>
                        <label className="block text-[11px] font-bold text-slate-700">
                          Buka Laci Kasir (Cash Drawer RJ11)
                        </label>
                        <p className="text-[10px] text-slate-500">
                          Mengirim sinyal buka laci otomatis lewat printer thermal saat transaksi baru selesai (cetak ulang tidak membuka laci).
                        </p>
                      </div>
                      <select
                        value={formData['thermal_auto_open_drawer'] || 'cash'}
                        onChange={(e) => handleChange('thermal_auto_open_drawer', e.target.value)}
                        className="min-w-[230px] p-1.5 bg-white border border-slate-300 rounded-lg text-xs font-semibold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                      >
                        <option value="cash">Otomatis saat Transaksi Tunai (CASH)</option>
                        <option value="all">Otomatis di Semua Struk Baru (Tunai/QRIS/Transfer)</option>
                        <option value="off">Nonaktif (Manual)</option>
                      </select>
                    </div>
                  </div>

                  {/* Configurable Receipt Logo */}
                  {(() => {
                    const rawReceiptLogo = formData['receipt_logo_data']
                    const activeReceiptLogo =
                      rawReceiptLogo === 'none'
                        ? ''
                        : rawReceiptLogo || '/logo-bmart-thermal.png'

                    return (
                      <div className="grid grid-cols-1 md:grid-cols-2 gap-4 items-start">
                        <div className="space-y-2.5">
                          <div>
                            <label className="block text-xs font-bold text-slate-700 mb-1">
                              Logo Struk (Otomatis Monokrom Thermal)
                            </label>
                            <input
                              type="file"
                              accept="image/*"
                              onChange={handleReceiptLogoUpload}
                              className="block w-full text-xs text-slate-600 file:mr-3 file:py-2 file:px-3 file:rounded-lg file:border-0 file:text-xs file:font-bold file:bg-[#8b1538] file:text-white hover:file:bg-[#70102d] cursor-pointer"
                            />
                            <p className="text-[10px] text-slate-400 mt-1">
                              Otomatis dikompres & dikonversi ke hitam-putih kontras tinggi (maks. 220px) agar ringan dan tajam di printer thermal 58mm (iWare/POS-58).
                            </p>
                          </div>

                          <div className="flex flex-wrap gap-2">
                            <button
                              type="button"
                              onClick={() => handleChange('receipt_logo_data', '/logo-bmart-thermal.png')}
                              className="px-3 py-1.5 rounded-lg bg-slate-100 hover:bg-slate-200 text-slate-700 border border-slate-200 text-xs font-bold inline-flex items-center gap-1.5 cursor-pointer"
                            >
                              <ImagePlus className="w-3.5 h-3.5" />
                              <span>Logo Default BMart</span>
                            </button>
                            <button
                              type="button"
                              onClick={() => handleChange('receipt_logo_data', 'none')}
                              className="px-3 py-1.5 rounded-lg bg-rose-50 hover:bg-rose-100 text-rose-700 border border-rose-200 text-xs font-bold inline-flex items-center gap-1.5 cursor-pointer"
                            >
                              <Trash2 className="w-3.5 h-3.5" />
                              <span>Tanpa Logo (Teks Saja)</span>
                            </button>
                          </div>
                        </div>

                        <div className="p-4 bg-slate-50 border border-dashed border-slate-300 rounded-xl flex flex-col items-center justify-center min-h-[120px]">
                          {activeReceiptLogo ? (
                            <>
                              <div className="bg-white border border-slate-200 rounded-lg px-4 py-2.5 flex items-center justify-center">
                                <img
                                  src={activeReceiptLogo}
                                  alt="Preview Logo Struk"
                                  className="max-h-14 max-w-[180px] object-contain"
                                />
                              </div>
                              <span className="text-[11px] font-bold text-emerald-700 mt-2">
                                Logo Struk Aktif — Siap Cetak 58mm
                              </span>
                            </>
                          ) : (
                            <div className="text-center text-xs text-slate-400 space-y-1">
                              <Receipt className="w-7 h-7 mx-auto text-slate-300" />
                              <p className="font-semibold text-slate-500">Mode Teks Saja (Tanpa Logo)</p>
                              <p className="text-[10px]">
                                Struk hanya mencetak nama toko, alamat & telepon
                              </p>
                            </div>
                          )}
                        </div>
                      </div>
                    )
                  })()}

                  <div>
                    <label className="block text-xs font-bold text-slate-700 mb-1">Pesan Footer Struk</label>
                    <textarea
                      rows={2}
                      value={formData['receipt_footer'] || 'Terima kasih atas kunjungan Anda\nBarakallahu fiikum.'}
                      onChange={(e) => handleChange('receipt_footer', e.target.value)}
                      className="w-full p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs focus:outline-none focus:border-[#8b1538]"
                    />
                    <p className="text-[11px] text-slate-400 mt-1">
                      Teks ini akan dicetak di bagian paling bawah struk thermal belanja pelanggan.
                    </p>
                  </div>
                </div>
              </div>

              {/* Infaq Preset */}
              <div className="pt-4 border-t border-slate-100">
                <h4 className="font-bold text-xs text-slate-800 uppercase tracking-wider mb-3 flex items-center gap-1.5">
                  <HeartHandshake className="w-4 h-4 text-emerald-600" />
                  <span>Preset Infaq Pembangunan Masjid</span>
                </h4>
                <div>
                  <label className="block text-xs font-bold text-slate-700 mb-1">
                    Preset Nilai Infaq Cepat Kasir (Rp)
                  </label>
                  <input
                    type="number"
                    value={formData['default_infaq'] || '1000'}
                    onChange={(e) => handleChange('default_infaq', e.target.value)}
                    className="w-48 p-2 bg-slate-50 border border-slate-200 rounded-lg text-xs font-bold text-slate-800 focus:outline-none focus:border-[#8b1538]"
                  />
                  <p className="text-[11px] text-slate-400 mt-1">
                    Nominal saran tombol infaq cepat saat kasir menyelesaikan transaksi.
                  </p>
                </div>
              </div>

              <div className="flex justify-end pt-4 border-t border-slate-200">
                <button
                  type="submit"
                  disabled={saveSettingsMutation.isPending}
                  className="px-6 py-2.5 bg-[#8b1538] hover:bg-[#a31a43] text-white rounded-lg text-xs font-bold shadow-xs flex items-center gap-2"
                >
                  <Check className="w-4 h-4" />
                  <span>{saveSettingsMutation.isPending ? 'Menyimpan...' : 'Simpan Semua Pengaturan'}</span>
                </button>
              </div>
            </>
          )}
        </form>
      </div>

      {/* 4. Restore Confirmation Modal */}
      {isConfirmRestoreOpen && selectedRestoreFile && (
        <div className="fixed inset-0 bg-slate-900/60 backdrop-blur-xs z-50 flex items-center justify-center p-4">
          <div className="bg-white rounded-2xl w-full max-w-md shadow-2xl border border-slate-200 overflow-hidden">
            <div className="px-5 py-4 bg-rose-700 text-white flex justify-between items-center">
              <div className="flex items-center gap-2">
                <AlertTriangle className="w-5 h-5 text-amber-300" />
                <h4 className="font-bold text-sm">Konfirmasi Pemulihan Database</h4>
              </div>
              <button
                type="button"
                onClick={() => {
                  setIsConfirmRestoreOpen(false)
                  setSelectedRestoreFile(null)
                  if (restoreFileInputRef.current) restoreFileInputRef.current.value = ''
                }}
                className="p-1 rounded-lg hover:bg-white/20 text-white"
              >
                <X className="w-4 h-4" />
              </button>
            </div>

            <div className="p-5 space-y-4">
              <div className="p-3.5 bg-rose-50 border border-rose-200 rounded-xl space-y-2 text-xs text-rose-800">
                <p className="font-bold">⚠️ PERINGATAN KRITIS:</p>
                <p>
                  Memulihkan database dari file <span className="font-mono font-bold text-rose-950">"{selectedRestoreFile.name}"</span> ({(selectedRestoreFile.size / 1024).toFixed(1)} KB) akan <strong>MENGGANTIKAN SELURUH DATA</strong> toko saat ini.
                </p>
                <p className="text-[11px] text-rose-700">
                  Pastikan Anda telah mendownload backup database terbaru sebelum melanjutkan.
                </p>
              </div>

              <div className="flex justify-end gap-2 pt-2">
                <button
                  type="button"
                  onClick={() => {
                    setIsConfirmRestoreOpen(false)
                    setSelectedRestoreFile(null)
                    if (restoreFileInputRef.current) restoreFileInputRef.current.value = ''
                  }}
                  className="px-4 py-2 bg-slate-100 hover:bg-slate-200 text-slate-700 rounded-lg text-xs font-semibold"
                >
                  Batal
                </button>
                <button
                  type="button"
                  onClick={handleExecuteRestore}
                  disabled={isRestoring}
                  className="px-5 py-2 bg-rose-600 hover:bg-rose-700 text-white rounded-lg text-xs font-bold flex items-center gap-1.5 shadow-xs"
                >
                  {isRestoring ? (
                    <>
                      <Loader2 className="w-3.5 h-3.5 animate-spin" />
                      <span>Memulihkan Database...</span>
                    </>
                  ) : (
                    <>
                      <Upload className="w-3.5 h-3.5" />
                      <span>Ya, Pulihkan Sekarang</span>
                    </>
                  )}
                </button>
              </div>
            </div>
          </div>
        </div>
      )}

      {/* 5. Notification Toast */}
      {toastMsg && (
        <div
          className={`fixed bottom-4 right-4 z-50 px-4 py-2.5 rounded-xl shadow-lg border flex items-center gap-2 text-xs font-bold animate-in fade-in slide-in-from-bottom-2 duration-150 ${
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
    </div>
  )
}
