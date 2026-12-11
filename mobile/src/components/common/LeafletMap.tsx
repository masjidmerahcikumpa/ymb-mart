import React, { useMemo, useEffect, useRef } from 'react';
import { View, StyleSheet, Platform, ActivityIndicator } from 'react-native';
import { WebView, WebViewMessageEvent } from 'react-native-webview';
import { Colors } from '@/constants/theme';
import { hasValidCoords } from '@/utils/location';

export type TrackingStage = 'preparing' | 'delivering' | 'completed';

export interface LeafletMapProps {
  mode: 'picker' | 'tracking';
  storeLat: number;
  storeLng: number;
  maxDeliveryKm: number;
  userLat?: number;
  userLng?: number;
  height?: number;
  // Picker mode callback
  onSelectLocation?: (lat: number, lng: number) => void;
  // Tracking mode props
  trackingStage?: TrackingStage;
  driverName?: string;
  distanceLabel?: string;
}

function buildLeafletHtml(props: LeafletMapProps): string {
  const {
    mode,
    storeLat,
    storeLng,
    maxDeliveryKm,
    userLat,
    userLng,
    trackingStage = 'preparing',
    driverName = 'Kurir Masjid',
    distanceLabel = '',
  } = props;

  const hasUser = hasValidCoords(userLat, userLng);
  const initUserLat = hasUser ? userLat! : storeLat;
  const initUserLng = hasUser ? userLng! : storeLng;
  const radiusMeters = Math.max(100, Math.round(maxDeliveryKm * 1000));
  const safeDriver = JSON.stringify(driverName);
  const safeDist = JSON.stringify(distanceLabel);

  return `<!DOCTYPE html>
<html>
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1.0, maximum-scale=1.0, user-scalable=no" />
  <link rel="stylesheet" href="https://unpkg.com/leaflet@1.9.4/dist/leaflet.css" />
  <script src="https://unpkg.com/leaflet@1.9.4/dist/leaflet.js"></script>
  <style>
    html, body, #map { margin: 0; padding: 0; width: 100%; height: 100%; font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, sans-serif; }
    .pin-badge {
      display: flex; align-items: center; justify-content: center;
      border-radius: 50%; border: 2.5px solid #fff;
      box-shadow: 0 2px 8px rgba(0,0,0,0.3); font-size: 15px;
    }
    .pin-store { background: #8B1538; width: 32px; height: 32px; }
    .pin-user { background: #2563EB; width: 32px; height: 32px; }
    .pin-courier {
      background: #059669; width: 36px; height: 36px; font-size: 17px;
      animation: pulse 1.6s infinite;
    }
    @keyframes pulse {
      0% { box-shadow: 0 0 0 0 rgba(5,150,105,0.55); }
      70% { box-shadow: 0 0 0 12px rgba(5,150,105,0); }
      100% { box-shadow: 0 0 0 0 rgba(5,150,105,0); }
    }
    .leaflet-tooltip.stage-tip {
      background: #111827; color: #fff; border: none; border-radius: 8px;
      padding: 4px 8px; font-size: 11px; font-weight: 700; box-shadow: 0 2px 8px rgba(0,0,0,0.25);
    }
    .leaflet-tooltip.stage-tip::before { border-top-color: #111827; }
    .hint-bar {
      position: fixed; bottom: 8px; left: 8px; right: 8px; z-index: 999;
      background: rgba(17, 24, 39, 0.85); color: #fff; font-size: 11px; font-weight: 600;
      padding: 6px 10px; border-radius: 8px; text-align: center; pointer-events: none;
    }
  </style>
</head>
<body>
  <div id="map"></div>
  ${mode === 'picker' ? '<div class="hint-bar">Ketuk peta atau geser pin biru untuk menentukan lokasi antar (radius maks ' + maxDeliveryKm + ' km)</div>' : ''}
  <script>
    (function() {
      var storeLat = ${storeLat};
      var storeLng = ${storeLng};
      var hasUser = ${hasUser ? 'true' : 'false'};
      var userLat = ${initUserLat};
      var userLng = ${initUserLng};
      var mode = ${JSON.stringify(mode)};
      var stage = ${JSON.stringify(trackingStage)};
      var driverName = ${safeDriver};
      var distLabel = ${safeDist};

      var map = L.map('map', { zoomControl: true, attributionControl: false }).setView([storeLat, storeLng], 15);
      L.tileLayer('https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png', {
        maxZoom: 19
      }).addTo(map);

      // Radius circle around store
      L.circle([storeLat, storeLng], {
        radius: ${radiusMeters},
        color: '#8B1538',
        weight: 2,
        dashArray: '6, 6',
        fillColor: '#8B1538',
        fillOpacity: 0.08
      }).addTo(map);

      var storeIcon = L.divIcon({
        className: '',
        html: '<div class="pin-badge pin-store">🏪</div>',
        iconSize: [32, 32],
        iconAnchor: [16, 16]
      });
      var storeMarker = L.marker([storeLat, storeLng], { icon: storeIcon }).addTo(map);
      storeMarker.bindTooltip('Baiturrahman Mart', { direction: 'top', offset: [0, -14] });

      var userIcon = L.divIcon({
        className: '',
        html: '<div class="pin-badge pin-user">🏠</div>',
        iconSize: [32, 32],
        iconAnchor: [16, 16]
      });

      function sendCoords(lat, lng) {
        var payload = JSON.stringify({ type: 'coords', lat: lat, lng: lng });
        if (window.ReactNativeWebView && window.ReactNativeWebView.postMessage) {
          window.ReactNativeWebView.postMessage(payload);
        } else if (window.parent && window.parent !== window) {
          window.parent.postMessage(payload, '*');
        }
      }

      if (mode === 'picker') {
        var userMarker = null;
        function placeUserMarker(lat, lng, emit) {
          if (!userMarker) {
            userMarker = L.marker([lat, lng], { icon: userIcon, draggable: true }).addTo(map);
            userMarker.on('dragend', function(e) {
              var pos = e.target.getLatLng();
              sendCoords(pos.lat, pos.lng);
            });
          } else {
            userMarker.setLatLng([lat, lng]);
          }
          if (emit) sendCoords(lat, lng);
        }

        if (hasUser) {
          placeUserMarker(userLat, userLng, false);
          map.fitBounds([[storeLat, storeLng], [userLat, userLng]], { padding: [36, 36], maxZoom: 16 });
        }

        map.on('click', function(e) {
          placeUserMarker(e.latlng.lat, e.latlng.lng, true);
        });
      } else {
        // Tracking mode
        if (hasUser) {
          var homeMarker = L.marker([userLat, userLng], { icon: userIcon }).addTo(map);
          homeMarker.bindTooltip('Rumah Anda', { direction: 'top', offset: [0, -14] });

          L.polyline([[storeLat, storeLng], [userLat, userLng]], {
            color: '#8B1538',
            weight: 3.5,
            dashArray: '8, 8',
            opacity: 0.85
          }).addTo(map);

          var courierLat = storeLat;
          var courierLng = storeLng;
          var courierEmoji = '📦';
          var courierLabel = 'Disiapkan di Toko';

          if (stage === 'delivering') {
            courierLat = (storeLat + userLat) / 2;
            courierLng = (storeLng + userLng) / 2;
            courierEmoji = '🛵';
            courierLabel = (driverName.split(' ')[0] || 'Kurir') + ' sedang antar' + (distLabel ? ' (' + distLabel + ')' : '');
          } else if (stage === 'completed') {
            courierLat = userLat;
            courierLng = userLng;
            courierEmoji = '✅';
            courierLabel = 'Pesanan Tiba / Selesai';
          }

          var courierIcon = L.divIcon({
            className: '',
            html: '<div class="pin-badge pin-courier">' + courierEmoji + '</div>',
            iconSize: [36, 36],
            iconAnchor: [18, 18]
          });
          var courierMarker = L.marker([courierLat, courierLng], { icon: courierIcon, zIndexOffset: 1000 }).addTo(map);
          courierMarker.bindTooltip(courierLabel, {
            permanent: true,
            direction: 'top',
            offset: [0, -18],
            className: 'stage-tip'
          }).openTooltip();

          map.fitBounds([[storeLat, storeLng], [userLat, userLng]], { padding: [46, 46], maxZoom: 16 });
        } else {
          var statusText = stage === 'completed' ? '✅ Pesanan Selesai' : stage === 'delivering' ? '🛵 Sedang Diantar' : '📦 Disiapkan di Toko';
          storeMarker.bindTooltip(statusText, {
            permanent: true,
            direction: 'top',
            offset: [0, -16],
            className: 'stage-tip'
          }).openTooltip();
        }
      }
    })();
  </script>
</body>
</html>`;
}

