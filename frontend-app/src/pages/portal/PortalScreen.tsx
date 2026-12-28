import React, { useState, useEffect } from 'react'
import { Link } from 'react-router-dom'
import { useQuery } from '@tanstack/react-query'
import { useAuthStore } from '@/stores/useAuthStore'
import { logoutUser, fetchSyncStatus, type AuthScope } from '@/services/api'
import { showConfirmAlert } from '@/utils/alert'
import {
  ShoppingCart,
  LayoutDashboard,
  Monitor,
  UserCheck,
  ArrowRight,
  Database,
  Cloud,
  Clock,
  Sparkles,
  User,
  LogOut,
  LogIn,
} from 'lucide-react'

export const PortalScreen: React.FC = () => {
  const adminSession = useAuthStore((s) => s.adminSession)
  const kasirSession = useAuthStore((s) => s.kasirSession)
  const logout = useAuthStore((s) => s.logout)
  const hasAnySession = Boolean(adminSession || kasirSession)
  const [currentTime, setCurrentTime] = useState<string>(new Date().toLocaleTimeString('id-ID'))

  const { data: healthData } = useQuery<{ status?: string; db?: string; version?: string }>({
    queryKey: ['portal-health'],
    queryFn: async () => {
      const r = await fetch('/health')
      if (!r.ok) throw new Error('health failed')
      return r.json()
    },
    refetchInterval: 30000,
    retry: false,
  })

  const { data: syncStatus } = useQuery({
    queryKey: ['portal-sync-status'],
    queryFn: fetchSyncStatus,
    refetchInterval: 30000,
    retry: false,
  })

  const { data: activeShifts = [] } = useQuery<Array<{ id: number }>>({
    queryKey: ['portal-active-shifts'],
    queryFn: async () => {
      const tok = kasirSession?.token || adminSession?.token || ''
      const r = await fetch('/api/shifts/active', { headers: tok ? { Authorization: tok } : {} })
      if (!r.ok) return []
      const d = await r.json()
      return Array.isArray(d) ? d : []
    },
    enabled: hasAnySession,
    refetchInterval: 30000,
    retry: false,
  })

  useEffect(() => {
    const timer = setInterval(() => {
      setCurrentTime(new Date().toLocaleTimeString('id-ID'))
    }, 1000)
    return () => clearInterval(timer)
  }, [])

  const handleLogout = async (scope: AuthScope) => {
    const label = scope === 'admin' ? 'Administrator' : 'Kasir'
    const confirmed = await showConfirmAlert({
      title: `Konfirmasi Logout ${label}`,
      text: `Keluar dari sesi ${label}? Sesi lainnya tidak terganggu.`,
      confirmButtonText: 'Ya, Keluar',
      cancelButtonText: 'Batal',
      icon: 'question',
    })
    if (confirmed) {
      await logoutUser(scope)
      logout(scope)
    }
  }

  return (
    <div className="min-h-screen bg-[#090d16] text-white font-sans flex flex-col justify-between p-6 sm:p-10 relative overflow-x-hidden selection:bg-[#8b1538] selection:text-white">
      {/* Background Architectural Glow */}
      <div className="absolute top-0 left-1/4 w-96 h-96 bg-[#8b1538]/20 rounded-full blur-3xl pointer-events-none" />
      <div className="absolute bottom-0 right-1/4 w-96 h-96 bg-[#d4af37]/10 rounded-full blur-3xl pointer-events-none" />
      <div className="absolute inset-0 bg-[linear-gradient(rgba(255,255,255,0.02)_1px,transparent_1px),linear-gradient(90deg,rgba(255,255,255,0.02)_1px,transparent_1px)] bg-[size:40px_40px] pointer-events-none" />

      {/* Main Container */}
      <div className="max-w-6xl w-full mx-auto relative z-10 my-auto py-8">
        {/* Top User Status Bar */}
        <div className="flex flex-wrap justify-end gap-2 mb-4">
          {adminSession && (
            <div className="flex items-center gap-2 bg-slate-900/80 border border-[#8b1538]/50 px-3.5 py-1.5 rounded-full text-xs backdrop-blur-md">
              <span className="w-2 h-2 rounded-full bg-emerald-400" />
              <div className="flex items-center gap-1.5">
                <User className="w-3.5 h-3.5 text-rose-400" />
                <span className="text-slate-300 font-medium">
                  {adminSession.user.displayName || adminSession.user.username}
                </span>
                <span className="text-[10px] bg-[#8b1538]/30 px-1.5 py-0.5 rounded text-rose-300 uppercase font-bold">
                  ADMIN
                </span>
              </div>
              <button
                onClick={() => handleLogout('admin')}
                title="Logout Admin"
                className="ml-1 p-1 text-slate-400 hover:text-red-400 transition-colors cursor-pointer"
              >
                <LogOut className="w-3.5 h-3.5" />
              </button>
            </div>
          )}
          {kasirSession && (
            <div className="flex items-center gap-2 bg-slate-900/80 border border-[#d4af37]/40 px-3.5 py-1.5 rounded-full text-xs backdrop-blur-md">
              <span className="w-2 h-2 rounded-full bg-emerald-400" />
              <div className="flex items-center gap-1.5">
                <User className="w-3.5 h-3.5 text-[#d4af37]" />
                <span className="text-slate-300 font-medium">
                  {kasirSession.user.displayName || kasirSession.user.username}
                </span>
                <span className="text-[10px] bg-[#d4af37]/20 px-1.5 py-0.5 rounded text-[#d4af37] uppercase font-bold">
                  KASIR
                </span>
              </div>
              <button
                onClick={() => handleLogout('kasir')}
                title="Logout Kasir"
                className="ml-1 p-1 text-slate-400 hover:text-red-400 transition-colors cursor-pointer"
              >
                <LogOut className="w-3.5 h-3.5" />
              </button>
            </div>
          )}
          {!hasAnySession && (
            <Link
              to="/login"
              target="_blank"
              rel="noopener noreferrer"
              className="flex items-center gap-2 bg-slate-900/80 hover:bg-[#8b1538]/30 border border-slate-700 hover:border-[#8b1538] px-4 py-1.5 rounded-full text-xs font-bold text-slate-300 hover:text-white transition-all backdrop-blur-md"
            >
              <LogIn className="w-3.5 h-3.5 text-[#d4af37]" />
              <span>Login Akun Petugas</span>
            </Link>
          )}
        </div>

        {/* Header */}
        <header className="text-center mb-12">
          {/* Badge */}
          <div className="inline-flex items-center gap-2 px-3.5 py-1.5 rounded-full bg-[#8b1538]/25 border border-[#d4af37]/30 backdrop-blur-md mb-4 shadow-xs">
            <span className="w-2 h-2 rounded-full bg-emerald-400 animate-pulse shadow-[0_0_8px_#22c55e]" />
            <span className="text-[11px] font-bold tracking-widest uppercase text-[#d4af37]">
              Sistem Kasir & Ritel Modern v2.3
            </span>
          </div>

          {/* Title */}
          <div className="flex flex-col items-center justify-center">
            <img
              src="/logo-bmart.png"
              alt="BMart"
              className="h-20 sm:h-24 w-auto mx-auto mb-2 object-contain drop-shadow-lg"
            />
            <h1 className="sr-only">BMart</h1>
          </div>

          <p className="text-xs sm:text-sm text-slate-400 max-w-xl mx-auto mt-3 leading-relaxed">
            Portal terintegrasi kasir POS, backoffice admin & analytics, layar ganda pelanggan, dan sistem presensi staf Masjid Jami' Baiturrahman.
          </p>
        </header>

        {/* 4 Main Portal Cards */}
        <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-5">
          {/* Card 1: Kasir POS */}
          <Link
            to="/kasir"
            target="_blank"
            rel="noopener noreferrer"
            className="group relative bg-slate-900/60 border border-[#d4af37]/20 hover:border-[#d4af37]/60 rounded-2xl p-6 flex flex-col justify-between backdrop-blur-xl transition-all duration-300 hover:-translate-y-1.5 hover:shadow-[0_20px_40px_-15px_rgba(212,175,55,0.15)]"
          >
            <div className="absolute top-0 left-0 right-0 h-1 bg-gradient-to-r from-[#d4af37] to-amber-500 opacity-0 group-hover:opacity-100 transition-opacity rounded-t-2xl" />
            <div>
              <div className="flex items-center justify-between mb-5">
                <div className="w-12 h-12 rounded-xl bg-[#d4af37]/15 border border-[#d4af37]/40 text-[#d4af37] flex items-center justify-center shadow-md group-hover:scale-105 transition-transform">
                  <ShoppingCart className="w-6 h-6" />
                </div>
                <span className="text-[10px] font-black tracking-wider uppercase px-2 py-0.5 rounded bg-white/5 text-slate-400">
                  POS KASIR
                </span>
              </div>
              <h2 className="text-lg font-bold text-white group-hover:text-[#d4af37] transition-colors mb-2">
                Layar Kasir POS
              </h2>
              <p className="text-xs text-slate-400 leading-relaxed mb-6">
                Transaksi cepat, scanner barcode USB/HID, tender tunai, QRIS dinamis, dan cetak struk thermal 58/80mm.
              </p>
            </div>
            <div className="flex items-center gap-2 text-xs font-bold text-[#d4af37] pt-3 border-t border-white/5 group-hover:gap-3 transition-all">
              <span>Buka Layar Kasir</span>
              <ArrowRight className="w-4 h-4 transition-transform group-hover:translate-x-1" />
            </div>
          </Link>

          {/* Card 2: Backoffice Admin */}
          <Link
            to="/admin"
            target="_blank"
            rel="noopener noreferrer"
            className="group relative bg-slate-900/60 border border-[#8b1538]/30 hover:border-[#8b1538] rounded-2xl p-6 flex flex-col justify-between backdrop-blur-xl transition-all duration-300 hover:-translate-y-1.5 hover:shadow-[0_20px_40px_-15px_rgba(139,21,56,0.3)]"
          >
            <div className="absolute top-0 left-0 right-0 h-1 bg-gradient-to-r from-[#8b1538] to-rose-500 opacity-0 group-hover:opacity-100 transition-opacity rounded-t-2xl" />
            <div>
              <div className="flex items-center justify-between mb-5">
                <div className="w-12 h-12 rounded-xl bg-[#8b1538]/20 border border-[#8b1538]/60 text-rose-400 flex items-center justify-center shadow-md group-hover:scale-105 transition-transform">
                  <LayoutDashboard className="w-6 h-6" />
                </div>
                <span className="text-[10px] font-black tracking-wider uppercase px-2 py-0.5 rounded bg-white/5 text-slate-400">
                  BACKOFFICE
                </span>
              </div>
              <h2 className="text-lg font-bold text-white group-hover:text-rose-400 transition-colors mb-2">
                Backoffice Admin
              </h2>
              <p className="text-xs text-slate-400 leading-relaxed mb-6">
                Dashboard omzet real-time, master produk, margin laba, audit stok opname, dan rekap shift kasir.
              </p>
            </div>
            <div className="flex items-center gap-2 text-xs font-bold text-rose-400 pt-3 border-t border-white/5 group-hover:gap-3 transition-all">
              <span>Buka Backoffice</span>
              <ArrowRight className="w-4 h-4 transition-transform group-hover:translate-x-1" />
            </div>
          </Link>

          {/* Card 3: Layar Pelanggan */}
          <Link
            to="/customer"
            target="_blank"
            rel="noopener noreferrer"
            className="group relative bg-slate-900/60 border border-sky-500/20 hover:border-sky-500/60 rounded-2xl p-6 flex flex-col justify-between backdrop-blur-xl transition-all duration-300 hover:-translate-y-1.5 hover:shadow-[0_20px_40px_-15px_rgba(14,165,233,0.2)]"
          >
            <div className="absolute top-0 left-0 right-0 h-1 bg-gradient-to-r from-sky-500 to-cyan-400 opacity-0 group-hover:opacity-100 transition-opacity rounded-t-2xl" />
            <div>
              <div className="flex items-center justify-between mb-5">
                <div className="w-12 h-12 rounded-xl bg-sky-500/15 border border-sky-500/40 text-sky-400 flex items-center justify-center shadow-md group-hover:scale-105 transition-transform">
                  <Monitor className="w-6 h-6" />
                </div>
                <span className="text-[10px] font-black tracking-wider uppercase px-2 py-0.5 rounded bg-white/5 text-slate-400">
                  DUAL SCREEN
                </span>
              </div>
              <h2 className="text-lg font-bold text-white group-hover:text-sky-400 transition-colors mb-2">
                Layar Pelanggan
              </h2>
              <p className="text-xs text-slate-400 leading-relaxed mb-6">
                Dual-screen monitor belanja real-time, scan QRIS dinamis di hadapan pembeli, dan slideshow promo masjid.
              </p>
            </div>
            <div className="flex items-center gap-2 text-xs font-bold text-sky-400 pt-3 border-t border-white/5 group-hover:gap-3 transition-all">
              <span>Buka Customer Display</span>
              <ArrowRight className="w-4 h-4 transition-transform group-hover:translate-x-1" />
            </div>
          </Link>

          {/* Card 4: Presensi Staf */}
          <Link
            to="/presensi"
            target="_blank"
            rel="noopener noreferrer"
            className="group relative bg-slate-900/60 border border-emerald-500/20 hover:border-emerald-500/60 rounded-2xl p-6 flex flex-col justify-between backdrop-blur-xl transition-all duration-300 hover:-translate-y-1.5 hover:shadow-[0_20px_40px_-15px_rgba(16,185,129,0.2)]"
          >
            <div className="absolute top-0 left-0 right-0 h-1 bg-gradient-to-r from-emerald-500 to-teal-400 opacity-0 group-hover:opacity-100 transition-opacity rounded-t-2xl" />
            <div>
              <div className="flex items-center justify-between mb-5">
                <div className="w-12 h-12 rounded-xl bg-emerald-500/15 border border-emerald-500/40 text-emerald-400 flex items-center justify-center shadow-md group-hover:scale-105 transition-transform">
                  <UserCheck className="w-6 h-6" />
                </div>
                <span className="text-[10px] font-black tracking-wider uppercase px-2 py-0.5 rounded bg-white/5 text-slate-400">
                  PRESENSI
                </span>
              </div>
              <h2 className="text-lg font-bold text-white group-hover:text-emerald-400 transition-colors mb-2">
                Presensi Staf
              </h2>
              <p className="text-xs text-slate-400 leading-relaxed mb-6">
                Pencatatan absensi kehadiran shift kerja kasir dan staf operasional toko Masjid Baiturrahman.
              </p>
            </div>
            <div className="flex items-center gap-2 text-xs font-bold text-emerald-400 pt-3 border-t border-white/5 group-hover:gap-3 transition-all">
              <span>Buka Presensi</span>
              <ArrowRight className="w-4 h-4 transition-transform group-hover:translate-x-1" />
            </div>
          </Link>
        </div>

        {/* System Status Indicators Bar */}
        <div className="mt-10 bg-slate-900/40 border border-white/5 rounded-2xl p-4 flex flex-wrap items-center justify-between gap-4 text-xs">
          <div className="flex flex-wrap items-center gap-6">
            <div className="flex items-center gap-2 text-slate-400">
              <Database className={`w-4 h-4 ${healthData?.db === 'ok' ? 'text-emerald-400' : 'text-amber-400'}`} />
              <span>
                Database:{' '}
                <strong className="text-slate-200">
                  {healthData?.db === 'ok' ? `Online (v${healthData.version || '2.2'})` : 'Local SQLite'}
                </strong>
              </span>
            </div>

            <div className="flex items-center gap-2 text-slate-400">
              <Cloud className={`w-4 h-4 ${syncStatus?.cloud_connected ? 'text-sky-400' : 'text-amber-400'}`} />
              <span>
                Cloud Sync:{' '}
                <strong className="text-slate-200">
                  {syncStatus?.cloud_connected
                    ? `Turso Connected (${syncStatus.pending_count || 0} pending)`
                    : 'Offline / Standby'}
                </strong>
              </span>
            </div>

            <div className="flex items-center gap-2 text-slate-400">
              <Sparkles className="w-4 h-4 text-[#d4af37]" />
              <span>
                {hasAnySession ? (
                  <>Shift Aktif: <strong className="text-slate-200">{activeShifts.length}</strong></>
                ) : (
                  <>Dual-Screen: <strong className="text-slate-200">WebSocket Ready</strong></>
                )}
              </span>
            </div>
          </div>

          <div className="flex items-center gap-2 font-mono font-bold text-slate-300 bg-black/40 px-3 py-1.5 rounded-lg border border-white/5">
            <Clock className="w-3.5 h-3.5 text-slate-400" />
            <span>{currentTime} WIB</span>
          </div>
        </div>
      </div>

      {/* Footer */}
      <footer className="max-w-6xl w-full mx-auto relative z-10 pt-6 border-t border-white/5 flex flex-wrap items-center justify-between text-xs text-slate-500 gap-4">
        <p>© 2026 BMart • Komplek Masjid Jami' Baiturrahman, Sukmajaya</p>
        <p className="font-mono text-[11px]">Single Portable Binary Architecture (React 19 + Go)</p>
      </footer>
    </div>
  )
}

