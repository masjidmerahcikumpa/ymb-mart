import { create } from 'zustand';
import AsyncStorage from '@react-native-async-storage/async-storage';
import {
  fetchCustomerAddresses,
  saveCustomerAddress,
  deleteCustomerAddress,
} from '@/services/api';

const ADDRESS_STORAGE_KEY = 'ymb_mart_addresses_v1';

export interface CustomerAddress {
  id: string;
  label: string; // 'Rumah' | 'Kantor' | 'Lainnya'
  recipientName: string;
  phone: string;
  addressLine: string;
  benchmarkNote: string;
  latitude?: number;
  longitude?: number;
  isPrimary?: boolean;
}

interface AddressState {
  addresses: CustomerAddress[];
  selectedId: string;
  isLoading: boolean;
  hydrateAddresses: () => Promise<void>;
  getSelectedAddress: () => CustomerAddress | null;
  selectAddress: (id: string) => void;
  loadAddresses: (phone: string, memberId?: string) => Promise<void>;
  addAddress: (addr: Omit<CustomerAddress, 'id'>, memberId?: string) => Promise<void>;
  updateAddress: (id: string, updates: Omit<CustomerAddress, 'id'>, memberId?: string) => Promise<void>;
  updateAddressCoords: (id: string, latitude: number, longitude: number, memberId?: string) => Promise<void>;
  deleteAddress: (id: string) => Promise<void>;
  clearAddresses: () => Promise<void>;
}

async function persistAddresses(addresses: CustomerAddress[], selectedId: string) {
  try {
    await AsyncStorage.setItem(
      ADDRESS_STORAGE_KEY,
      JSON.stringify({ addresses, selectedId })
    );
  } catch (e) {
    console.warn('[AddressStore] persist error:', e);
  }
}

