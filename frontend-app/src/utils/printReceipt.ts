import { printReceiptDirect } from '@/services/api'

/**
 * Clone a thermal receipt element into a top-level `#bmart-print-root` directly under `document.body`
 * and print using strict 58mm roll / 100% printable width rules.
 *
 * Scoped via `body.printing-thermal` + dynamic `@page { size: 58mm auto; margin: 0; }`
 * so A4 reports (e.g. DailyReportView) remain unaffected.
 */
function waitForImages(container: HTMLElement, timeoutMs = 600): Promise<void> {
  const imgs = Array.from(container.querySelectorAll('img'))
  if (imgs.length === 0) return Promise.resolve()

  const imagePromises = imgs.map(
    (img) =>
      new Promise<void>((resolve) => {
        if (img.complete) {
          resolve()
          return
        }
        const done = () => {
          img.removeEventListener('load', done)
          img.removeEventListener('error', done)
          resolve()
        }
        img.addEventListener('load', done)
        img.addEventListener('error', done)
      })
  )

  return Promise.race([
    Promise.all(imagePromises).then(() => undefined),
    new Promise<void>((resolve) => window.setTimeout(resolve, timeoutMs)),
  ])
}

export function printThermalReceipt(sourceId = 'printable-receipt'): void {
  const src = document.getElementById(sourceId)
  if (!src) {
    window.print()
    return
  }

  let root = document.getElementById('bmart-print-root')
  if (!root) {
    root = document.createElement('div')
    root.id = 'bmart-print-root'
    document.body.appendChild(root)
  }
  root.innerHTML = ''

  const clone = src.cloneNode(true) as HTMLElement
  clone.removeAttribute('id')
  clone.className = 'thermal-receipt-body'
  root.appendChild(clone)

  const pageStyleId = 'bmart-thermal-page-style'
  if (!document.getElementById(pageStyleId)) {
    const style = document.createElement('style')
    style.id = pageStyleId
    style.textContent = '@page { size: 58mm auto; margin: 0; }'
    document.head.appendChild(style)
  }

  document.body.classList.add('printing-thermal')

  let cleaned = false
  const cleanup = () => {
    if (cleaned) return
    cleaned = true
    window.removeEventListener('afterprint', cleanup)
    document.body.classList.remove('printing-thermal')
    const r = document.getElementById('bmart-print-root')
    if (r) r.innerHTML = ''
    const ps = document.getElementById(pageStyleId)
    if (ps) ps.remove()
  }

  window.addEventListener('afterprint', cleanup)
  window.setTimeout(cleanup, 15000)

  waitForImages(clone, 600).then(() => {
    window.print()
  })
}

export async function printSmartReceipt(options: {
  txId?: string
  sourceId?: string
  thermalPrinterName?: string
  openDrawer?: boolean
  onDirectSuccess?: (printer: string) => void
  onDirectError?: (msg: string) => void
}): Promise<'direct' | 'browser'> {
  const printerName = (options.thermalPrinterName || '').trim()
  const txId = (options.txId || '').trim()

  if (printerName && txId) {
    try {
      const res = await printReceiptDirect(txId, printerName, options.openDrawer)
      if (options.onDirectSuccess) options.onDirectSuccess(res.printer || printerName)
      return 'direct'
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Gagal cetak ESC/POS langsung'
      console.warn('[Print] Direct ESC/POS failed, falling back to browser print:', msg)
      if (options.onDirectError) options.onDirectError(msg)
    }
  }

  printThermalReceipt(options.sourceId || 'printable-receipt')
  return 'browser'
}
