import { Platform } from 'react-native';
import * as Location from 'expo-location';

export interface StoreDeliveryConfig {
  storeLat: number;
  storeLng: number;
  maxDeliveryKm: number;
}

// Koordinat default Masjid Jami' Baiturrahman (Jl. Tole Iskandar KM. 3, Sukmajaya, Depok)
export const DEFAULT_STORE_DELIVERY_CONFIG: StoreDeliveryConfig = {
  storeLat: -6.4042,
  storeLng: 106.8415,
  maxDeliveryKm: 2,
};

export function hasValidCoords(lat?: number, lng?: number): boolean {
  return (
    typeof lat === 'number' &&
    typeof lng === 'number' &&
    Number.isFinite(lat) &&
    Number.isFinite(lng) &&
    !(lat === 0 && lng === 0) &&
    lat >= -90 &&
    lat <= 90 &&
    lng >= -180 &&
    lng <= 180
  );
}

/**
 * Menghitung jarak great-circle (Haversine) dalam satuan kilometer antara 2 titik GPS.
 */
export function calculateDistanceKm(
  lat1: number,
  lng1: number,
  lat2: number,
  lng2: number
): number {
  const R = 6371; // Radius bumi (km)
  const toRad = (deg: number) => (deg * Math.PI) / 180;
  const dLat = toRad(lat2 - lat1);
  const dLng = toRad(lng2 - lng1);
  const a =
    Math.sin(dLat / 2) * Math.sin(dLat / 2) +
    Math.cos(toRad(lat1)) *
      Math.cos(toRad(lat2)) *
      Math.sin(dLng / 2) *
      Math.sin(dLng / 2);
  const c = 2 * Math.atan2(Math.sqrt(a), Math.sqrt(1 - a));
  return R * c;
}

export function formatDistanceKm(km: number): string {
  if (km < 1) {
    return `${Math.round(km * 1000)} m`;
  }
  return `${km.toFixed(2)} km`;
}

export interface GPSResult {
  latitude: number;
  longitude: number;
  accuracy?: number | null;
}

/**
 * Mengambil posisi GPS perangkat saat ini (mendukung Android/iOS via expo-location dan Web fallback).
 */
export async function getCurrentGPSPosition(): Promise<GPSResult> {
  if (Platform.OS === 'web') {
    if (typeof navigator === 'undefined' || !navigator.geolocation) {
      throw new Error('Browser tidak mendukung deteksi GPS.');
    }
    return new Promise<GPSResult>((resolve, reject) => {
      navigator.geolocation.getCurrentPosition(
        (pos) => {
          resolve({
            latitude: pos.coords.latitude,
            longitude: pos.coords.longitude,
            accuracy: pos.coords.accuracy,
          });
        },
        (err) => {
          if (err.code === 1) {
            reject(new Error('Izin akses lokasi ditolak. Aktifkan izin lokasi di browser Anda.'));
          } else if (err.code === 3) {
            reject(new Error('Waktu deteksi GPS habis. Coba lagi di tempat terbuka.'));
          } else {
            reject(new Error('Gagal mendapatkan lokasi GPS. Pastikan GPS aktif.'));
          }
        },
        { enableHighAccuracy: true, timeout: 12000, maximumAge: 10000 }
      );
    });
  }

  const { status } = await Location.requestForegroundPermissionsAsync();
  if (status !== 'granted') {
    throw new Error(
      'Izin lokasi GPS ditolak. Aktifkan izin lokasi di pengaturan HP agar kami dapat menghitung jarak pengantaran.'
    );
  }

  const position = await Location.getCurrentPositionAsync({
    accuracy: Location.Accuracy.Balanced,
  });

  return {
    latitude: position.coords.latitude,
    longitude: position.coords.longitude,
    accuracy: position.coords.accuracy,
  };
}
