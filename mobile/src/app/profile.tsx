import React, { useState, useMemo, useCallback } from 'react';
import {
  View,
  Text,
  ScrollView,
  TouchableOpacity,
  StyleSheet,
  StatusBar,
  Modal,
  TextInput,
  ActivityIndicator,
  Linking,
} from 'react-native';
import { SafeAreaView } from 'react-native-safe-area-context';
import { useRouter, useFocusEffect } from 'expo-router';
import * as Clipboard from 'expo-clipboard';
import Constants from 'expo-constants';
import {
  ArrowLeft,
  QrCode,
  Sparkles,
  ChevronRight,
  MapPin,
  Receipt,
  HelpCircle,
  ShieldCheck,
  X,
  Copy,
  LogOut,
  UserCheck,
  KeyRound,
  Edit2,
} from 'lucide-react-native';

import { Colors, Spacing } from '@/constants/theme';
import { formatRupiah } from '@/utils/currency';
import { BottomNavBar } from '@/components/common/BottomNavBar';
import { AddressModal } from '@/components/common/AddressModal';
import { AuthModal } from '@/components/common/AuthModal';
import { LocalQRCode, LocalBarcode } from '@/components/common/LocalQRCode';
import { useAddressStore } from '@/stores/useAddressStore';
import { showAppAlert } from '@/stores/useAlertStore';
import { fetchStoreDeliveryConfig, changeMobilePin } from '@/services/api';
import { DEFAULT_STORE_DELIVERY_CONFIG, StoreDeliveryConfig } from '@/utils/location';
import { useAuthStore } from '@/stores/useAuthStore';

