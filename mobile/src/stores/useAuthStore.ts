import { create } from 'zustand';
import AsyncStorage from '@react-native-async-storage/async-storage';
import {
  loginMobileMember,
  registerMobileMember,
  fetchMobileMemberProfile,
  updateMobileProfile,
  setMobileAuthToken,
  MobileMemberDTO,
} from '@/services/api';
import { useAddressStore } from '@/stores/useAddressStore';
import { useCartStore } from '@/stores/useCartStore';
import { syncPushTokenWithBackend } from '@/services/notifications';

const AUTH_STORAGE_KEY = 'ymb_mart_member_session_v1';

export interface UserProfile {
  name: string;
  phone: string;
  memberId: string;
  tier: 'REGULER' | 'SILVER' | 'VIP GOLD' | 'PLATINUM';
  points: number;
  avatarUrl?: string;
  email?: string;
  joinedDate?: string;
}

const GUEST_USER: UserProfile = {
  name: 'Tamu BMart',
  phone: '',
  memberId: '',
  tier: 'REGULER',
  points: 0,
};

function mapMemberDTO(m: MobileMemberDTO): UserProfile {
  return {
    name: m.name,
    phone: m.phone,
    memberId: m.member_id,
    tier: m.tier || 'REGULER',
    points: typeof m.points === 'number' ? m.points : 0,
    email: m.email || '',
    joinedDate: m.joined_date || '',
  };
}

async function persistSession(isAuthenticated: boolean, user: UserProfile, token: string | null = null) {
  try {
    if (!isAuthenticated) {
      await AsyncStorage.removeItem(AUTH_STORAGE_KEY);
    } else {
      await AsyncStorage.setItem(
        AUTH_STORAGE_KEY,
        JSON.stringify({ isAuthenticated, user, token })
      );
    }
  } catch (err) {
    console.warn('[AuthStore] persistSession error:', err);
  }
}

export interface AuthActionResult {
  success: boolean;
  error?: string;
  code?: string;
  message?: string;
}

interface AuthState {
  isAuthenticated: boolean;
  isHydrated: boolean;
  token: string | null;
  user: UserProfile;
  hydrateAuth: () => Promise<void>;
  refreshProfile: () => Promise<void>;
  login: (phone: string, pin: string) => Promise<AuthActionResult>;
  register: (payload: {
    name: string;
    phone: string;
    pin: string;
    email?: string;
  }) => Promise<AuthActionResult>;
  logout: () => Promise<void>;
  saveProfile: (payload: { name: string; email?: string }) => Promise<AuthActionResult>;
  addPoints: (amount: number) => void;
  updateProfile: (updates: Partial<UserProfile>) => void;
}

export const useAuthStore = create<AuthState>((set, get) => ({
  isAuthenticated: false,
  isHydrated: false,
  token: null,
  user: GUEST_USER,

  hydrateAuth: async () => {
    try {
      const raw = await AsyncStorage.getItem(AUTH_STORAGE_KEY);
      if (raw) {
        const parsed = JSON.parse(raw);
        if (parsed?.isAuthenticated && parsed?.user?.memberId && parsed?.token) {
          setMobileAuthToken(parsed.token);
          set({
            isAuthenticated: true,
            token: parsed.token,
            user: parsed.user,
            isHydrated: true,
          });
          // Silently refresh latest points/tier & saved addresses from server
          get().refreshProfile().catch(() => {});
          useAddressStore
            .getState()
            .loadAddresses(parsed.user.phone, parsed.user.memberId)
            .catch(() => {});
          if (parsed.user.phone) {
            syncPushTokenWithBackend(parsed.user.phone).catch(() => {});
          }
          return;
        }
      }
    } catch (err) {
      console.warn('[AuthStore] hydrateAuth error:', err);
    }
    setMobileAuthToken(null);
    set({ isAuthenticated: false, token: null, user: GUEST_USER, isHydrated: true });
  },

  refreshProfile: async () => {
    const { isAuthenticated, token, user } = get();
    if (!isAuthenticated || !token || (!user.memberId && !user.phone)) return;
    const res = await fetchMobileMemberProfile(user.memberId, user.phone);
    if (res.success && res.member) {
      const updated = mapMemberDTO(res.member);
      set({ user: updated });
      await persistSession(true, updated, token);
    } else if (res.httpStatus === 401 || res.httpStatus === 404) {
      // Account was deleted or session revoked on server; clear stale local session
      await get().logout();
    }
  },

  login: async (phone: string, pin: string) => {
    const res = await loginMobileMember(phone, pin);
    if (!res.success || !res.member || !res.token) {
      return {
        success: false,
        error: res.error || 'Gagal masuk. Periksa nomor HP dan PIN Anda.',
        code: res.code,
      };
    }
    const profile = mapMemberDTO(res.member);
    setMobileAuthToken(res.token);
    set({ isAuthenticated: true, token: res.token, user: profile });
    await persistSession(true, profile, res.token);
    useAddressStore
      .getState()
      .loadAddresses(profile.phone, profile.memberId)
      .catch(() => {});
    if (profile.phone) {
      syncPushTokenWithBackend(profile.phone).catch(() => {});
    }
    return { success: true, message: res.message };
  },

  register: async (payload) => {
    const res = await registerMobileMember(payload);
    if (!res.success || !res.member || !res.token) {
      return {
        success: false,
        error: res.error || 'Gagal mendaftar member baru.',
        code: res.code,
      };
    }
    const profile = mapMemberDTO(res.member);
    setMobileAuthToken(res.token);
    set({ isAuthenticated: true, token: res.token, user: profile });
    await persistSession(true, profile, res.token);
    useAddressStore
      .getState()
      .loadAddresses(profile.phone, profile.memberId)
      .catch(() => {});
    if (profile.phone) {
      syncPushTokenWithBackend(profile.phone).catch(() => {});
    }
    return { success: true, message: res.message };
  },

  logout: async () => {
    setMobileAuthToken(null);
    set({
      isAuthenticated: false,
      token: null,
      user: GUEST_USER,
    });
    await persistSession(false, GUEST_USER, null);
    await useAddressStore.getState().clearAddresses();
    useCartStore.getState().resetAll();
  },

  saveProfile: async (payload) => {
    const res = await updateMobileProfile(payload);
    if (!res.success || !res.member) {
      return {
        success: false,
        error: res.error || 'Gagal memperbarui profil.',
      };
    }
    const updated = mapMemberDTO(res.member);
    set({ user: updated });
    await persistSession(true, updated, get().token);
    return { success: true, message: res.message || 'Profil berhasil diperbarui.' };
  },

  addPoints: (amount: number) => {
    const updated = { ...get().user, points: get().user.points + amount };
    set({ user: updated });
    if (get().isAuthenticated) {
      persistSession(true, updated, get().token).catch(() => {});
    }
  },

  updateProfile: (updates: Partial<UserProfile>) => {
    const updated = { ...get().user, ...updates };
    set({ user: updated });
    if (get().isAuthenticated) {
      persistSession(true, updated, get().token).catch(() => {});
    }
  },
}));