export const useAddressStore = create<AddressState>((set, get) => ({
  addresses: [],
  selectedId: '',
  isLoading: false,

  hydrateAddresses: async () => {
    try {
      const raw = await AsyncStorage.getItem(ADDRESS_STORAGE_KEY);
      if (!raw) return;
      const parsed = JSON.parse(raw);
      if (Array.isArray(parsed?.addresses)) {
        const list: CustomerAddress[] = parsed.addresses;
        const selected = parsed.selectedId || list[0]?.id || '';
        set({ addresses: list, selectedId: selected });
      }
    } catch (e) {
      console.warn('[AddressStore] hydrateAddresses error:', e);
    }
  },

  getSelectedAddress: () => {
    const { addresses, selectedId } = get();
    if (addresses.length === 0) return null;
    return addresses.find((a) => a.id === selectedId) || addresses[0] || null;
  },

  selectAddress: (id: string) => {
    set({ selectedId: id });
    persistAddresses(get().addresses, id);
  },

  loadAddresses: async (phone: string, memberId?: string) => {
    if (!phone && !memberId) return;
    set({ isLoading: true });
    try {
      const data = await fetchCustomerAddresses(phone, memberId);
      if (Array.isArray(data) && data.length > 0) {
        const mapped: CustomerAddress[] = data.map((d: any) => ({
          id: d.id || `addr-${d.db_id}`,
          label: d.label || 'Rumah',
          recipientName: d.recipientName || d.recipient_name,
          phone: d.phone,
          addressLine: d.addressLine || d.address_line,
          benchmarkNote: d.benchmarkNote || d.benchmark_note || '',
          latitude: typeof d.latitude === 'number' && d.latitude !== 0 ? d.latitude : undefined,
          longitude: typeof d.longitude === 'number' && d.longitude !== 0 ? d.longitude : undefined,
          isPrimary: d.isPrimary || d.is_primary,
        }));
        const primary = mapped.find((a) => a.isPrimary) || mapped[0];
        const nextSelected = primary ? primary.id : mapped[0]?.id || '';
        set({ addresses: mapped, selectedId: nextSelected });
        persistAddresses(mapped, nextSelected);
      }
    } catch (e) {
      console.warn('[AddressStore] loadAddresses error:', e);
    } finally {
      set({ isLoading: false });
    }
  },

  addAddress: async (newAddr, memberId) => {
    const tempId = `addr-${Date.now()}`;
    const entry: CustomerAddress = { ...newAddr, id: tempId };
    const nextList = [entry, ...get().addresses];
    set({ addresses: nextList, selectedId: tempId });
    persistAddresses(nextList, tempId);

    try {
      const res = await saveCustomerAddress({
        member_id: memberId || '',
        phone: newAddr.phone,
        label: newAddr.label,
        recipient_name: newAddr.recipientName,
        address_line: newAddr.addressLine,
        benchmark_note: newAddr.benchmarkNote,
        latitude: newAddr.latitude,
        longitude: newAddr.longitude,
        is_primary: !!newAddr.isPrimary,
      });
      if (res && res.success && res.id) {
        const syncedList = get().addresses.map((a) =>
          a.id === tempId ? { ...a, id: res.id! } : a
        );
        set({ addresses: syncedList, selectedId: res.id! });
        persistAddresses(syncedList, res.id!);
      }
    } catch (e) {
      console.warn('[AddressStore] saveCustomerAddress error:', e);
    }
  },

  updateAddress: async (id: string, updates: Omit<CustomerAddress, 'id'>, memberId?: string) => {
    const nextList = get().addresses.map((a) =>
      a.id === id ? { ...updates, id } : a
    );
    set({ addresses: nextList });
    persistAddresses(nextList, get().selectedId);

    try {
      const numericId = parseInt(id.replace('addr-', ''), 10);
      await saveCustomerAddress({
        id: Number.isFinite(numericId) && id.startsWith('addr-') && numericId < 1e11 ? numericId : undefined,
        member_id: memberId || '',
        phone: updates.phone,
        label: updates.label,
        recipient_name: updates.recipientName,
        address_line: updates.addressLine,
        benchmark_note: updates.benchmarkNote,
        latitude: updates.latitude,
        longitude: updates.longitude,
        is_primary: !!updates.isPrimary,
      });
    } catch (e) {
      console.warn('[AddressStore] updateAddress sync error:', e);
    }
  },

  updateAddressCoords: async (id: string, latitude: number, longitude: number, memberId?: string) => {
    const nextList = get().addresses.map((a) =>
      a.id === id ? { ...a, latitude, longitude } : a
    );
    set({ addresses: nextList });
    persistAddresses(nextList, get().selectedId);

    const updated = nextList.find((a) => a.id === id);
    if (!updated) return;
    try {
      const numericId = parseInt(id.replace('addr-', ''), 10);
      await saveCustomerAddress({
        id: Number.isFinite(numericId) && id.startsWith('addr-') && numericId < 1e11 ? numericId : undefined,
        member_id: memberId || '',
        phone: updated.phone,
        label: updated.label,
        recipient_name: updated.recipientName,
        address_line: updated.addressLine,
        benchmark_note: updated.benchmarkNote,
        latitude,
        longitude,
        is_primary: !!updated.isPrimary,
      });
    } catch (e) {
      console.warn('[AddressStore] updateAddressCoords sync error:', e);
    }
  },

  deleteAddress: async (id: string) => {
    const remaining = get().addresses.filter((a) => a.id !== id);
    const nextSelected = get().selectedId === id ? remaining[0]?.id || '' : get().selectedId;
    set({ addresses: remaining, selectedId: nextSelected });
    persistAddresses(remaining, nextSelected);

    try {
      await deleteCustomerAddress(id);
    } catch (e) {
      console.warn('[AddressStore] deleteCustomerAddress error:', e);
    }
  },

  clearAddresses: async () => {
    set({ addresses: [], selectedId: '', isLoading: false });
    try {
      await AsyncStorage.removeItem(ADDRESS_STORAGE_KEY);
    } catch (e) {
      console.warn('[AddressStore] clearAddresses error:', e);
    }
  },
}));
