import { useEffect, useRef } from 'react'

interface UseBarcodeScannerOptions {
  onScan: (barcode: string) => void;
  maxIntervalMs?: number;
  minChars?: number;
  enabled?: boolean;
}

export function useBarcodeScanner({
  onScan,
  maxIntervalMs = 50,
  minChars = 3,
  enabled = true,
}: UseBarcodeScannerOptions) {
  const bufferRef = useRef<string>('')
  const lastKeyTimeRef = useRef<number>(0)
  const onScanRef = useRef(onScan)
  onScanRef.current = onScan

  useEffect(() => {
    if (!enabled) {
      bufferRef.current = ''
      return
    }

    const handleKeyDown = (e: KeyboardEvent) => {
      // Ignore navigation / special function keys
      if (['Shift', 'Control', 'Alt', 'Meta', 'CapsLock', 'Tab'].includes(e.key)) {
        return
      }

      // Ignore keystrokes when typing inside form fields
      const active = document.activeElement
      if (
        active &&
        (active.tagName === 'INPUT' ||
          active.tagName === 'TEXTAREA' ||
          active.tagName === 'SELECT' ||
          (active as HTMLElement).isContentEditable)
      ) {
        bufferRef.current = ''
        return
      }

      const now = Date.now()
      const delta = now - lastKeyTimeRef.current

      // If key is Enter, evaluate buffer
      if (e.key === 'Enter') {
        if (bufferRef.current.length >= minChars && delta <= maxIntervalMs * 2) {
          e.preventDefault()
          const scannedCode = bufferRef.current.trim()
          bufferRef.current = ''
          onScanRef.current(scannedCode)
        } else {
          bufferRef.current = ''
        }
        return
      }

      // If characters are single printable character
      if (e.key.length === 1) {
        if (delta > maxIntervalMs) {
          // Slow typing: reset buffer to start fresh
          bufferRef.current = e.key
        } else {
          // Rapid typing (scanner)
          bufferRef.current += e.key
        }
        lastKeyTimeRef.current = now
      }
    }

    window.addEventListener('keydown', handleKeyDown)
    return () => {
      window.removeEventListener('keydown', handleKeyDown)
    }
  }, [maxIntervalMs, minChars, enabled])
}

