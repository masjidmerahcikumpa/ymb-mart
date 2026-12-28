import React, { useRef } from 'react'

const MAX_RUPIAH = 999_999_999_999
const MAX_QTY = 999_999_999

export function formatThousandsID(num: number): string {
  if (!Number.isFinite(num) || num <= 0) return ''
  const intVal = Math.floor(num)
  return intVal.toString().replace(/\B(?=(\d{3})+(?!\d))/g, '.')
}

export function formatRupiahFull(num: number): string {
  const safe = Number.isFinite(num) ? Math.trunc(num) : 0
  const sign = safe < 0 ? '-' : ''
  const absStr = Math.abs(safe)
    .toString()
    .replace(/\B(?=(\d{3})+(?!\d))/g, '.')
  return `${sign}Rp.${absStr},00`
}

export function parseRupiahInput(raw: string): number {
  if (!raw) return 0
  // Split on ',' first so pasting "Rp.100.000,00" ignores decimal cents instead of multiplying by 100
  const intPart = raw.split(',')[0]
  const digits = intPart.replace(/\D/g, '')
  if (!digits) return 0
  const parsed = parseInt(digits, 10)
  if (!Number.isFinite(parsed) || parsed <= 0) return 0
  return Math.min(parsed, MAX_RUPIAH)
}

interface RupiahInputProps {
  value: number
  onChange: (val: number) => void
  placeholder?: string
  className?: string
  inputClassName?: string
  disabled?: boolean
  required?: boolean
}

export const RupiahInput: React.FC<RupiahInputProps> = ({
  value,
  onChange,
  placeholder = '0',
  className = '',
  inputClassName = '',
  disabled = false,
  required = false,
}) => {
  const inputRef = useRef<HTMLInputElement>(null)

  const handleChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const raw = e.target.value
    const cursorPos = e.target.selectionStart ?? raw.length
    const intPartBeforeCursor = raw.split(',')[0].slice(0, cursorPos)
    const digitsBeforeCursor = intPartBeforeCursor.replace(/\D/g, '').replace(/^0+/, '').length

    const nextVal = parseRupiahInput(raw)
    onChange(nextVal)

    const formatted = formatThousandsID(nextVal)
    requestAnimationFrame(() => {
      const el = inputRef.current
      if (!el || document.activeElement !== el) return
      if (digitsBeforeCursor === 0) {
        el.setSelectionRange(0, 0)
        return
      }
      let seen = 0
      let nextPos = formatted.length
      for (let i = 0; i < formatted.length; i++) {
        if (/\d/.test(formatted[i])) {
          seen++
          if (seen === digitsBeforeCursor) {
            nextPos = i + 1
            break
          }
        }
      }
      el.setSelectionRange(nextPos, nextPos)
    })
  }

  return (
    <div
      onClick={() => inputRef.current?.focus()}
      className={`flex items-center bg-white border border-slate-200 rounded-lg focus-within:border-[#8b1538] transition-colors cursor-text ${
        disabled ? 'opacity-60 cursor-not-allowed' : ''
      } ${className}`}
    >
      <span className="pl-2.5 pr-0.5 text-xs font-bold text-slate-500 select-none shrink-0">
        Rp.
      </span>
      <input
        ref={inputRef}
        type="text"
        inputMode="numeric"
        value={formatThousandsID(value)}
        onChange={handleChange}
        placeholder={placeholder}
        disabled={disabled}
        required={required}
        className={`w-full py-2 bg-transparent text-xs font-bold text-slate-700 focus:outline-none min-w-0 ${inputClassName}`}
      />
      <span className="pr-2.5 pl-0.5 text-xs font-semibold text-slate-400 select-none shrink-0">
        ,00
      </span>
    </div>
  )
}

interface NumericInputProps {
  value: number
  onChange: (val: number) => void
  placeholder?: string
  className?: string
  disabled?: boolean
  required?: boolean
}

export const NumericInput: React.FC<NumericInputProps> = ({
  value,
  onChange,
  placeholder = '0',
  className = '',
  disabled = false,
  required = false,
}) => {
  const handleChange = (e: React.ChangeEvent<HTMLInputElement>) => {
    const digits = e.target.value.replace(/\D/g, '')
    if (!digits) {
      onChange(0)
      return
    }
    const parsed = parseInt(digits, 10)
    if (!Number.isFinite(parsed) || parsed <= 0) {
      onChange(0)
      return
    }
    onChange(Math.min(parsed, MAX_QTY))
  }

  return (
    <input
      type="text"
      inputMode="numeric"
      value={value === 0 ? '' : String(value)}
      onChange={handleChange}
      placeholder={placeholder}
      disabled={disabled}
      required={required}
      className={className}
    />
  )
}