export default function ProfileScreen() {
  const router = useRouter();

  const user = useAuthStore((state) => state.user);
  const isAuthenticated = useAuthStore((state) => state.isAuthenticated);
  const logout = useAuthStore((state) => state.logout);
  const refreshProfile = useAuthStore((state) => state.refreshProfile);
  const saveProfile = useAuthStore((state) => state.saveProfile);

  const [showQrModal, setShowQrModal] = useState(false);
  const [showAddressModal, setShowAddressModal] = useState(false);
  const [showAuthModal, setShowAuthModal] = useState(false);
  const [showEditProfileModal, setShowEditProfileModal] = useState(false);
  const [showChangePinModal, setShowChangePinModal] = useState(false);
  const [storePhone, setStorePhone] = useState('');
  const [storeConfig, setStoreConfig] = useState<StoreDeliveryConfig>(
    DEFAULT_STORE_DELIVERY_CONFIG
  );

  // Edit Profile form state
  const [editName, setEditName] = useState('');
  const [editEmail, setEditEmail] = useState('');
  const [isSavingProfile, setIsSavingProfile] = useState(false);

  // Change PIN form state
  const [oldPin, setOldPin] = useState('');
  const [newPin, setNewPin] = useState('');
  const [confirmNewPin, setConfirmNewPin] = useState('');
  const [isChangingPin, setIsChangingPin] = useState(false);

  const appVersion = Constants.expoConfig?.version || '1.0.0';

  useFocusEffect(
    useCallback(() => {
      if (isAuthenticated) {
        refreshProfile().catch(() => {});
      }
    }, [isAuthenticated, refreshProfile])
  );

  React.useEffect(() => {
    fetchStoreDeliveryConfig().then((cfg) => {
      if (cfg.storePhone) setStorePhone(cfg.storePhone);
      setStoreConfig({
        storeLat: cfg.storeLat,
        storeLng: cfg.storeLng,
        maxDeliveryKm: cfg.maxDeliveryKm,
      });
    });
  }, []);

  const handleOpenCS = () => {
    const clean = storePhone.replace(/[^0-9]/g, '');
    if (clean) {
      const wa = clean.startsWith('0') ? `62${clean.slice(1)}` : clean;
      Linking.openURL(`https://wa.me/${wa}?text=${encodeURIComponent('Assalamualaikum, saya butuh bantuan terkait Baiturrahman Mart.')}`).catch(() => {
        showAppAlert({
          type: 'info',
          title: 'CS Baiturrahman Mart',
          message: `Hubungi WhatsApp resmi toko: ${storePhone}`,
        });
      });
    } else {
      showAppAlert({
        type: 'info',
        title: 'CS Baiturrahman Mart',
        message: 'Nomor WhatsApp CS toko belum diatur di Pengaturan POS Admin. Silakan hubungi kasir Masjid Baiturrahman.',
      });
    }
  };

  const selectedAddress = useAddressStore((state) => state.getSelectedAddress());

  const initials = useMemo(() => {
    return (
      user.name
        .split(' ')
        .map((n) => n[0])
        .filter(Boolean)
        .slice(0, 2)
        .join('')
        .toUpperCase() || 'YM'
    );
  }, [user.name]);

  const handleCopyMemberId = async () => {
    if (!user.memberId) {
      showAppAlert({
        type: 'info',
        title: 'Mode Tamu',
        message: 'Masuk akun member terlebih dahulu untuk mendapatkan Nomor Member.',
      });
      return;
    }
    try {
      await Clipboard.setStringAsync(user.memberId);
      showAppAlert({
        type: 'success',
        title: 'Disalin ke Clipboard',
        message: `Nomor Member ${user.memberId} berhasil disalin.`,
      });
    } catch {
      showAppAlert({
        type: 'info',
        title: 'Nomor Member',
        message: `Nomor Member Anda: ${user.memberId}`,
      });
    }
  };

  const handleOpenEditProfile = () => {
    setEditName(user.name || '');
    setEditEmail(user.email || '');
    setShowEditProfileModal(true);
  };

  const handleSaveProfile = async () => {
    if (editName.trim().length < 2) {
      showAppAlert({
        type: 'warning',
        title: 'Nama Tidak Valid',
        message: 'Nama lengkap minimal 2 karakter.',
      });
      return;
    }
    setIsSavingProfile(true);
    try {
      const res = await saveProfile({
        name: editName.trim(),
        email: editEmail.trim() || undefined,
      });
      if (!res.success) {
        showAppAlert({
          type: 'error',
          title: 'Gagal Menyimpan Profil',
          message: res.error || 'Terjadi kesalahan saat menyimpan profil.',
        });
        return;
      }
      setShowEditProfileModal(false);
      showAppAlert({
        type: 'success',
        title: 'Profil Diperbarui',
        message: res.message || 'Data profil member berhasil disimpan.',
      });
    } finally {
      setIsSavingProfile(false);
    }
  };

  const handleSubmitChangePin = async () => {
    if (!/^[0-9]{4,6}$/.test(oldPin.trim()) || !/^[0-9]{4,6}$/.test(newPin.trim())) {
      showAppAlert({
        type: 'warning',
        title: 'Format PIN Salah',
        message: 'PIN lama dan PIN baru harus 4–6 digit angka.',
      });
      return;
    }
    if (newPin.trim() !== confirmNewPin.trim()) {
      showAppAlert({
        type: 'warning',
        title: 'Konfirmasi Tidak Cocok',
        message: 'PIN baru dan konfirmasi PIN tidak sama.',
      });
      return;
    }
    setIsChangingPin(true);
    try {
      const res = await changeMobilePin({
        old_pin: oldPin.trim(),
        new_pin: newPin.trim(),
      });
      if (!res.success) {
        showAppAlert({
          type: 'error',
          title: 'Gagal Mengubah PIN',
          message: res.error || 'Periksa kembali PIN lama Anda.',
        });
        return;
      }
      setOldPin('');
      setNewPin('');
      setConfirmNewPin('');
      setShowChangePinModal(false);
      showAppAlert({
        type: 'success',
        title: 'PIN Diperbarui',
        message: 'PIN akun member Anda berhasil diperbarui.',
      });
    } finally {
      setIsChangingPin(false);
    }
  };

  const handleLogout = () => {
    showAppAlert({
      type: 'confirm',
      title: 'Konfirmasi Keluar',
      message: 'Apakah Anda yakin ingin keluar dari akun member ini?',
      cancelText: 'Batal',
      confirmText: 'Keluar',
      destructive: true,
      onConfirm: () => {
        logout();
        showAppAlert({
          type: 'info',
          title: 'Berhasil Keluar',
          message: 'Anda sekarang dalam mode tamu.',
        });
      },
    });
  };

  return (
    <SafeAreaView style={styles.safeArea} edges={['top', 'left', 'right']}>
      <StatusBar barStyle="dark-content" backgroundColor="#FFFFFF" />

      {/* Top Navbar */}
      <View style={styles.navBar}>
        <TouchableOpacity
          style={styles.navBtn}
          onPress={() => router.push('/')}
          activeOpacity={0.7}
        >
          <ArrowLeft size={20} color={Colors.light.text} />
        </TouchableOpacity>
        <Text style={styles.navTitle}>Profil & Kartu Member</Text>
        <TouchableOpacity
          style={styles.navBtn}
          onPress={() => setShowQrModal(true)}
          activeOpacity={0.7}
        >
          <QrCode size={20} color={Colors.light.primary} />
        </TouchableOpacity>
      </View>

      <ScrollView
        style={styles.scrollView}
        contentContainerStyle={styles.scrollContent}
        showsVerticalScrollIndicator={false}
      >
        {/* 1. Header Profile Info */}
        <View style={styles.profileHeader}>
          <View style={styles.avatarCircle}>
            <Text style={styles.avatarInitials}>{initials}</Text>
          </View>
          <View style={styles.profileInfo}>
            <View style={styles.nameRow}>
              <Text style={styles.profileName}>{user.name}</Text>
              <View style={styles.goldBadge}>
                <Sparkles size={11} color="#735C00" fill="#735C00" />
                <Text style={styles.goldBadgeText}>{user.tier}</Text>
              </View>
            </View>
            <Text style={styles.profilePhone}>
              {user.phone ? `+62 ${user.phone.replace(/^0/, '')}` : 'Mode Tamu'} • Jamaah Masjid Baiturrahman
            </Text>
          </View>
        </View>

        {/* Guest Banner if not authenticated */}
        {!isAuthenticated && (
          <View style={styles.guestBanner}>
            <View style={styles.guestBannerLeft}>
              <Sparkles size={20} color="#735C00" />
              <View style={{ flex: 1 }}>
                <Text style={styles.guestBannerTitle}>Belum Masuk Member YMB</Text>
                <Text style={styles.guestBannerSub}>Masuk via WhatsApp untuk kumpulkan poin & cek riwayat transaksi.</Text>
              </View>
            </View>
            <TouchableOpacity
              style={styles.guestLoginBtn}
              onPress={() => setShowAuthModal(true)}
              activeOpacity={0.8}
            >
              <Text style={styles.guestLoginBtnText}>Masuk Akun</Text>
            </TouchableOpacity>
          </View>
        )}

        {/* 2. Digital Membership Card (YMB Gold) */}
        <View style={styles.goldCard}>
          {/* Card Top */}
          <View style={styles.cardTopRow}>
            <View>
              <Text style={styles.cardBrand}>BAITURRAHMAN MART</Text>
              <Text style={styles.cardSub}>Kartu Anggota Digital • {user.tier}</Text>
            </View>
            <View style={styles.chipGraphic}>
              <View style={styles.chipInner} />
            </View>
          </View>

          {/* Member ID & Barcode Area */}
          <View style={styles.memberIdSection}>
            <Text style={styles.idLabel}>NOMOR MEMBER</Text>
            <View style={styles.idRow}>
              <Text style={styles.idNumber}>{user.memberId}</Text>
              <TouchableOpacity onPress={handleCopyMemberId} activeOpacity={0.7}>
                <Copy size={15} color="#5C4500" />
              </TouchableOpacity>
            </View>

            {/* Deterministic Local Barcode Graphic */}
            <TouchableOpacity
              style={styles.barcodeBox}
              onPress={() => setShowQrModal(true)}
              activeOpacity={0.85}
            >
              <View style={styles.barcodeLines}>
                <LocalBarcode value={user.memberId || 'YMB-GUEST'} height={34} color="#2D1F00" />
              </View>
              <View style={styles.scanPrompt}>
                <QrCode size={13} color="#2D1F00" />
                <Text style={styles.scanPromptText}>Ketuk untuk Tampilkan QR Kasir</Text>
              </View>
            </TouchableOpacity>
          </View>

          {/* Points & Tier Progress */}
          <View style={styles.cardBottomRow}>
            <View>
              <Text style={styles.pointsLabel}>SALDO POIN YMB</Text>
              <Text style={styles.pointsValue}>
                {user.points.toLocaleString('id-ID')} <Text style={styles.pointsUnit}>Poin</Text>
              </Text>
              <Text style={styles.pointRupiah}>≈ Setara {formatRupiah(user.points * 10)}</Text>
            </View>
            <TouchableOpacity
              style={styles.qrIconBtn}
              onPress={() => setShowQrModal(true)}
              activeOpacity={0.8}
            >
              <QrCode size={24} color="#5C4500" />
            </TouchableOpacity>
          </View>

          {/* Progress bar to Platinum */}
          <View style={styles.progressContainer}>
            <View style={styles.progressTrack}>
              <View style={[styles.progressFill, { width: `${Math.min(100, (user.points / 2000) * 100)}%` }]} />
            </View>
            <Text style={styles.progressText}>
              {user.points >= 2000
                ? 'Level Maksimal: PLATINUM MEMBER'
                : `Kurang ${(2000 - user.points).toLocaleString('id-ID')} poin lagi menuju PLATINUM`}
            </Text>
          </View>
        </View>

        {/* 3. Honest POS Points Info Card */}
        <View style={styles.sectionWrap}>
          <View style={styles.sectionHeaderRow}>
            <View style={styles.sectionTitleRow}>
              <ShieldCheck size={18} color="#059669" />
              <Text style={styles.sectionTitle}>Cara Pakai Poin Member</Text>
            </View>
          </View>
          <View style={styles.rewardCard}>
            <View style={styles.rewardLeft}>
              <View style={[styles.rewardIconCircle, { backgroundColor: '#ECFDF5' }]}>
                <QrCode size={20} color="#059669" />
              </View>
              <View style={styles.rewardTextWrap}>
                <Text style={styles.rewardTitle}>Tukar Poin Langsung di Kasir Toko</Text>
                <Text style={styles.rewardDesc}>
                  Setiap belanja Rp 1.000 otomatis mendapat 1 poin. Tunjukkan QR Member di atas kepada kasir Baiturrahman Mart untuk penukaran voucher atau promo langsung.
                </Text>
              </View>
            </View>
          </View>
        </View>

        {/* 4. Menu & Settings List */}
        <View style={styles.sectionWrap}>
          <Text style={styles.menuGroupTitle}>PENGATURAN & AKTIVITAS</Text>

          <View style={styles.menuContainer}>
            {/* Alamat Tersimpan */}
            <TouchableOpacity
              style={styles.menuItem}
              onPress={() => setShowAddressModal(true)}
              activeOpacity={0.7}
            >
              <View style={styles.menuItemLeft}>
                <View style={styles.menuIconWrap}>
                  <MapPin size={18} color={Colors.light.primary} />
                </View>
                <View>
                  <Text style={styles.menuItemTitle}>Daftar Alamat Pengiriman</Text>
                  <Text style={styles.menuItemSub}>
                    {selectedAddress
                      ? `Alamat aktif: ${selectedAddress.label} (${selectedAddress.recipientName})`
                      : 'Belum ada alamat tersimpan — ketuk untuk menambah'}
                  </Text>
                </View>
              </View>
              <ChevronRight size={18} color={Colors.light.textMuted} />
            </TouchableOpacity>

            <View style={styles.menuDivider} />

            {/* Riwayat Pesanan */}
            <TouchableOpacity
              style={styles.menuItem}
              onPress={() => router.push('/order/history' as any)}
              activeOpacity={0.7}
            >
              <View style={styles.menuItemLeft}>
                <View style={styles.menuIconWrap}>
                  <Receipt size={18} color={Colors.light.primary} />
                </View>
                <View>
                  <Text style={styles.menuItemTitle}>Status & Riwayat Pesanan</Text>
                  <Text style={styles.menuItemSub}>Lacak kurir atau cek struk transaksi</Text>
                </View>
              </View>
              <ChevronRight size={18} color={Colors.light.textMuted} />
            </TouchableOpacity>

            <View style={styles.menuDivider} />

            {/* Hubungi CS Toko */}
            <TouchableOpacity
              style={styles.menuItem}
              onPress={handleOpenCS}
              activeOpacity={0.7}
            >
              <View style={styles.menuItemLeft}>
                <View style={styles.menuIconWrap}>
                  <HelpCircle size={18} color={Colors.light.primary} />
                </View>
                <View>
                  <Text style={styles.menuItemTitle}>Bantuan & CS Toko</Text>
                  <Text style={styles.menuItemSub}>Bantuan komplain barang / konfirmasi kurir</Text>
                </View>
              </View>
              <ChevronRight size={18} color={Colors.light.textMuted} />
            </TouchableOpacity>

            <View style={styles.menuDivider} />

            {/* Ganti Akun / Masuk WhatsApp */}
            <TouchableOpacity
              style={styles.menuItem}
              onPress={() => setShowAuthModal(true)}
              activeOpacity={0.7}
            >
              <View style={styles.menuItemLeft}>
                <View style={[styles.menuIconWrap, { backgroundColor: '#ECFDF5' }]}>
                  <UserCheck size={18} color={Colors.light.primary} />
                </View>
                <View>
                  <Text style={styles.menuItemTitle}>
                    {isAuthenticated ? 'Ganti Akun Member / Nomor WhatsApp' : 'Masuk Akun Member'}
                  </Text>
                  <Text style={styles.menuItemSub}>Login menggunakan Nomor HP & PIN</Text>
                </View>
              </View>
              <ChevronRight size={18} color={Colors.light.textMuted} />
            </TouchableOpacity>

            {/* Edit Profil & Ganti PIN (jika sudah login) */}
            {isAuthenticated && (
              <>
                <View style={styles.menuDivider} />
                <TouchableOpacity
                  style={styles.menuItem}
                  onPress={handleOpenEditProfile}
                  activeOpacity={0.7}
                >
                  <View style={styles.menuItemLeft}>
                    <View style={styles.menuIconWrap}>
                      <Edit2 size={18} color={Colors.light.primary} />
                    </View>
                    <View>
                      <Text style={styles.menuItemTitle}>Edit Profil Member</Text>
                      <Text style={styles.menuItemSub}>Perbarui nama lengkap & email</Text>
                    </View>
                  </View>
                  <ChevronRight size={18} color={Colors.light.textMuted} />
                </TouchableOpacity>

                <View style={styles.menuDivider} />
                <TouchableOpacity
                  style={styles.menuItem}
                  onPress={() => {
                    setOldPin('');
                    setNewPin('');
                    setConfirmNewPin('');
                    setShowChangePinModal(true);
                  }}
                  activeOpacity={0.7}
                >
                  <View style={styles.menuItemLeft}>
                    <View style={styles.menuIconWrap}>
                      <KeyRound size={18} color={Colors.light.primary} />
                    </View>
                    <View>
                      <Text style={styles.menuItemTitle}>Ganti PIN Akun</Text>
                      <Text style={styles.menuItemSub}>Ubah PIN login 4–6 digit angka</Text>
                    </View>
                  </View>
                  <ChevronRight size={18} color={Colors.light.textMuted} />
                </TouchableOpacity>
              </>
            )}

            {/* Keluar Akun (jika sedang login) */}
            {isAuthenticated && (
              <>
                <View style={styles.menuDivider} />
                <TouchableOpacity
                  style={styles.menuItem}
                  onPress={handleLogout}
                  activeOpacity={0.7}
                >
                  <View style={styles.menuItemLeft}>
                    <View style={[styles.menuIconWrap, { backgroundColor: '#FEF2F2' }]}>
                      <LogOut size={18} color={Colors.light.danger} />
                    </View>
                    <View>
                      <Text style={[styles.menuItemTitle, { color: Colors.light.danger }]}>
                        Keluar dari Akun
                      </Text>
                      <Text style={styles.menuItemSub}>Beralih ke mode belanja tamu</Text>
                    </View>
                  </View>
                  <ChevronRight size={18} color={Colors.light.textMuted} />
                </TouchableOpacity>
              </>
            )}
          </View>
        </View>

        {/* Version info */}
        <View style={styles.versionBox}>
          <Text style={styles.versionText}>Baiturrahman Mart Mobile • Versi {appVersion}</Text>
          <Text style={styles.copyrightText}>© 2026 Masjid Jami' Baiturrahman Sukmajaya Depok</Text>
        </View>

        <View style={{ height: 100 }} />
      </ScrollView>

      {/* QR Code Modal for In-Store Cashier Scan */}
      <Modal visible={showQrModal} transparent animationType="fade" onRequestClose={() => setShowQrModal(false)}>
        <View style={styles.modalOverlay}>
          <View style={styles.qrModalCard}>
            <View style={styles.qrModalHeader}>
              <View>
                <Text style={styles.qrModalTitle}>QR Member {user.tier}</Text>
                <Text style={styles.qrModalSub}>Tunjukkan ke kasir saat membayar di toko</Text>
              </View>
              <TouchableOpacity onPress={() => setShowQrModal(false)} style={styles.qrCloseBtn}>
                <X size={18} color={Colors.light.text} />
              </TouchableOpacity>
            </View>

            {/* Offline Scannable Local Member QR Code */}
            <View style={styles.qrBox}>
              <View style={styles.qrImageContainer}>
                <LocalQRCode value={user.memberId || 'YMB-MEMBER'} size={200} />
                {/* Center Mosque Emblem Overlay */}
                <View style={styles.qrCenterLogo}>
                  <Text style={{ fontSize: 18 }}>🕌</Text>
                </View>
              </View>

              <Text style={styles.qrMemberNo}>{user.memberId || '-'}</Text>
              <Text style={styles.qrMemberName}>{user.name} • {user.points.toLocaleString('id-ID')} Poin</Text>
            </View>

            <View style={styles.qrBenefitBox}>
              <ShieldCheck size={16} color="#059669" />
              <Text style={styles.qrBenefitText}>Dapatkan 1 Poin setiap belanja Rp 1.000 di kasir</Text>
            </View>

            <TouchableOpacity style={styles.doneBtn} onPress={() => setShowQrModal(false)} activeOpacity={0.85}>
              <Text style={styles.doneBtnText}>Tutup</Text>
            </TouchableOpacity>
          </View>
        </View>
      </Modal>

      {/* Address Selection Modal */}
      <AddressModal
        visible={showAddressModal}
        onClose={() => setShowAddressModal(false)}
        storeConfig={storeConfig}
      />

      {/* Edit Profile Modal */}
      <Modal visible={showEditProfileModal} transparent animationType="fade" onRequestClose={() => setShowEditProfileModal(false)}>
        <View style={styles.modalOverlay}>
          <View style={styles.qrModalCard}>
            <View style={styles.qrModalHeader}>
              <Text style={styles.qrModalTitle}>Edit Profil Member</Text>
              <TouchableOpacity onPress={() => setShowEditProfileModal(false)} style={styles.qrCloseBtn}>
                <X size={18} color={Colors.light.text} />
              </TouchableOpacity>
            </View>
            <View style={{ gap: 10, marginVertical: 12 }}>
              <Text style={{ fontSize: 12, fontWeight: '700', color: Colors.light.text }}>Nama Lengkap</Text>
              <TextInput
                value={editName}
                onChangeText={setEditName}
                placeholder="Nama lengkap"
                style={{ borderWidth: 1, borderColor: '#CBD5E1', borderRadius: 12, paddingHorizontal: 12, paddingVertical: 10, fontSize: 14, color: Colors.light.text }}
              />
              <Text style={{ fontSize: 12, fontWeight: '700', color: Colors.light.text }}>Email (Opsional)</Text>
              <TextInput
                value={editEmail}
                onChangeText={setEditEmail}
                placeholder="contoh@email.com"
                keyboardType="email-address"
                autoCapitalize="none"
                style={{ borderWidth: 1, borderColor: '#CBD5E1', borderRadius: 12, paddingHorizontal: 12, paddingVertical: 10, fontSize: 14, color: Colors.light.text }}
              />
            </View>
            <TouchableOpacity style={styles.doneBtn} onPress={handleSaveProfile} disabled={isSavingProfile} activeOpacity={0.85}>
              {isSavingProfile ? <ActivityIndicator color="#FFFFFF" size="small" /> : <Text style={styles.doneBtnText}>Simpan Profil</Text>}
            </TouchableOpacity>
          </View>
        </View>
      </Modal>

      {/* Change PIN Modal */}
      <Modal visible={showChangePinModal} transparent animationType="fade" onRequestClose={() => setShowChangePinModal(false)}>
        <View style={styles.modalOverlay}>
          <View style={styles.qrModalCard}>
            <View style={styles.qrModalHeader}>
              <Text style={styles.qrModalTitle}>Ganti PIN Akun</Text>
              <TouchableOpacity onPress={() => setShowChangePinModal(false)} style={styles.qrCloseBtn}>
                <X size={18} color={Colors.light.text} />
              </TouchableOpacity>
            </View>
            <View style={{ gap: 10, marginVertical: 12 }}>
              <Text style={{ fontSize: 12, fontWeight: '700', color: Colors.light.text }}>PIN Lama</Text>
              <TextInput
                value={oldPin}
                onChangeText={setOldPin}
                placeholder="••••••"
                keyboardType="number-pad"
                secureTextEntry
                maxLength={6}
                style={{ borderWidth: 1, borderColor: '#CBD5E1', borderRadius: 12, paddingHorizontal: 12, paddingVertical: 10, fontSize: 14, color: Colors.light.text }}
              />
              <Text style={{ fontSize: 12, fontWeight: '700', color: Colors.light.text }}>PIN Baru (4–6 digit)</Text>
              <TextInput
                value={newPin}
                onChangeText={setNewPin}
                placeholder="••••••"
                keyboardType="number-pad"
                secureTextEntry
                maxLength={6}
                style={{ borderWidth: 1, borderColor: '#CBD5E1', borderRadius: 12, paddingHorizontal: 12, paddingVertical: 10, fontSize: 14, color: Colors.light.text }}
              />
              <Text style={{ fontSize: 12, fontWeight: '700', color: Colors.light.text }}>Konfirmasi PIN Baru</Text>
              <TextInput
                value={confirmNewPin}
                onChangeText={setConfirmNewPin}
                placeholder="Ulangi PIN baru"
                keyboardType="number-pad"
                secureTextEntry
                maxLength={6}
                style={{ borderWidth: 1, borderColor: '#CBD5E1', borderRadius: 12, paddingHorizontal: 12, paddingVertical: 10, fontSize: 14, color: Colors.light.text }}
              />
            </View>
            <TouchableOpacity style={styles.doneBtn} onPress={handleSubmitChangePin} disabled={isChangingPin} activeOpacity={0.85}>
              {isChangingPin ? <ActivityIndicator color="#FFFFFF" size="small" /> : <Text style={styles.doneBtnText}>Simpan PIN Baru</Text>}
            </TouchableOpacity>
          </View>
        </View>
      </Modal>

      {/* Auth Modal */}
      <AuthModal visible={showAuthModal} onClose={() => setShowAuthModal(false)} />

      {/* Bottom Nav */}
      <BottomNavBar activeTab="profile" />
    </SafeAreaView>
  );
}

