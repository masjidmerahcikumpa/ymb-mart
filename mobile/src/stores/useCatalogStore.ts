import { create } from 'zustand';
import AsyncStorage from '@react-native-async-storage/async-storage';
import { fetchCategoriesWithStatus, fetchProductsWithStatus } from '@/services/api';
import { Category, Product } from '@/types/product';

const CATALOG_CACHE_KEY = 'ymb_mart_catalog_cache_v1';

interface CatalogState {
  categories: Category[];
  products: Product[];
  isLoading: boolean;
  hasLoaded: boolean;
  hydrateCatalog: () => Promise<void>;
  loadCatalog: (force?: boolean) => Promise<void>;
}

export const useCatalogStore = create<CatalogState>((set, get) => ({
  categories: [],
  products: [],
  isLoading: false,
  hasLoaded: false,

  hydrateCatalog: async () => {
    try {
      const raw = await AsyncStorage.getItem(CATALOG_CACHE_KEY);
      if (!raw) return;
      const parsed = JSON.parse(raw);
      const cachedCats: Category[] = Array.isArray(parsed?.categories) ? parsed.categories : [];
      const cachedProds: Product[] = Array.isArray(parsed?.products) ? parsed.products : [];
      if (cachedCats.length > 0 || cachedProds.length > 0) {
        set({
          categories: cachedCats,
          products: cachedProds,
          hasLoaded: true,
        });
      }
    } catch (err) {
      console.warn('[CatalogStore] hydrateCatalog error:', err);
    }
  },

  loadCatalog: async (force = false) => {
    const { hasLoaded, isLoading, products } = get();
    if (isLoading) return;
    if (hasLoaded && !force && products.length > 0) return;

    set({ isLoading: products.length === 0 });
    try {
      const [catsRes, prodsRes] = await Promise.all([
        fetchCategoriesWithStatus(),
        fetchProductsWithStatus(),
      ]);

      // Treat any successful 200 OK response from server as authoritative (including empty [])
      const nextCats = catsRes.ok ? catsRes.items : get().categories;
      const nextProds = prodsRes.ok ? prodsRes.items : get().products;

      set({
        categories: nextCats,
        products: nextProds,
        hasLoaded: catsRes.ok || prodsRes.ok || get().hasLoaded,
        isLoading: false,
      });

      if (catsRes.ok || prodsRes.ok) {
        // Strip inline base64 data URIs before caching in AsyncStorage to avoid Android 2MB CursorWindow limits
        const cacheSafeProds = nextProds.map((p) =>
          p.imageUrl && p.imageUrl.startsWith('data:') ? { ...p, imageUrl: '' } : p
        );
        AsyncStorage.setItem(
          CATALOG_CACHE_KEY,
          JSON.stringify({ categories: nextCats, products: cacheSafeProds })
        ).catch(() => {});
      }
    } catch (err) {
      console.warn('[CatalogStore] loadCatalog error:', err);
      set({ isLoading: false });
    }
  },
}));
