import van from 'vanjs-core'
import { animate, stopMotion } from './motion'

export const nowHash = () => location.hash.startsWith('#/') ? location.hash.slice(2) : 'home'
export const now = van.state(nowHash())
window.addEventListener('hashchange', () => now.val = nowHash())
type Context = { args: string[] }
type Config<E extends HTMLElement> = {
    rule: string | RegExp
    Loader: () => E
    onFirst?: (this: Context) => unknown
    onLoad?: (this: Context) => unknown
}
// Resolve visibility before asynchronous hooks. A hook completing on an old
// route must never reveal that page over the newly selected one.
export function Route<E extends HTMLElement>(config: Config<E>): E {
    const element = config.Loader()
    element.classList.add('route-page')
    element.hidden = true
    const context: Context = { args: [] }
    let first: Promise<unknown> | undefined
    let generation = 0
    const match = (): string[] | undefined => {
        const hash = nowHash()
        if (typeof config.rule !== 'string') return hash.match(config.rule)?.slice(1)
        const [name, ...args] = hash.split('/')
        return name === config.rule ? args : undefined
    }
    const load = async () => {
        const version = ++generation
        const args = match()
        const entering = element.hidden && !!args
        element.hidden = !args
        if (!args) { stopMotion(element); return }
        if (entering) requestAnimationFrame(() => {
            if (version === generation && match()) animate(element, [{ opacity: .35 }, { opacity: 1 }])
        })
        context.args = args
        try {
            first ??= Promise.resolve().then(() => config.onFirst?.call(context))
            await first
            if (version !== generation || !match()) return
            await config.onLoad?.call(context)
        } catch (error) {
            console.error('Page could not be loaded', error)
        } finally {
            element.hidden = !match()
            if (version === generation && !element.hidden) window.dispatchEvent(new Event('kamiyadown:route-ready'))
        }
    }
    window.addEventListener('hashchange', load)
    load()
    return element
}
export function goto(name: string, ...args: unknown[]) {
    location.hash = name === 'home' && !args.length ? '' : `/${[name, ...args].join('/')}`
}
// Wait for the existing Route hooks; never reload an already active route.
export function navigateAndFocus(name: string, selector: string): Promise<boolean> {
    const active = () => nowHash().split('/')[0] === name
    const focus = () => new Promise<boolean>(resolve => requestAnimationFrame(() => {
        if (!active()) { resolve(false); return }
        const target = document.querySelector<HTMLElement>(selector)
        const usable = (element: HTMLElement | null) => element && element.getClientRects().length && !element.matches(':disabled')
        const element = usable(target) ? target : document.querySelector<HTMLElement>('#main-content .route-page:not([hidden]) h1')
        if (!usable(element)) { resolve(false); return }
        element!.focus()
        resolve(document.activeElement === element)
    }))
    if (active()) return focus()
    return new Promise(resolve => {
        let finished = false
        const finish = (ready: boolean) => {
            if (finished) return
            finished = true
            clearTimeout(timer)
            window.removeEventListener('kamiyadown:route-ready', settled)
            window.removeEventListener('hashchange', changed)
            if (ready) focus().then(resolve); else resolve(false)
        }
        const settled = () => finish(active())
        const changed = () => { if (!active()) finish(false) }
        const timer = setTimeout(() => finish(false), 10000)
        window.addEventListener('kamiyadown:route-ready', settled)
        window.addEventListener('hashchange', changed)
        goto(name)
    })
}
export function redirect(from: string, to: string) {
    Route({ rule: from, Loader: van.tags.div, onLoad: () => goto(to) })
}
