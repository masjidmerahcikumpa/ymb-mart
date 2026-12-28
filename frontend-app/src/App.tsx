import React from 'react'
import { BrowserRouter, Routes, Route, Navigate } from 'react-router-dom'
import { QueryClient, QueryClientProvider, onlineManager } from '@tanstack/react-query'

import { PortalScreen } from '@/pages/portal/PortalScreen'
import { POSScreen } from '@/pages/pos/POSScreen'
import { AdminScreen } from '@/pages/admin/AdminScreen'
import { CustomerScreen } from '@/pages/customer/CustomerScreen'
import { PresensiScreen } from '@/pages/presensi/PresensiScreen'
import { ReceiptScreen } from '@/pages/receipt/ReceiptScreen'
import { LoginScreen } from '@/pages/auth/LoginScreen'
import { ProtectedRoute } from '@/components/auth/ProtectedRoute'

// POS runs offline-first against local SQLite server; never pause queries/mutations when internet disconnects.
const isLocalhost =
  typeof window !== 'undefined' &&
  (window.location.hostname === 'localhost' || window.location.hostname === '127.0.0.1')

if (isLocalhost) {
  onlineManager.setEventListener(() => () => {})
  onlineManager.setOnline(true)
}

const queryClient = new QueryClient({
  defaultOptions: {
    queries: {
      networkMode: 'always',
      refetchOnWindowFocus: false,
      retry: 1,
      staleTime: 1000 * 30, // 30 seconds
    },
    mutations: {
      networkMode: 'always',
    },
  },
})

export const App: React.FC = () => {
  return (
    <QueryClientProvider client={queryClient}>
      <BrowserRouter>
        <Routes>
          <Route path="/" element={<PortalScreen />} />
          <Route path="/login" element={<LoginScreen />} />
          <Route path="/admin-login" element={<LoginScreen />} />
          <Route
            path="/kasir"
            element={
              <ProtectedRoute requiredRole="kasir">
                <POSScreen />
              </ProtectedRoute>
            }
          />
          <Route
            path="/admin"
            element={
              <ProtectedRoute requiredRole="admin">
                <AdminScreen />
              </ProtectedRoute>
            }
          />
          <Route
            path="/dashboard"
            element={
              <ProtectedRoute requiredRole="admin">
                <AdminScreen />
              </ProtectedRoute>
            }
          />
          <Route
            path="/admin-dashboard"
            element={
              <ProtectedRoute requiredRole="admin">
                <AdminScreen />
              </ProtectedRoute>
            }
          />
          <Route path="/v2" element={<PortalScreen />} />
          <Route path="/v2/*" element={<PortalScreen />} />
          <Route path="/customer" element={<CustomerScreen />} />
          <Route path="/presensi" element={<PresensiScreen />} />
          <Route path="/receipt" element={<ReceiptScreen />} />
          <Route path="/receipt/:id" element={<ReceiptScreen />} />
          <Route path="*" element={<Navigate to="/" replace />} />
        </Routes>
      </BrowserRouter>
    </QueryClientProvider>
  )
}

export default App
