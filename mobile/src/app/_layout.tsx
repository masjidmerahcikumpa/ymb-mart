import React, { useEffect } from 'react';
import { Stack } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { StyleSheet, Platform } from 'react-native';
import { GestureHandlerRootView } from 'react-native-gesture-handler';
import { SafeAreaProvider } from 'react-native-safe-area-context';
import * as SplashScreen from 'expo-splash-screen';
import * as Updates from 'expo-updates';
import { useAuthStore } from '@/stores/useAuthStore';
import { useAddressStore } from '@/stores/useAddressStore';
import { useCatalogStore } from '@/stores/useCatalogStore';
import { useCartStore } from '@/stores/useCartStore';
import { showAppAlert } from '@/stores/useAlertStore';
import { AppAlertModal } from '@/components/common/AppAlertModal';

try {
  SplashScreen.preventAutoHideAsync().catch(() => {});
} catch {
  // Safe ignore
}

async function checkAndApplyOtaUpdate() {
  if (Platform.OS === 'web' || __DEV__ || !Updates.isEnabled) return;
  try {
    const update = await Updates.checkForUpdateAsync();
    if (update.isAvailable) {
      await Updates.fetchUpdateAsync();
      showAppAlert({
        type: 'info',
        title: 'Pembaruan Aplikasi Tersedia',
        message: 'Versi terbaru Baiturrahman Mart sudah diunduh. Muat ulang sekarang untuk menerapkan pembaruan?',
        cancelText: 'Nanti',
        confirmText: 'Muat Ulang',
        onConfirm: () => {
          Updates.reloadAsync().catch(() => {});
        },
      });
    }
  } catch (err) {
    console.warn('[OTA] checkForUpdate skipped:', err);
  }
}

export default function RootLayout() {
  useEffect(() => {
    useAuthStore.getState().hydrateAuth().catch(() => {});
    useAddressStore.getState().hydrateAddresses().catch(() => {});
    useCartStore.getState().hydrateCart().catch(() => {});
    useCatalogStore
      .getState()
      .hydrateCatalog()
      .finally(() => {
        useCatalogStore.getState().loadCatalog(true).catch(() => {});
      });
    checkAndApplyOtaUpdate().catch(() => {});
    const timer = setTimeout(() => {
      try {
        SplashScreen.hideAsync().catch(() => {});
      } catch {
        // Safe ignore
      }
    }, 150);
    return () => clearTimeout(timer);
  }, []);

  return (
    <GestureHandlerRootView style={styles.container}>
      <SafeAreaProvider>
        <StatusBar style="dark" />
        <Stack
          screenOptions={{
            headerShown: false,
            animation: 'slide_from_right',
          }}
        >
          <Stack.Screen name="index" options={{ animation: 'none' }} />
          <Stack.Screen name="explore" options={{ animation: 'none' }} />
          <Stack.Screen name="order/history" options={{ animation: 'none' }} />
          <Stack.Screen name="profile" options={{ animation: 'none' }} />
          <Stack.Screen name="product/[id]" />
          <Stack.Screen name="cart/index" />
          <Stack.Screen name="order/tracking" />
        </Stack>
        <AppAlertModal />
      </SafeAreaProvider>
    </GestureHandlerRootView>
  );
}

const styles = StyleSheet.create({
  container: {
    flex: 1,
  },
});
