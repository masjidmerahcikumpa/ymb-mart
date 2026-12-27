import React, { useState, useEffect } from 'react';
import {
  View,
  Text,
  Modal,
  TouchableOpacity,
  TextInput,
  Image,
  StyleSheet,
  ActivityIndicator,
  ScrollView,
} from 'react-native';
import {
  X,
  CheckCircle2,
  User,
  KeyRound,
  LogIn,
  UserPlus,
  AlertCircle,
  Mail,
} from 'lucide-react-native';

import { Colors, Spacing } from '@/constants/theme';
import { useAuthStore } from '@/stores/useAuthStore';

interface AuthModalProps {
  visible: boolean;
  onClose: () => void;
  onSuccess?: () => void;
}

export const AuthModal: React.FC<AuthModalProps> = ({ visible, onClose, onSuccess }) => {
  const login = useAuthStore((state) => state.login);
  const register = useAuthStore((state) => state.register);
  const user = useAuthStore((state) => state.user);

  const [mode, setMode] = useState<'login' | 'register' | 'success'>('login');
  const [phoneNumber, setPhoneNumber] = useState('');
  const [fullName, setFullName] = useState('');
  const [email, setEmail] = useState('');
  const [pin, setPin] = useState('');
  const [confirmPin, setConfirmPin] = useState('');
  const [isLoading, setIsLoading] = useState(false);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [successMsg, setSuccessMsg] = useState<string>('');

  useEffect(() => {
    if (visible) {
      setMode('login');
      setPhoneNumber('');
      setFullName('');
      setEmail('');
      setPin('');
      setConfirmPin('');
      setIsLoading(false);
      setErrorMsg(null);
      setSuccessMsg('');
    }
  }, [visible]);

  const switchMode = (next: 'login' | 'register') => {
    setMode(next);
    setErrorMsg(null);
    setPin('');
    setConfirmPin('');
  };

  const handleLogin = async () => {
    setErrorMsg(null);
    const cleaned = phoneNumber.replace(/[^0-9]/g, '');
    if (cleaned.length < 9) {
      setErrorMsg('Masukkan nomor WhatsApp/HP yang valid (minimal 9 digit).');
      return;
    }
    if (!/^[0-9]{4,6}$/.test(pin.trim())) {
      setErrorMsg('PIN harus berupa 4 sampai 6 digit angka.');
      return;
    }

    setIsLoading(true);
    try {
      const res = await login(phoneNumber, pin.trim());
      if (!res.success) {
        if (res.code === 'PIN_NOT_SET') {
          setMode('register');
          setPin('');
          setConfirmPin('');
          setErrorMsg('Nomor Anda sudah terdaftar di kasir tetapi belum memiliki PIN. Lengkapi nama lengkap & buat PIN baru untuk aktivasi.');
          return;
        }
        setErrorMsg(res.error || 'Gagal masuk. Periksa kembali nomor HP dan PIN.');
        return;
      }
      setSuccessMsg(res.message || 'Selamat datang kembali di BMart!');
      setMode('success');
      setTimeout(() => {
        onSuccess?.();
        onClose();
      }, 1200);
    } finally {
      setIsLoading(false);
    }
  };

  const handleRegister = async () => {
    setErrorMsg(null);
    if (fullName.trim().length < 2) {
      setErrorMsg('Nama lengkap minimal 2 karakter.');
      return;
    }
    const cleaned = phoneNumber.replace(/[^0-9]/g, '');
    if (cleaned.length < 9) {
      setErrorMsg('Masukkan nomor WhatsApp/HP yang valid (minimal 9 digit).');
      return;
    }
    if (!/^[0-9]{4,6}$/.test(pin.trim())) {
      setErrorMsg('Buat PIN berupa 4 sampai 6 digit angka.');
      return;
    }
    if (pin.trim() !== confirmPin.trim()) {
      setErrorMsg('Konfirmasi PIN tidak cocok.');
      return;
    }

    setIsLoading(true);
    try {
      const res = await register({
        name: fullName.trim(),
        phone: phoneNumber,
        pin: pin.trim(),
        email: email.trim() || undefined,
      });
      if (!res.success) {
        setErrorMsg(res.error || 'Gagal mendaftar member baru.');
        return;
      }
      setSuccessMsg(res.message || 'Pendaftaran member berhasil!');
      setMode('success');
      setTimeout(() => {
        onSuccess?.();
        onClose();
      }, 1300);
    } finally {
      setIsLoading(false);
    }
  };

  return (
    <Modal visible={visible} transparent animationType="fade" onRequestClose={onClose}>
      <View style={styles.backdrop}>
        <View style={styles.card}>
          {/* Top Header */}
          <View style={styles.header}>
            <View style={styles.logoRow}>
              <Image
                source={require('../../../assets/images/logo-bmart.png')}
                style={{ width: 76, height: 38 }}
                resizeMode="contain"
              />
              <View>
                <Text style={styles.title}>Member BMart</Text>
                <Text style={styles.subtitle}>Sinkron Poin Kasir & Belanja Online</Text>
              </View>
            </View>
            <TouchableOpacity onPress={onClose} style={styles.closeBtn} activeOpacity={0.7}>
              <X size={18} color={Colors.light.text} />
            </TouchableOpacity>
          </View>

          <ScrollView showsVerticalScrollIndicator={false} contentContainerStyle={styles.scrollContent}>
            {mode === 'success' ? (
              <View style={styles.successBox}>
                <View style={styles.successIconCircle}>
                  <CheckCircle2 size={42} color="#059669" />
                </View>
                <Text style={styles.successTitle}>Berhasil Masuk!</Text>
                <Text style={styles.successDesc}>{successMsg}</Text>
                <View style={styles.memberSummaryBox}>
                  <Text style={styles.memberSummaryName}>{user.name}</Text>
                  <Text style={styles.memberSummaryMeta}>
                    {user.memberId} • {user.tier} • {user.points.toLocaleString('id-ID')} Poin
                  </Text>
                </View>
              </View>
            ) : (
              <View style={styles.body}>
                {/* Mode Switcher Tabs */}
                <View style={styles.tabRow}>
                  <TouchableOpacity
                    style={[styles.tabBtn, mode === 'login' && styles.tabBtnActive]}
                    onPress={() => switchMode('login')}
                    activeOpacity={0.8}
                  >
                    <LogIn size={15} color={mode === 'login' ? '#FFFFFF' : Colors.light.textSecondary} />
                    <Text style={[styles.tabText, mode === 'login' && styles.tabTextActive]}>
                      Masuk
                    </Text>
                  </TouchableOpacity>

                  <TouchableOpacity
                    style={[styles.tabBtn, mode === 'register' && styles.tabBtnActive]}
                    onPress={() => switchMode('register')}
                    activeOpacity={0.8}
                  >
                    <UserPlus size={15} color={mode === 'register' ? '#FFFFFF' : Colors.light.textSecondary} />
                    <Text style={[styles.tabText, mode === 'register' && styles.tabTextActive]}>
                      Daftar Member
                    </Text>
                  </TouchableOpacity>
                </View>

                <Text style={styles.sectionDesc}>
                  {mode === 'login'
                    ? 'Masuk dengan nomor HP & PIN yang sudah terdaftar untuk sinkronisasi poin dan alamat.'
                    : 'Daftar member gratis. Jika nomor Anda sudah pernah didaftarkan kasir, poin otomatis tersambung.'}
                </Text>

                {/* Error Banner */}
                {errorMsg ? (
                  <View style={styles.errorBox}>
                    <AlertCircle size={16} color="#DC2626" />
                    <Text style={styles.errorText}>{errorMsg}</Text>
                  </View>
                ) : null}

                {/* Full Name (Register Only) */}
                {mode === 'register' && (
                  <View style={styles.inputGroup}>
                    <Text style={styles.inputLabel}>Nama Lengkap / Jamaah</Text>
                    <View style={styles.textInputRow}>
                      <User size={18} color="#94A3B8" />
                      <TextInput
                        style={styles.textInput}
                        placeholder="Contoh: H. Ahmad Syarif"
                        placeholderTextColor="#94A3B8"
                        value={fullName}
                        onChangeText={setFullName}
                      />
                    </View>
                  </View>
                )}

                {/* Optional Email (Register Only) */}
                {mode === 'register' && (
                  <View style={styles.inputGroup}>
                    <Text style={styles.inputLabel}>Email (Opsional)</Text>
                    <View style={styles.textInputRow}>
                      <Mail size={18} color="#94A3B8" />
                      <TextInput
                        style={styles.textInput}
                        placeholder="contoh@email.com"
                        placeholderTextColor="#94A3B8"
                        keyboardType="email-address"
                        autoCapitalize="none"
                        value={email}
                        onChangeText={setEmail}
                      />
                    </View>
                  </View>
                )}

                {/* Phone Number */}
                <View style={styles.inputGroup}>
                  <Text style={styles.inputLabel}>Nomor WhatsApp / HP</Text>
                  <View style={styles.phoneInputRow}>
                    <View style={styles.countryCodeBadge}>
                      <Text style={{ fontSize: 15 }}>🇮🇩</Text>
                      <Text style={styles.countryCodeText}>+62</Text>
                    </View>
                    <TextInput
                      style={styles.phoneInput}
                      placeholder="081234567890"
                      placeholderTextColor="#94A3B8"
                      keyboardType="phone-pad"
                      value={phoneNumber}
                      onChangeText={setPhoneNumber}
                    />
                  </View>
                </View>

                {/* PIN */}
                <View style={styles.inputGroup}>
                  <Text style={styles.inputLabel}>
                    {mode === 'login' ? 'PIN (4–6 digit angka)' : 'Buat PIN (4–6 digit angka)'}
                  </Text>
                  <View style={styles.textInputRow}>
                    <KeyRound size={18} color="#94A3B8" />
                    <TextInput
                      style={styles.textInput}
                      placeholder="••••••"
                      placeholderTextColor="#94A3B8"
                      keyboardType="number-pad"
                      secureTextEntry
                      maxLength={6}
                      value={pin}
                      onChangeText={setPin}
                    />
                  </View>
                </View>

                {/* Confirm PIN (Register Only) */}
                {mode === 'register' && (
                  <View style={styles.inputGroup}>
                    <Text style={styles.inputLabel}>Konfirmasi PIN</Text>
                    <View style={styles.textInputRow}>
                      <KeyRound size={18} color="#94A3B8" />
                      <TextInput
                        style={styles.textInput}
                        placeholder="Ulangi PIN"
                        placeholderTextColor="#94A3B8"
                        keyboardType="number-pad"
                        secureTextEntry
                        maxLength={6}
                        value={confirmPin}
                        onChangeText={setConfirmPin}
                      />
                    </View>
                  </View>
                )}

                {/* Submit Button */}
                <TouchableOpacity
                  style={[styles.primaryBtn, isLoading && styles.btnDisabled]}
                  onPress={mode === 'login' ? handleLogin : handleRegister}
                  disabled={isLoading}
                  activeOpacity={0.85}
                >
                  {isLoading ? (
                    <ActivityIndicator color="#FFFFFF" size="small" />
                  ) : mode === 'login' ? (
                    <>
                      <LogIn size={18} color="#FFFFFF" />
                      <Text style={styles.primaryBtnText}>Masuk ke Akun Member</Text>
                    </>
                  ) : (
                    <>
                      <UserPlus size={18} color="#FFFFFF" />
                      <Text style={styles.primaryBtnText}>Daftar & Masuk Sekarang</Text>
                    </>
                  )}
                </TouchableOpacity>

                {/* Helper Switch Link */}
                <TouchableOpacity
                  style={styles.switchLinkBtn}
                  onPress={() => switchMode(mode === 'login' ? 'register' : 'login')}
                  activeOpacity={0.7}
                >
                  <Text style={styles.switchLinkText}>
                    {mode === 'login'
                      ? 'Belum punya akun member? Daftar gratis di sini'
                      : 'Sudah punya akun & PIN? Masuk di sini'}
                  </Text>
                </TouchableOpacity>
                {mode === 'login' && (
                  <Text style={{ fontSize: 11, color: '#64748B', textAlign: 'center', marginTop: 6 }}>
                    Lupa PIN? Silakan hubungi kasir/admin BMart untuk bantuan reset PIN member.
                  </Text>
                )}
              </View>
            )}
          </ScrollView>
        </View>
      </View>
    </Modal>
  );
};

