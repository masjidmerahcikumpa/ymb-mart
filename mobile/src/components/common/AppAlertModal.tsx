import React from 'react';
import { View, Text, Modal, TouchableOpacity, StyleSheet } from 'react-native';
import { CheckCircle2, AlertTriangle, XCircle, Info, HelpCircle } from 'lucide-react-native';
import { useAlertStore } from '@/stores/useAlertStore';
import { Colors } from '@/constants/theme';

export const AppAlertModal: React.FC = () => {
  const visible = useAlertStore((s) => s.visible);
  const options = useAlertStore((s) => s.options);
  const hide = useAlertStore((s) => s.hide);

  if (!options) return null;

  const type = options.type || 'info';
  const hasCancel = Boolean(options.cancelText) || type === 'confirm';
  const confirmLabel = options.confirmText || 'OK';
  const cancelLabel = options.cancelText || 'Batal';

  const iconConfig = {
    success: { bg: '#ECFDF5', color: '#059669', Icon: CheckCircle2 },
    warning: { bg: '#FFFBEB', color: '#D97706', Icon: AlertTriangle },
    error: { bg: '#FEF2F2', color: '#DC2626', Icon: XCircle },
    confirm: { bg: '#FDF2F4', color: Colors.light.primary, Icon: HelpCircle },
    info: { bg: '#EFF6FF', color: '#2563EB', Icon: Info },
  }[type];

  const IconComp = iconConfig.Icon;

  const handleConfirm = () => {
    const cb = options.onConfirm;
    hide();
    if (cb) cb();
  };

  const handleCancel = () => {
    const cb = options.onCancel;
    hide();
    if (cb) cb();
  };

  return (
    <Modal
      visible={visible}
      transparent
      animationType="fade"
      onRequestClose={hasCancel ? handleCancel : handleConfirm}
    >
      <View style={styles.overlay}>
        <View style={styles.card}>
          <View style={[styles.iconCircle, { backgroundColor: iconConfig.bg }]}>
            <IconComp size={30} color={iconConfig.color} />
          </View>

          <Text style={styles.title}>{options.title}</Text>
          {options.message ? <Text style={styles.message}>{options.message}</Text> : null}

          <View style={styles.btnRow}>
            {hasCancel && (
              <TouchableOpacity
                style={styles.cancelBtn}
                onPress={handleCancel}
                activeOpacity={0.8}
              >
                <Text style={styles.cancelText}>{cancelLabel}</Text>
              </TouchableOpacity>
            )}
            <TouchableOpacity
              style={[
                styles.confirmBtn,
                options.destructive && styles.destructiveBtn,
              ]}
              onPress={handleConfirm}
              activeOpacity={0.85}
            >
              <Text style={styles.confirmText}>{confirmLabel}</Text>
            </TouchableOpacity>
          </View>
        </View>
      </View>
    </Modal>
  );
};

const styles = StyleSheet.create({
  overlay: {
    flex: 1,
    backgroundColor: 'rgba(15, 23, 42, 0.55)',
    justifyContent: 'center',
    alignItems: 'center',
    padding: 24,
  },
  card: {
    width: '100%',
    maxWidth: 340,
    backgroundColor: '#FFFFFF',
    borderRadius: 22,
    paddingHorizontal: 22,
    paddingTop: 24,
    paddingBottom: 20,
    alignItems: 'center',
    shadowColor: '#000',
    shadowOffset: { width: 0, height: 10 },
    shadowOpacity: 0.18,
    shadowRadius: 20,
    elevation: 12,
  },
  iconCircle: {
    width: 58,
    height: 58,
    borderRadius: 29,
    justifyContent: 'center',
    alignItems: 'center',
    marginBottom: 14,
  },
  title: {
    fontSize: 16,
    fontWeight: '800',
    color: '#0F172A',
    textAlign: 'center',
    marginBottom: 6,
  },
  message: {
    fontSize: 13,
    color: '#475569',
    textAlign: 'center',
    lineHeight: 19,
    marginBottom: 20,
  },
  btnRow: {
    flexDirection: 'row',
    gap: 10,
    width: '100%',
    marginTop: 4,
  },
  cancelBtn: {
    flex: 1,
    paddingVertical: 12,
    borderRadius: 12,
    backgroundColor: '#F1F5F9',
    alignItems: 'center',
    justifyContent: 'center',
  },
  cancelText: {
    fontSize: 13,
    fontWeight: '700',
    color: '#475569',
  },
  confirmBtn: {
    flex: 1,
    paddingVertical: 12,
    borderRadius: 12,
    backgroundColor: Colors.light.primary,
    alignItems: 'center',
    justifyContent: 'center',
  },
  destructiveBtn: {
    backgroundColor: '#DC2626',
  },
  confirmText: {
    fontSize: 13,
    fontWeight: '800',
    color: '#FFFFFF',
  },
});
