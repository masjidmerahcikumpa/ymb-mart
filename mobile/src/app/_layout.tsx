import React, { useEffect } from 'react';
import { Stack } from 'expo-router';
import { StatusBar } from 'expo-status-bar';
import { StyleSheet, Platform, Alert } from 'react-native';
import { GestureHandlerRootView } from 'react-native-gesture-handler';
import { SafeAreaProvider } from 'react-native-safe-area-context';
import * as SplashScreen from 'expo-splash-screen';
import * as Updates from 'expo-updates';
import { useAuthStore } from '@/stores/useAuthStore';
import { useAddressStore } from '@/stores/useAddressStore';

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
      Alert.alert(
        'Pembaruan Aplikasi Tersedia',
        'Versi terbaru Baiturrahman Mart sudah diunduh. Muat ulang sekarang untuk menerapkan pembaruan?',
        [
          { text: 'Nanti', style: 'cancel' },
          {
            text: 'Muat Ulang',
            onPress: () => {
              Updates.reloadAsync().catch(() => {});
            },
          },
        ]
      );
    }
  } catch (err) {
    console.warn('[OTA] checkForUpdate skipped:', err);
  }
}

export default function RootLayout() {
  useEffect(() => {
    useAuthStore.getState().hydrateAuth().catch(() => {});
    useAddressStore.getState().hydrateAddresses().catch(() => {});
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
          <Stack.Screen name="index" />
          <Stack.Screen name="product/[id]" />
          <Stack.Screen name="cart/index" />
          <Stack.Screen name="order/tracking" />
          <Stack.Screen name="order/history" />
          <Stack.Screen name="explore" />
          <Stack.Screen name="profile" />
        </Stack>
      </SafeAreaProvider>
    </GestureHandlerRootView>
  );
}

const styles = StyleSheet.create({
  container: {
    flex: 1,
  },
});