const styles = StyleSheet.create({
  backdrop: {
    flex: 1,
    backgroundColor: 'rgba(9, 13, 22, 0.7)',
    justifyContent: 'center',
    alignItems: 'center',
    padding: Spacing.md,
  },
  card: {
    width: '100%',
    maxWidth: 420,
    maxHeight: '88%',
    backgroundColor: '#FFFFFF',
    borderRadius: 24,
    overflow: 'hidden',
  },
  header: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: Spacing.lg,
    paddingTop: Spacing.lg,
    paddingBottom: Spacing.md,
    borderBottomWidth: 1,
    borderBottomColor: '#F1F5F9',
  },
  logoRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
  },
  mosqueBadge: {
    width: 40,
    height: 40,
    borderRadius: 12,
    backgroundColor: Colors.light.primaryLight,
    alignItems: 'center',
    justifyContent: 'center',
  },
  title: {
    fontSize: 16,
    fontWeight: '800',
    color: Colors.light.text,
  },
  subtitle: {
    fontSize: 11,
    color: Colors.light.textMuted,
    marginTop: 1,
  },
  closeBtn: {
    width: 32,
    height: 32,
    borderRadius: 16,
    backgroundColor: '#F1F5F9',
    alignItems: 'center',
    justifyContent: 'center',
  },
  scrollContent: {
    padding: Spacing.lg,
  },
  body: {
    gap: 12,
  },
  tabRow: {
    flexDirection: 'row',
    backgroundColor: '#F1F5F9',
    borderRadius: 12,
    padding: 4,
    gap: 4,
  },
  tabBtn: {
    flex: 1,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 6,
    paddingVertical: 9,
    borderRadius: 9,
  },
  tabBtnActive: {
    backgroundColor: Colors.light.primary,
  },
  tabText: {
    fontSize: 12,
    fontWeight: '700',
    color: Colors.light.textSecondary,
  },
  tabTextActive: {
    color: '#FFFFFF',
  },
  sectionDesc: {
    fontSize: 12,
    color: Colors.light.textMuted,
    lineHeight: 17,
  },
  errorBox: {
    flexDirection: 'row',
    alignItems: 'flex-start',
    gap: 8,
    backgroundColor: '#FEF2F2',
    borderWidth: 1,
    borderColor: '#FECACA',
    borderRadius: 10,
    padding: 10,
  },
  errorText: {
    flex: 1,
    fontSize: 12,
    fontWeight: '600',
    color: '#B91C1C',
    lineHeight: 17,
  },
  inputGroup: {
    gap: 6,
  },
  inputLabel: {
    fontSize: 12,
    fontWeight: '700',
    color: Colors.light.text,
  },
  phoneInputRow: {
    flexDirection: 'row',
    alignItems: 'center',
    backgroundColor: '#F8FAFC',
    borderWidth: 1,
    borderColor: '#E2E8F0',
    borderRadius: 12,
    overflow: 'hidden',
  },
  countryCodeBadge: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    paddingHorizontal: 12,
    paddingVertical: 11,
    backgroundColor: '#F1F5F9',
    borderRightWidth: 1,
    borderRightColor: '#E2E8F0',
  },
  countryCodeText: {
    fontSize: 13,
    fontWeight: '700',
    color: Colors.light.text,
  },
  phoneInput: {
    flex: 1,
    paddingHorizontal: 12,
    paddingVertical: 11,
    fontSize: 14,
    color: Colors.light.text,
  },
  textInputRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 10,
    backgroundColor: '#F8FAFC',
    borderWidth: 1,
    borderColor: '#E2E8F0',
    borderRadius: 12,
    paddingHorizontal: 12,
  },
  textInput: {
    flex: 1,
    paddingVertical: 11,
    fontSize: 14,
    color: Colors.light.text,
  },
  primaryBtn: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    gap: 8,
    backgroundColor: Colors.light.primary,
    paddingVertical: 13,
    borderRadius: 12,
    marginTop: 4,
  },
  btnDisabled: {
    opacity: 0.65,
  },
  primaryBtnText: {
    fontSize: 14,
    fontWeight: '800',
    color: '#FFFFFF',
  },
  switchLinkBtn: {
    alignItems: 'center',
    paddingVertical: 6,
  },
  switchLinkText: {
    fontSize: 12,
    fontWeight: '700',
    color: Colors.light.primary,
  },
  successBox: {
    alignItems: 'center',
    paddingVertical: 20,
    gap: 10,
  },
  successIconCircle: {
    width: 72,
    height: 72,
    borderRadius: 36,
    backgroundColor: '#ECFDF5',
    alignItems: 'center',
    justifyContent: 'center',
  },
  successTitle: {
    fontSize: 18,
    fontWeight: '800',
    color: Colors.light.text,
  },
  successDesc: {
    fontSize: 13,
    color: Colors.light.textMuted,
    textAlign: 'center',
  },
  memberSummaryBox: {
    marginTop: 6,
    backgroundColor: '#FDF7F8',
    borderWidth: 1,
    borderColor: '#FBCFE8',
    borderRadius: 12,
    paddingHorizontal: 16,
    paddingVertical: 10,
    alignItems: 'center',
  },
  memberSummaryName: {
    fontSize: 14,
    fontWeight: '800',
    color: Colors.light.primary,
  },
  memberSummaryMeta: {
    fontSize: 11,
    fontWeight: '600',
    color: Colors.light.textSecondary,
    marginTop: 2,
  },
});
