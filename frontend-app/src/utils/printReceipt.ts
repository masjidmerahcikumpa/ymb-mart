/**
 * Clone a thermal receipt element into a top-level `#bmart-print-root` directly under `document.body`
 * and print using strict 58mm roll / 46mm safe printable area rules.
 *
 * Scoped via `body.printing-thermal` + dynamic `@page { size: 58mm auto; margin: 0; }`
 * so A4 reports (e.g. DailyReportView) remain unaffected.
 */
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
  window.setTimeout(cleanup, 4000)
  window.print()
}