export const LeafletMap: React.FC<LeafletMapProps> = (props) => {
  const { height = 220, onSelectLocation } = props;
  const html = useMemo(
    () => buildLeafletHtml(props),
    [
      props.mode,
      props.storeLat,
      props.storeLng,
      props.maxDeliveryKm,
      props.userLat,
      props.userLng,
      props.trackingStage,
      props.driverName,
      props.distanceLabel,
    ]
  );

  const onSelectRef = useRef(onSelectLocation);
  onSelectRef.current = onSelectLocation;

  useEffect(() => {
    if (Platform.OS !== 'web') return;
    const handler = (event: MessageEvent) => {
      try {
        const data = typeof event.data === 'string' ? JSON.parse(event.data) : event.data;
        if (data?.type === 'coords' && typeof data.lat === 'number' && typeof data.lng === 'number') {
          onSelectRef.current?.(data.lat, data.lng);
        }
      } catch {
        // Ignore unrelated window messages
      }
    };
    window.addEventListener('message', handler);
    return () => window.removeEventListener('message', handler);
  }, []);

  const handleWebViewMessage = (event: WebViewMessageEvent) => {
    try {
      const data = JSON.parse(event.nativeEvent.data);
      if (data?.type === 'coords' && typeof data.lat === 'number' && typeof data.lng === 'number') {
        onSelectRef.current?.(data.lat, data.lng);
      }
    } catch {
      // Ignore malformed message
    }
  };

  if (Platform.OS === 'web') {
    return (
      <View style={[styles.container, { height }]}>
        {React.createElement('iframe', {
          srcDoc: html,
          style: { width: '100%', height: '100%', border: 'none', borderRadius: 12 },
          title: 'Peta Baiturrahman Mart',
        })}
      </View>
    );
  }

  return (
    <View style={[styles.container, { height }]}>
      <WebView
        originWhitelist={['*']}
        source={{ html }}
        style={styles.webview}
        javaScriptEnabled
        domStorageEnabled
        nestedScrollEnabled
        onMessage={handleWebViewMessage}
        startInLoadingState
        renderLoading={() => (
          <View style={styles.loader}>
            <ActivityIndicator size="small" color={Colors.light.primary} />
          </View>
        )}
      />
    </View>
  );
};

const styles = StyleSheet.create({
  container: {
    width: '100%',
    borderRadius: 12,
    overflow: 'hidden',
    backgroundColor: '#E8EEF5',
    borderWidth: 1,
    borderColor: '#E2E8F0',
  },
  webview: {
    flex: 1,
    backgroundColor: 'transparent',
  },
  loader: {
    position: 'absolute',
    top: 0,
    left: 0,
    right: 0,
    bottom: 0,
    alignItems: 'center',
    justifyContent: 'center',
    backgroundColor: '#F1F5F9',
  },
});
