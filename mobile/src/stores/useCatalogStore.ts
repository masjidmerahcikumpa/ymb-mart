import { create } from 'zustand';
import { fetchCategories, fetchProducts } from '@/services/api';
import { Category, Product } from '@/types/product';

interface CatalogState {
  categories: Category[];
  products: Product[];
  isLoading: boolean;
  hasLoaded: boolean;
  loadCatalog: (force?: boolean) => Promise<void>;
}

export const useCatalogStore = create<CatalogState>((set, get) => ({
  categories: [],
  products: [],
  isLoading: false,
  hasLoaded: false,

  loadCatalog: async (force = false) => {
    const { hasLoaded, isLoading } = get();
    if (isLoading) return;
    if (hasLoaded && !force) return;

    set({ isLoading: !hasLoaded });
    try {
      const [cats, prods] = await Promise.all([
        fetchCategories(),
        fetchProducts(),
      ]);
      set({
        categories: cats,
        products: prods,
        hasLoaded: true,
        isLoading: false,
      });
    } catch (err) {
      console.warn('[CatalogStore] loadCatalog error:', err);
      set({ isLoading: false, hasLoaded: true });
    }
  },
}));
