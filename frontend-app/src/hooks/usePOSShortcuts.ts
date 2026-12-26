import { useEffect, useRef } from 'react'

interface POSShortcutsHandlers {
  onHelpModal?: () => void;
  onSearchFocus?: () => void;
  onETransModal?: () => void;
  onMemberModal?: () => void;
  onShiftModal?: () => void;
  onCashModal?: () => void;
  onHoldModal?: () => void;
  onPaymentModal?: () => void;
  onQRISPayment?: () => void;
  onEscape?: () => void;
  disabled?: boolean;
}

export function usePOSShortcuts(handlers: POSShortcutsHandlers) {
  const ref = useRef(handlers)
  ref.current = handlers

  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        ref.current.onEscape?.()
        return
      }
      if (ref.current.disabled) {
        return
      }
      if (e.key === 'F1') {
        e.preventDefault()
        ref.current.onHelpModal?.()
      } else if (e.key === 'F2') {
        e.preventDefault()
        ref.current.onSearchFocus?.()
      } else if (e.key === 'F3') {
        e.preventDefault()
        ref.current.onETransModal?.()
      } else if (e.key === 'F4') {
        e.preventDefault()
        ref.current.onMemberModal?.()
      } else if (e.key === 'F6') {
        e.preventDefault()
        ref.current.onShiftModal?.()
      } else if (e.key === 'F7') {
        e.preventDefault()
        ref.current.onCashModal?.()
      } else if (e.key === 'F8') {
        e.preventDefault()
        ref.current.onHoldModal?.()
      } else if (e.key === 'F9') {
        e.preventDefault()
        ref.current.onPaymentModal?.()
      } else if (e.key === 'F10') {
        e.preventDefault()
        ref.current.onQRISPayment?.()
      }
    }

    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [])
}

