import van from 'vanjs-core'
import { desktopChannel } from './desktopTransport'
import { notify } from './view'

export type Appearance = 'system' | 'light' | 'dark'
const key = 'kamiyadown.appearance'
const media = window.matchMedia('(prefers-color-scheme: dark)')
const valid = (value: unknown): value is Appearance => ['system', 'light', 'dark'].includes(value as string)
function read(): Appearance {
    try {
        const value = localStorage.getItem(key) ?? localStorage.getItem('bilidown.appearance')
        return valid(value) ? value : 'system'
    } catch { return 'system' }
}
const nativeAppearance = (globalThis as { kamiyadownAppearance?: unknown }).kamiyadownAppearance
const sessionKey = 'kamiyadown.appearance.session'
function initialAppearance(): Appearance {
    if (!valid(nativeAppearance)) return read()
    try {
        const saved = JSON.parse(sessionStorage.getItem(sessionKey) || 'null')
        if (saved?.baseline === nativeAppearance && valid(saved?.value)) return saved.value
    } catch { /* The native preference remains available when session storage is unavailable. */ }
    return nativeAppearance
}
export const appearance = van.state<Appearance>(initialAppearance())
let saveQueue = Promise.resolve()
export const resolvedAppearance = van.state<'light' | 'dark'>('light')
function apply() {
    const mode = appearance.val === 'system' ? (media.matches ? 'dark' : 'light') : appearance.val
    document.documentElement.dataset.bsTheme = mode
    document.documentElement.style.colorScheme = mode
    resolvedAppearance.val = mode
    document.querySelector('meta[name="theme-color"]')?.setAttribute('content', mode === 'dark' ? '#181a24' : '#f3f4f7')
}
export function setAppearance(value: Appearance) {
    if (!valid(value)) return
    appearance.val = value
    try { localStorage.setItem(key, value) } catch { /* Session-only preference if storage is unavailable. */ }
    if (valid(nativeAppearance)) {
        try { sessionStorage.setItem(sessionKey, JSON.stringify({ baseline: nativeAppearance, value })) } catch { /* Keep the applied selection. */ }
    }
    const ipc = valid(nativeAppearance) ? desktopChannel('appearance') : undefined
    if (ipc) saveQueue = saveQueue.then(async () => {
        const result = await ipc.postMessage({ action: 'set', value }) as { status?: string }
        if (result?.status !== 'saved') throw new Error('Appearance not saved')
    }).catch(() => notify('外观已应用，本次未能保存。'))
    apply()
}
media.addEventListener('change', apply)
window.addEventListener('storage', event => {
    if (event.key === key || event.key === null) {
        appearance.val = read()
        apply()
    }
})
apply()
