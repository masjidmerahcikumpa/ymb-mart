import { create } from 'zustand'
import {
  setSessionAuth,
  clearSession,
  getSessionSlot,
  type AuthScope,
  type StoredAuthUser,
} from '@/services/api'

export type AuthUser = StoredAuthUser

export interface RoleSession {
  token: string
  user: AuthUser
}

interface AuthState {
  adminSession: RoleSession | null
  kasirSession: RoleSession | null
  login: (token: string, user: AuthUser, scope?: AuthScope) => void
  logout: (scope: AuthScope) => void
  syncFromStorage: () => void
}

export const useAuthStore = create<AuthState>((set) => {
  const initialAdmin = getSessionSlot('admin')
  const initialKasir = getSessionSlot('kasir')

  if (typeof window !== 'undefined') {
    window.addEventListener('ymb:unauthorized', (ev: Event) => {
      const detail = (ev as CustomEvent<{ scope?: AuthScope }>).detail
      const scope = detail?.scope
      if (scope === 'admin') {
        set({ adminSession: null })
      } else if (scope === 'kasir') {
        set({ kasirSession: null })
      } else {
        set({
          adminSession: getSessionSlot('admin'),
          kasirSession: getSessionSlot('kasir'),
        })
      }
    })

    window.addEventListener('storage', (ev: StorageEvent) => {
      if (
        !ev.key ||
        ev.key.startsWith('ymb_admin_') ||
        ev.key.startsWith('ymb_kasir_')
      ) {
        set({
          adminSession: getSessionSlot('admin'),
          kasirSession: getSessionSlot('kasir'),
        })
      }
    })
  }

  return {
    adminSession: initialAdmin,
    kasirSession: initialKasir,
    login: (token: string, user: AuthUser, scope?: AuthScope) => {
      const targetScope: AuthScope = scope ?? (user.role === 'admin' ? 'admin' : 'kasir')
      setSessionAuth(token, user, targetScope)
      if (targetScope === 'admin') {
        set({ adminSession: { token, user } })
      } else {
        set({ kasirSession: { token, user } })
      }
    },
    logout: (scope: AuthScope) => {
      clearSession(scope)
      if (scope === 'admin') {
        set({ adminSession: null })
      } else {
        set({ kasirSession: null })
      }
    },
    syncFromStorage: () => {
      set({
        adminSession: getSessionSlot('admin'),
        kasirSession: getSessionSlot('kasir'),
      })
    },
  }
})
