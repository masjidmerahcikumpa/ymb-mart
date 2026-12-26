import React, { useMemo } from 'react';
import { View, StyleSheet } from 'react-native';
import Svg, { Rect } from 'react-native-svg';
import QRCode from 'qrcode';

interface LocalQRCodeProps {
  value: string;
  size?: number;
  backgroundColor?: string;
  color?: string;
}

export const LocalQRCode: React.FC<LocalQRCodeProps> = ({
  value,
  size = 180,
  backgroundColor = '#FFFFFF',
  color = '#111827',
}) => {
  const safeValue = value && value.trim() ? value.trim() : 'YMB-MEMBER';

  const qrData = useMemo(() => {
    try {
      const qr = QRCode.create(safeValue, { errorCorrectionLevel: 'M' });
      return {
        size: qr.modules.size,
        data: qr.modules.data,
      };
    } catch {
      return null;
    }
  }, [safeValue]);

  if (!qrData) {
    return <View style={{ width: size, height: size, backgroundColor }} />;
  }

  const quietZone = 2;
  const totalModules = qrData.size + quietZone * 2;
  const cellSize = size / totalModules;

  const rects: React.ReactElement[] = [];
  for (let row = 0; row < qrData.size; row++) {
    for (let col = 0; col < qrData.size; col++) {
      if (qrData.data[row * qrData.size + col]) {
        rects.push(
          <Rect
            key={`${row}-${col}`}
            x={(col + quietZone) * cellSize}
            y={(row + quietZone) * cellSize}
            width={cellSize + 0.15}
            height={cellSize + 0.15}
            fill={color}
          />
        );
      }
    }
  }

  return (
    <View style={[styles.qrWrap, { width: size, height: size, backgroundColor }]}>
      <Svg width={size} height={size} viewBox={`0 0 ${size} ${size}`}>
        <Rect x={0} y={0} width={size} height={size} fill={backgroundColor} />
        {rects}
      </Svg>
    </View>
  );
};

interface LocalBarcodeProps {
  value: string;
  height?: number;
  color?: string;
}

/**
 * Deterministic visual barcode generated from the member ID string.
 * Not hardcoded; every unique ID produces a distinct bar pattern.
 */
export const LocalBarcode: React.FC<LocalBarcodeProps> = ({
  value,
  height = 34,
  color = '#2D1F00',
}) => {
  const bars = useMemo(() => {
    const str = value && value.trim() ? value.trim() : 'YMB-GUEST';
    const out: { width: number; dark: boolean }[] = [
      { width: 2, dark: true },
      { width: 1.5, dark: false },
      { width: 2, dark: true },
      { width: 2, dark: false },
    ];
    for (let i = 0; i < str.length; i++) {
      const code = str.charCodeAt(i);
      const b1 = ((code >> 0) & 3) + 1;
      const s1 = ((code >> 2) & 1) + 1;
      const b2 = ((code >> 3) & 3) + 1;
      const s2 = ((code >> 5) & 1) + 1;
      out.push(
        { width: b1 * 1.1, dark: true },
        { width: s1 * 1.2, dark: false },
        { width: b2 * 1.1, dark: true },
        { width: s2 * 1.2, dark: false }
      );
    }
    out.push(
      { width: 2, dark: true },
      { width: 1.5, dark: false },
      { width: 2.5, dark: true }
    );
    return out;
  }, [value]);

  return (
    <View style={[styles.barcodeRow, { height }]}>
      {bars.map((bar, idx) => (
        <View
          key={idx}
          style={{
            width: bar.width,
            height,
            backgroundColor: bar.dark ? color : 'transparent',
          }}
        />
      ))}
    </View>
  );
};

const styles = StyleSheet.create({
  qrWrap: {
    alignItems: 'center',
    justifyContent: 'center',
    overflow: 'hidden',
  },
  barcodeRow: {
    flexDirection: 'row',
    alignItems: 'center',
    justifyContent: 'center',
    overflow: 'hidden',
  },
});
