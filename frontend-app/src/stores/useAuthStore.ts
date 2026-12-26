import { create } from 'zustand'
import { setSessionAuth, clearSession, getSessionToken, getSavedUserRaw } from '@/services/api'

export interface AuthUser {
  username: string
  displayName: string
  role: 'admin' | 'cashier' | 'kasir'
}

interface AuthState {
  isAuthenticated: boolean;
  user: AuthUser | null;
  token: string | null;
  login: (token: string, user: AuthUser) => void;
  logout: () => void;
}

export const useAuthStore = create<AuthState>((set, get) => {
  const savedToken = getSessionToken()
  const savedUserStr = getSavedUserRaw()
  let savedUser: AuthUser | null = null
  if (savedUserStr) {
    try {
      savedUser = JSON.parse(savedUserStr)
    } catch {
      // ignore
    }
  }

  if (typeof window !== 'undefined') {
    window.addEventListener('ymb:unauthorized', () => {
      set({ isAuthenticated: false, token: null, user: null })
    })
  }

  return {
    isAuthenticated: Boolean(savedToken && savedUser),
    user: savedUser,
    token: savedToken || null,
    login: (token: string, user: AuthUser) => {
      setSessionAuth(token, user)
      set({ isAuthenticated: true, token, user })
    },
    logout: () => {
      clearSession(get().user?.role)
      set({ isAuthenticated: false, token: null, user: null })
    },
  }
})

