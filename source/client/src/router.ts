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
        }
    }
    window.addEventListener('hashchange', load)
    load()
    return element
}
export function goto(name: string, ...args: unknown[]) {
    location.hash = name === 'home' && !args.length ? '' : `/${[name, ...args].join('/')}`
}
export function redirect(from: string, to: string) {
    Route({ rule: from, Loader: van.tags.div, onLoad: () => goto(to) })
}
