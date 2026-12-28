import { create } from 'zustand'
import {
  setSessionAuth,
  clearSession,
  getSessionSlot,
  updateStoredSessionUser,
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
  updateActiveUserProfile: (oldUsername: string, next: { username: string; displayName: string }) => void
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
    updateActiveUserProfile: (oldUsername: string, next: { username: string; displayName: string }) => {
      updateStoredSessionUser(oldUsername, next)
      set((state) => {
        const nextAdmin =
          state.adminSession && state.adminSession.user.username === oldUsername
            ? {
                ...state.adminSession,
                user: {
                  ...state.adminSession.user,
                  username: next.username,
                  displayName: next.displayName,
                },
              }
            : state.adminSession
        const nextKasir =
          state.kasirSession && state.kasirSession.user.username === oldUsername
            ? {
                ...state.kasirSession,
                user: {
                  ...state.kasirSession.user,
                  username: next.username,
                  displayName: next.displayName,
                },
              }
            : state.kasirSession
        return { adminSession: nextAdmin, kasirSession: nextKasir }
      })
    },
    syncFromStorage: () => {
      set({
        adminSession: getSessionSlot('admin'),
        kasirSession: getSessionSlot('kasir'),
      })
    },
  }
})
