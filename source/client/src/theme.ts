import van from 'vanjs-core'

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
export const appearance = van.state<Appearance>(read())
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
