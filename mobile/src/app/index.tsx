import React, { useState, useEffect, useCallback } from 'react';
import {
  View,
  Text,
  ScrollView,
  StyleSheet,
  StatusBar,
  RefreshControl,
  ActivityIndicator,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter } from 'expo-router';

import { Header } from '@/components/common/Header';
import { SearchBar } from '@/components/common/SearchBar';
import { LoyaltyRibbon } from '@/components/home/LoyaltyRibbon';
import { PromoBanner } from '@/components/home/PromoBanner';
import { CategoryGrid } from '@/components/home/CategoryGrid';
import { ProductCard } from '@/components/product/ProductCard';
import { FloatingCartBar } from '@/components/home/FloatingCartBar';
import { BottomNavBar } from '@/components/common/BottomNavBar';
import { AddressModal } from '@/components/common/AddressModal';
import { BarcodeScannerModal } from '@/components/common/BarcodeScannerModal';
import { useAddressStore } from '@/stores/useAddressStore';
import { useAuthStore } from '@/stores/useAuthStore';
import { useCatalogStore } from '@/stores/useCatalogStore';
import { fetchStoreDeliveryConfig } from '@/services/api';
import { DEFAULT_STORE_DELIVERY_CONFIG, StoreDeliveryConfig } from '@/utils/location';

import { Category } from '@/types/product';
import { Colors, Spacing } from '@/constants/theme';