const styles = StyleSheet.create({
  safeArea: {
    flex: 1,
    backgroundColor: '#FFFFFF',
  },
  navBar: {
    height: 52,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    paddingHorizontal: Spacing.md,
    borderBottomWidth: 1,
    borderBottomColor: '#F0F3FA',
    backgroundColor: '#FFFFFF',
  },
  navBtn: {
    width: 38,
    height: 38,
    borderRadius: 19,
    backgroundColor: '#F5F7FC',
    alignItems: 'center',
    justifyContent: 'center',
  },
  navTitle: {
    fontSize: 16,
    fontWeight: '800',
    color: Colors.light.text,
  },
  scrollView: {
    flex: 1,
    backgroundColor: Colors.light.surface,
  },
  scrollContent: {
    paddingVertical: Spacing.md,
  },
  profileHeader: {
    flexDirection: 'row',
    alignItems: 'center',
    paddingHorizontal: Spacing.lg,
    marginBottom: Spacing.md,
    gap: Spacing.md,
  },
  avatarCircle: {
    width: 54,
    height: 54,
    borderRadius: 27,
    backgroundColor: Colors.light.primary,
    alignItems: 'center',
    justifyContent: 'center',
    borderWidth: 2,
    borderColor: '#FFFFFF',
    shadowColor: Colors.light.primary,
    shadowOffset: { width: 0, height: 4 },
    shadowOpacity: 0.2,
    shadowRadius: 8,
  },
  avatarInitials: {
    fontSize: 18,
    fontWeight: '800',
    color: '#FFFFFF',
  },
  profileInfo: {
    flex: 1,
  },
  nameRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
  },
  profileName: {
    fontSize: 17,
    fontWeight: '800',
    color: Colors.light.text,
  },
  goldBadge: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    backgroundColor: '#FED65B',
    paddingHorizontal: 8,
    paddingVertical: 2,
    borderRadius: 999,
  },
  goldBadgeText: {
    fontSize: 10,
    fontWeight: '800',
    color: '#5C4500',
    letterSpacing: 0.5,
  },
  profilePhone: {
    fontSize: 12,
    color: Colors.light.textMuted,
    marginTop: 2,
  },
  goldCard: {
    marginHorizontal: Spacing.lg,
    borderRadius: 20,
    padding: Spacing.lg,
    backgroundColor: '#FED65B',
    borderWidth: 1.5,
    borderColor: '#E6BC30',
    shadowColor: '#735C00',
    shadowOffset: { width: 0, height: 8 },
    shadowOpacity: 0.18,
    shadowRadius: 16,
  },
  cardTopRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    marginBottom: Spacing.md,
  },
  cardBrand: {
    fontSize: 14,
    fontWeight: '900',
    color: '#423000',
    letterSpacing: 1,
  },
  cardSub: {
    fontSize: 11,
    color: '#664E00',
    fontWeight: '600',
  },
  chipGraphic: {
    width: 36,
    height: 26,
    borderRadius: 6,
    backgroundColor: '#E5BF3B',
    borderWidth: 1,
    borderColor: '#C7A221',
    alignItems: 'center',
    justifyContent: 'center',
  },
  chipInner: {
    width: 20,
    height: 14,
    borderRadius: 3,
    borderWidth: 1,
    borderColor: '#9E7F14',
  },
  memberIdSection: {
    backgroundColor: 'rgba(255, 255, 255, 0.45)',
    borderRadius: 14,
    padding: Spacing.sm + 2,
    marginBottom: Spacing.md,
  },
  idLabel: {
    fontSize: 9,
    fontWeight: '800',
    color: '#5C4500',
    letterSpacing: 1,
  },
  idRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 8,
    marginTop: 2,
    marginBottom: 6,
  },
  idNumber: {
    fontSize: 16,
    fontWeight: '900',
    letterSpacing: 2,
    color: '#2E2000',
    fontFamily: 'monospace',
  },
  barcodeBox: {
    backgroundColor: '#FFFFFF',
    borderRadius: 8,
    padding: 8,
    alignItems: 'center',
    marginTop: 4,
  },
  barcodeLines: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    height: 34,
  },
  scanPrompt: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    marginTop: 6,
  },
  scanPromptText: {
    fontSize: 10,
    fontWeight: '700',
    color: '#2D1F00',
  },
  cardBottomRow: {
    flexDirection: 'row',
    alignItems: 'flex-end',
    justifyContent: 'space-between',
    marginBottom: Spacing.sm,
  },
  pointsLabel: {
    fontSize: 9,
    fontWeight: '800',
    color: '#5C4500',
    letterSpacing: 0.8,
  },
  pointsValue: {
    fontSize: 24,
    fontWeight: '900',
    color: '#2D1F00',
    marginTop: 1,
  },
  pointsUnit: {
    fontSize: 13,
    fontWeight: '700',
    color: '#5C4500',
  },
  pointRupiah: {
    fontSize: 11,
    color: '#5C4500',
    fontWeight: '600',
  },
  qrIconBtn: {
    width: 44,
    height: 44,
    borderRadius: 22,
    backgroundColor: '#FFFFFF',
    alignItems: 'center',
    justifyContent: 'center',
    shadowColor: '#000',
    shadowOffset: { width: 0, height: 2 },
    shadowOpacity: 0.1,
    shadowRadius: 4,
  },
  progressContainer: {
    marginTop: 4,
  },
  progressTrack: {
    height: 6,
    borderRadius: 3,
    backgroundColor: 'rgba(255, 255, 255, 0.5)',
    overflow: 'hidden',
  },
  progressFill: {
    height: '100%',
    backgroundColor: '#2D1F00',
    borderRadius: 3,
  },
  progressText: {
    fontSize: 10,
    color: '#5C4500',
    marginTop: 4,
    fontWeight: '600',
  },
  sectionWrap: {
    marginTop: Spacing.lg,
    paddingHorizontal: Spacing.lg,
  },
  sectionHeaderRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    marginBottom: Spacing.sm,
  },
  sectionTitleRow: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
  },
  sectionTitle: {
    fontSize: 15,
    fontWeight: '800',
    color: Colors.light.text,
  },
  sectionSub: {
    fontSize: 12,
    color: Colors.light.textMuted,
  },
  rewardsList: {
    gap: Spacing.sm,
  },
  rewardCard: {
    backgroundColor: '#FFFFFF',
    borderRadius: 16,
    padding: Spacing.md,
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    borderWidth: 1,
    borderColor: '#EEF2F9',
  },
  rewardLeft: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing.sm,
    flex: 1,
  },
  rewardIconCircle: {
    width: 42,
    height: 42,
    borderRadius: 21,
    backgroundColor: Colors.light.primaryLight,
    alignItems: 'center',
    justifyContent: 'center',
  },
  rewardTextWrap: {
    flex: 1,
  },
  rewardTitle: {
    fontSize: 13,
    fontWeight: '700',
    color: Colors.light.text,
  },
  rewardDesc: {
    fontSize: 11,
    color: Colors.light.textMuted,
    marginTop: 1,
  },
  costBadge: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 4,
    alignSelf: 'flex-start',
    backgroundColor: '#FEF3C7',
    paddingHorizontal: 6,
    paddingVertical: 2,
    borderRadius: 6,
    marginTop: 4,
  },
  costText: {
    fontSize: 10,
    fontWeight: '800',
    color: '#D97706',
  },
  redeemActionBtn: {
    backgroundColor: Colors.light.primary,
    paddingHorizontal: 14,
    paddingVertical: 8,
    borderRadius: 10,
    marginLeft: 8,
  },
  redeemActionBtnDisabled: {
    backgroundColor: '#CBD5E1',
  },
  redeemActionText: {
    fontSize: 12,
    fontWeight: '800',
    color: '#FFFFFF',
  },
  menuGroupTitle: {
    fontSize: 11,
    fontWeight: '800',
    letterSpacing: 1,
    color: Colors.light.textMuted,
    marginBottom: Spacing.xs,
  },
  menuContainer: {
    backgroundColor: '#FFFFFF',
    borderRadius: 16,
    borderWidth: 1,
    borderColor: '#EEF2F9',
    overflow: 'hidden',
  },
  menuItem: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    padding: Spacing.md,
  },
  menuItemLeft: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing.sm,
    flex: 1,
  },
  menuIconWrap: {
    width: 36,
    height: 36,
    borderRadius: 18,
    backgroundColor: Colors.light.primaryLight,
    alignItems: 'center',
    justifyContent: 'center',
  },
  menuItemTitle: {
    fontSize: 13,
    fontWeight: '700',
    color: Colors.light.text,
  },
  menuItemSub: {
    fontSize: 11,
    color: Colors.light.textMuted,
    marginTop: 1,
  },
  menuDivider: {
    height: 1,
    backgroundColor: '#F1F5F9',
    marginHorizontal: Spacing.md,
  },
  versionBox: {
    alignItems: 'center',
    marginTop: Spacing.xl,
    paddingHorizontal: Spacing.lg,
  },
  versionText: {
    fontSize: 11,
    color: Colors.light.textMuted,
    fontWeight: '600',
  },
  copyrightText: {
    fontSize: 10,
    color: Colors.light.textMuted,
    marginTop: 2,
  },
  modalOverlay: {
    flex: 1,
    backgroundColor: 'rgba(9, 13, 22, 0.75)',
    justifyContent: 'center',
    alignItems: 'center',
    padding: Spacing.lg,
  },
  qrModalCard: {
    backgroundColor: '#FFFFFF',
    borderRadius: 24,
    padding: Spacing.lg,
    width: '100%',
    maxWidth: 360,
    alignItems: 'center',
  },
  qrModalHeader: {
    width: '100%',
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    marginBottom: Spacing.md,
  },
  qrModalTitle: {
    fontSize: 16,
    fontWeight: '800',
    color: Colors.light.text,
  },
  qrModalSub: {
    fontSize: 11,
    color: Colors.light.textMuted,
    marginTop: 2,
  },
  qrCloseBtn: {
    width: 32,
    height: 32,
    borderRadius: 16,
    backgroundColor: '#F1F5F9',
    alignItems: 'center',
    justifyContent: 'center',
  },
  qrBox: {
    backgroundColor: '#F8FAFF',
    borderWidth: 2,
    borderColor: '#FED65B',
    borderRadius: 20,
    padding: Spacing.lg,
    alignItems: 'center',
    width: '100%',
  },
  qrImageContainer: {
    position: 'relative',
    width: 210,
    height: 210,
    backgroundColor: '#FFFFFF',
    borderRadius: 16,
    padding: 6,
    alignItems: 'center',
    justifyContent: 'center',
    shadowColor: '#000',
    shadowOffset: { width: 0, height: 2 },
    shadowOpacity: 0.08,
    shadowRadius: 8,
    elevation: 3,
  },
  qrImage: {
    width: 195,
    height: 195,
    borderRadius: 10,
  },
  qrCenterLogo: {
    position: 'absolute',
    width: 40,
    height: 40,
    borderRadius: 20,
    backgroundColor: '#FED65B',
    borderWidth: 2.5,
    borderColor: '#FFFFFF',
    alignItems: 'center',
    justifyContent: 'center',
    zIndex: 10,
    shadowColor: '#000',
    shadowOffset: { width: 0, height: 2 },
    shadowOpacity: 0.15,
    shadowRadius: 4,
    elevation: 4,
  },
  qrMemberNo: {
    fontSize: 15,
    fontWeight: '900',
    letterSpacing: 2,
    color: Colors.light.text,
    marginTop: Spacing.md,
    fontFamily: 'monospace',
  },
  qrMemberName: {
    fontSize: 12,
    color: Colors.light.textSecondary,
    fontWeight: '600',
    marginTop: 2,
  },
  qrBenefitBox: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: 6,
    backgroundColor: '#ECFDF5',
    paddingHorizontal: 12,
    paddingVertical: 8,
    borderRadius: 10,
    marginTop: Spacing.md,
    width: '100%',
    justifyContent: 'center',
  },
  qrBenefitText: {
    fontSize: 11,
    color: '#065F46',
    fontWeight: '600',
  },
  doneBtn: {
    width: '100%',
    paddingVertical: 12,
    backgroundColor: Colors.light.primary,
    borderRadius: 12,
    alignItems: 'center',
    marginTop: Spacing.md,
  },
  doneBtnText: {
    fontSize: 14,
    fontWeight: '800',
    color: '#FFFFFF',
  },
  guestBanner: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'space-between',
    backgroundColor: '#FEF3C7',
    borderWidth: 1,
    borderColor: '#FDE68A',
    borderRadius: 16,
    padding: Spacing.md,
    marginBottom: Spacing.md,
    gap: Spacing.sm,
  },
  guestBannerLeft: {
    flexDirection: 'row',
    alignItems: 'center',
    gap: Spacing.sm,
    flex: 1,
  },
  guestBannerTitle: {
    fontSize: 13,
    fontWeight: '800',
    color: '#92400E',
  },
  guestBannerSub: {
    fontSize: 11,
    color: '#B45309',
    marginTop: 2,
    lineHeight: 15,
  },
  guestLoginBtn: {
    backgroundColor: Colors.light.primary,
    paddingHorizontal: 14,
    paddingVertical: 8,
    borderRadius: 10,
  },
  guestLoginBtnText: {
    fontSize: 12,
    fontWeight: '800',
    color: '#FFFFFF',
  },
});
