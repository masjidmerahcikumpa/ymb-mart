import { create } from 'zustand';

export type AppAlertType = 'info' | 'success' | 'warning' | 'error' | 'confirm';

export interface AppAlertOptions {
  title: string;
  message?: string;
  type?: AppAlertType;
  confirmText?: string;
  cancelText?: string;
  destructive?: boolean;
  onConfirm?: () => void;
  onCancel?: () => void;
}

interface AlertState {
  visible: boolean;
  options: AppAlertOptions | null;
  show: (options: AppAlertOptions) => void;
  hide: () => void;
}

export const useAlertStore = create<AlertState>((set) => ({
  visible: false,
  options: null,
  show: (options) => set({ visible: true, options }),
  hide: () => set({ visible: false }),
}));

export function showAppAlert(options: AppAlertOptions) {
  useAlertStore.getState().show(options);
}