export default function HomeScreen() {
  const router = useRouter();
  const rawCategories = useCatalogStore((state) => state.categories);
  const products = useCatalogStore((state) => state.products);
  const isLoading = useCatalogStore((state) => state.isLoading);
  const loadCatalog = useCatalogStore((state) => state.loadCatalog);

  const categories = React.useMemo<Category[]>(() => {
    const allCategory: Category = { id: 'all', name: 'Semua', icon: '🛒' };
    return rawCategories.some((c) => c.id === 'all')
      ? rawCategories
      : [allCategory, ...rawCategories];
  }, [rawCategories]);

  const [selectedCategory, setSelectedCategory] = useState<string | number>('all');
  const [searchQuery, setSearchQuery] = useState('');
  const [isRefreshing, setIsRefreshing] = useState<boolean>(false);
  const [showAddressModal, setShowAddressModal] = useState<boolean>(false);
  const [showScannerModal, setShowScannerModal] = useState<boolean>(false);
  const [storeConfig, setStoreConfig] = useState<StoreDeliveryConfig>(
    DEFAULT_STORE_DELIVERY_CONFIG
  );

  useEffect(() => {
    let mounted = true;
    fetchStoreDeliveryConfig().then((cfg) => {
      if (mounted) {
        setStoreConfig({
          storeLat: cfg.storeLat,
          storeLng: cfg.storeLng,
          maxDeliveryKm: cfg.maxDeliveryKm,
        });
      }
    });
    return () => {
      mounted = false;
    };
  }, []);

  const selectedAddress = useAddressStore((state) => state.getSelectedAddress());
  const user = useAuthStore((state) => state.user);

  const loadData = useCallback(async (isRefresh = false) => {
    if (isRefresh) {
      setIsRefreshing(true);
    }
    await loadCatalog(isRefresh);
    if (isRefresh) {
      setIsRefreshing(false);
    }
  }, [loadCatalog]);

  useEffect(() => {
    loadCatalog(false);
  }, [loadCatalog]);

  const filteredProducts = products.filter((p) => {
    const matchesSearch =
      searchQuery.trim() === '' ||
      p.name.toLowerCase().includes(searchQuery.toLowerCase()) ||
      (p.planogram && p.planogram.toLowerCase().includes(searchQuery.toLowerCase())) ||
      p.sku.toLowerCase().includes(searchQuery.toLowerCase()) ||
      (p.barcode && p.barcode.includes(searchQuery));

    const matchesCategory =
      selectedCategory === 'all' ||
      p.category.toLowerCase() === String(selectedCategory).toLowerCase() ||
      categories.find((c) => c.id === selectedCategory)?.name.toLowerCase() === p.category.toLowerCase();

    return matchesSearch && matchesCategory;
  });

  const handleScanBarcode = () => {
    setShowScannerModal(true);
  };

  const handleRedeemPoints = () => {
    router.push('/profile' as any);
  };

  const handleViewCart = () => {
    router.push('/cart' as any);
  };

  return (
    <SafeAreaView style={styles.safeArea} edges={['top', 'left', 'right']}>
      <StatusBar barStyle="dark-content" backgroundColor="#FFFFFF" />

      {/* 1. Header (Alamat & Garansi 15-30 Menit) */}
      <Header
        address={
          selectedAddress
            ? `${selectedAddress.label} - ${selectedAddress.addressLine.split(',')[0]}`
            : 'Atur Alamat Pengantaran (GPS)'
        }
        onPressAddress={() => setShowAddressModal(true)}
      />

      {/* 2. Search Bar + Barcode Scanner */}
      <SearchBar
        value={searchQuery}
        onChangeText={setSearchQuery}
        onPressScan={handleScanBarcode}
      />

      {/* 3. Main Scrollable Canvas */}
      <ScrollView
        style={styles.scrollView}
        contentContainerStyle={styles.scrollContent}
        showsVerticalScrollIndicator={false}
        refreshControl={
          <RefreshControl
            refreshing={isRefreshing}
            onRefresh={() => loadData(true)}
            colors={[Colors.light.primary]}
            tintColor={Colors.light.primary}
          />
        }
      >
        {/* Member Loyalty Ribbon */}
        <LoyaltyRibbon
          points={user.points}
          tier={user.tier}
          onPressRedeem={handleRedeemPoints}
        />

        {/* Hero Banner */}
        <PromoBanner onPressClaim={() => router.push('/explore' as any)} />

        {/* Categories Section */}
        <View style={styles.sectionTitleRow}>
          <Text style={styles.sectionTitle}>Kategori Produk</Text>
        </View>
        <CategoryGrid
          categories={categories}
          selectedCategory={selectedCategory}
          onSelectCategory={(id) => setSelectedCategory(id)}
        />

        {/* Products Section */}
        <View style={styles.sectionTitleRow}>
          <Text style={styles.sectionTitle}>Katalog Produk</Text>
        </View>

        {isLoading ? (
          <View style={styles.emptyBox}>
            <ActivityIndicator size="small" color={Colors.light.primary} />
            <Text style={styles.emptyText}>Memuat katalog produk...</Text>
          </View>
        ) : filteredProducts.length === 0 ? (
          <View style={styles.emptyBox}>
            <Text style={styles.emptyTitle}>Belum Ada Produk</Text>
            <Text style={styles.emptyText}>
              {searchQuery.trim()
                ? `Produk "${searchQuery}" tidak ditemukan.`
                : 'Katalog produk masih kosong. Produk yang diinput di kasir POS akan otomatis tampil di sini.'}
            </Text>
          </View>
        ) : (
          <View style={styles.productsGrid}>
            {filteredProducts.map((product) => (
              <View key={product.id} style={styles.gridItem}>
                <ProductCard
                  product={product}
                  onPress={() => router.push(`/product/${product.id}` as any)}
                />
              </View>
            ))}
          </View>
        )}

        {/* Space for bottom floating bar */}
        <View style={{ height: 100 }} />
      </ScrollView>

      {/* 4. Floating Cart Summary Bar */}
      <FloatingCartBar onPress={handleViewCart} />

      {/* 5. Mobile Bottom Navigation Bar */}
      <BottomNavBar activeTab="home" />

      {/* 6. Address Selection & Creation Modal */}
      <AddressModal
        visible={showAddressModal}
        onClose={() => setShowAddressModal(false)}
        storeConfig={storeConfig}
      />

      {/* 7. In-Store Barcode & Price Checker Scanner */}
      <BarcodeScannerModal
        visible={showScannerModal}
        onClose={() => setShowScannerModal(false)}
      />
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safeArea: {
    flex: 1,
    backgroundColor: '#FFFFFF',
  },
  scrollView: {
    flex: 1,
    backgroundColor: Colors.light.surface,
  },
  scrollContent: {
    paddingVertical: Spacing.xs,
  },
  sectionTitleRow: {
    paddingHorizontal: Spacing.lg,
    paddingTop: Spacing.sm,
    paddingBottom: Spacing.xs,
  },
  sectionTitle: {
    fontSize: 15,
    fontWeight: '800',
    color: Colors.light.text,
  },
  productsGrid: {
    flexDirection: 'row',
    flexWrap: 'wrap',
    paddingHorizontal: Spacing.md,
    justifyContent: 'space-between',
  },
  gridItem: {
    width: '50%',
    padding: 2,
  },
  emptyBox: {
    marginHorizontal: Spacing.lg,
    marginTop: Spacing.sm,
    padding: Spacing.xl,
    borderRadius: 16,
    backgroundColor: '#FFFFFF',
    borderWidth: 1,
    borderColor: '#E2E8F0',
    alignItems: 'center',
    gap: 6,
  },
  emptyTitle: {
    fontSize: 14,
    fontWeight: '800',
    color: Colors.light.text,
  },
  emptyText: {
    fontSize: 12,
    color: Colors.light.textMuted,
    textAlign: 'center',
    lineHeight: 18,
  },
});
