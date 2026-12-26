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
  onSelectLocation?: (lat: number, lng: number) => void;
  trackingStage?: TrackingStage;
  driverName?: string;
  distanceLabel?: string;
}

function buildLeafletHtml(
  mode: 'picker' | 'tracking',
  storeLat: number,
  storeLng: number,
  maxDeliveryKm: number,
  initialState: {
    hasUser: boolean;
    userLat: number;
    userLng: number;
    stage: TrackingStage;
    driverName: string;
    distanceLabel: string;
  }
): string {
  const radiusMeters = Math.max(100, Math.round(maxDeliveryKm * 1000));
  const initJson = JSON.stringify(initialState);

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
      var mode = ${JSON.stringify(mode)};
      var state = ${initJson};

      var map = L.map('map', { zoomControl: true, attributionControl: false }).setView([storeLat, storeLng], 15);
      L.tileLayer('https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png', {
        maxZoom: 19
      }).addTo(map);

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

      var userMarker = null;
      var routeLine = null;
      var didFit = false;

      function sendCoords(lat, lng) {
        var payload = JSON.stringify({ type: 'coords', lat: lat, lng: lng });
        if (window.ReactNativeWebView && window.ReactNativeWebView.postMessage) {
          window.ReactNativeWebView.postMessage(payload);
        } else if (window.parent && window.parent !== window) {
          window.parent.postMessage(payload, '*');
        }
      }

      function renderState(next) {
        if (!next) return;
        state = next;
        if (mode === 'picker') {
          if (state.hasUser) {
            if (!userMarker) {
              userMarker = L.marker([state.userLat, state.userLng], { icon: userIcon, draggable: true }).addTo(map);
              userMarker.on('dragend', function(e) {
                var pos = e.target.getLatLng();
                sendCoords(pos.lat, pos.lng);
              });
            } else {
              userMarker.setLatLng([state.userLat, state.userLng]);
            }
            if (!didFit) {
              map.fitBounds([[storeLat, storeLng], [state.userLat, state.userLng]], { padding: [36, 36], maxZoom: 16 });
              didFit = true;
            }
          }
          return;
        }

        // Tracking mode — honest store & destination markers (no fake moving midpoint pin)
        var statusText = state.stage === 'completed'
          ? 'Tiba / Selesai'
          : state.stage === 'delivering'
          ? ('Diantar' + (state.distanceLabel ? ' • ' + state.distanceLabel : ''))
          : 'Disiapkan di Toko';

        if (state.hasUser) {
          if (!userMarker) {
            userMarker = L.marker([state.userLat, state.userLng], { icon: userIcon }).addTo(map);
          } else {
            userMarker.setLatLng([state.userLat, state.userLng]);
          }
          userMarker.unbindTooltip();
          storeMarker.unbindTooltip();

          if (state.stage === 'completed') {
            userMarker.bindTooltip(statusText, { permanent: true, direction: 'top', offset: [0, -16], className: 'stage-tip' }).openTooltip();
            storeMarker.bindTooltip('Baiturrahman Mart', { direction: 'top', offset: [0, -14] });
          } else {
            userMarker.bindTooltip('Tujuan Antar', { direction: 'top', offset: [0, -14] });
            storeMarker.bindTooltip(statusText, { permanent: true, direction: 'top', offset: [0, -16], className: 'stage-tip' }).openTooltip();
          }

          if (!routeLine) {
            routeLine = L.polyline([[storeLat, storeLng], [state.userLat, state.userLng]], {
              color: '#8B1538',
              weight: 3.5,
              dashArray: '8, 8',
              opacity: 0.85
            }).addTo(map);
          } else {
            routeLine.setLatLngs([[storeLat, storeLng], [state.userLat, state.userLng]]);
          }

          if (!didFit) {
            map.fitBounds([[storeLat, storeLng], [state.userLat, state.userLng]], { padding: [46, 46], maxZoom: 16 });
            didFit = true;
          }
        } else {
          storeMarker.unbindTooltip();
          storeMarker.bindTooltip(statusText, { permanent: true, direction: 'top', offset: [0, -16], className: 'stage-tip' }).openTooltip();
        }
      }

      window.updateMapState = renderState;

      if (mode === 'picker') {
        map.on('click', function(e) {
          var lat = e.latlng.lat;
          var lng = e.latlng.lng;
          didFit = true;
          renderState({
            hasUser: true,
            userLat: lat,
            userLng: lng,
            stage: state.stage,
            driverName: state.driverName,
            distanceLabel: state.distanceLabel
          });
          sendCoords(lat, lng);
        });
      }

      window.addEventListener('message', function(ev) {
        try {
          var msg = typeof ev.data === 'string' ? JSON.parse(ev.data) : ev.data;
          if (msg && msg.type === 'updateState') {
            renderState(msg.payload);
          }
        } catch (err) {}
      });

      renderState(state);
    })();
  </script>
</body>
</html>`;
}

export const LeafletMap: React.FC<LeafletMapProps> = (props) => {
  const {
    mode,
    storeLat,
    storeLng,
    maxDeliveryKm,
    userLat,
    userLng,
    height = 220,
    onSelectLocation,
    trackingStage = 'preparing',
    driverName = 'Kurir Baiturrahman Mart',
    distanceLabel = '',
  } = props;

  const webViewRef = useRef<WebView | null>(null);
  const iframeRef = useRef<any>(null);
  const onSelectRef = useRef(onSelectLocation);
  onSelectRef.current = onSelectLocation;

  const hasUser = hasValidCoords(userLat, userLng);
  const currentState = useMemo(
    () => ({
      hasUser,
      userLat: hasUser ? userLat! : storeLat,
      userLng: hasUser ? userLng! : storeLng,
      stage: trackingStage,
      driverName,
      distanceLabel,
    }),
    [hasUser, userLat, userLng, storeLat, storeLng, trackingStage, driverName, distanceLabel]
  );

  // Build HTML only when map identity (mode, store coords, radius) changes — never reload on marker/stage updates
  const initialStateRef = useRef(currentState);
  const html = useMemo(() => {
    return buildLeafletHtml(mode, storeLat, storeLng, maxDeliveryKm, initialStateRef.current);
  }, [mode, storeLat, storeLng, maxDeliveryKm]);

  // Push live state updates without reloading the WebView / iframe
  useEffect(() => {
    if (Platform.OS === 'web') {
      try {
        iframeRef.current?.contentWindow?.postMessage(
          JSON.stringify({ type: 'updateState', payload: currentState }),
          '*'
        );
      } catch {
        // ignore cross-origin issues
      }
      return;
    }
    const serialized = JSON.stringify(currentState);
    webViewRef.current?.injectJavaScript(
      `window.updateMapState && window.updateMapState(${serialized}); true;`
    );
  }, [currentState]);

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
          ref: iframeRef,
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
        ref={webViewRef}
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
