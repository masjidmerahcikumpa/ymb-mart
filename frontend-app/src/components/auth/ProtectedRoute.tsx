import React from 'react'
import { Navigate } from 'react-router-dom'
import { useAuthStore } from '@/stores/useAuthStore'

interface ProtectedRouteProps {
  children: React.ReactNode
  requiredRole?: 'admin' | 'kasir'
}

export const ProtectedRoute: React.FC<ProtectedRouteProps> = ({ children, requiredRole = 'kasir' }) => {
  const adminSession = useAuthStore((s) => s.adminSession)
  const kasirSession = useAuthStore((s) => s.kasirSession)

  if (requiredRole === 'admin') {
    if (!adminSession || adminSession.user.role !== 'admin') {
      return <Navigate to="/login?redirect=/admin" replace />
    }
    return <>{children}</>
  }

  if (!kasirSession || kasirSession.user.role === 'admin') {
    return <Navigate to="/login?redirect=/kasir" replace />
  }

  return <>{children}</>
}
