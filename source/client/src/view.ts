// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import { Icon, IconName, ArchiveArt } from './icons'
import { animate, motion, stopMotion } from './motion'

const { div, h1, h2, p, span, button, dialog, form } = van.tags
export const LoadingBox = () => div({ class: 'loading-box', role: 'status' },
    span({ class: 'spinner', 'aria-hidden': 'true' }), span('正在加载…'),
)
export const PageHeading = (title: string, description: string) => div({ class: 'page-heading' },
    h1({ tabindex: -1 }, title), p(description),
)
export const EmptyState = (icon: IconName, title: string, detail: string) => div({ class: 'empty-state' },
    ArchiveArt(icon), div({ class: 'empty-copy' }, h2(title), p(detail)),
)
export type Tone = 'neutral' | 'info' | 'success' | 'warn' | 'danger'
export const Chip = (tone: Tone, content: string | (() => string), extraClass = '') =>
    span({ class: `chip is-${tone}${extraClass ? ` ${extraClass}` : ''}` }, content)
export const Callout = (
    tone: Tone,
    title: string | (() => string),
    body?: string | HTMLElement | (() => string | HTMLElement),
    actions?: HTMLElement | HTMLElement[],
    opts: { role?: string; extraClass?: string } = {},
) => div({
    class: `callout is-${tone}${opts.extraClass ? ` ${opts.extraClass}` : ''}`,
    role: opts.role || (tone === 'danger' ? 'alert' : 'status'),
},
    div({ class: 'callout-body' },
        div({ class: 'callout-title' }, title),
        body ? div({ class: 'callout-text' }, body) : '',
    ),
    actions ? div({ class: 'callout-actions' }, actions) : '',
)
export const DestinationLine = (mode: string, text: string | (() => string), extraClass = '') =>
    div({ class: `task-destination${extraClass ? ` ${extraClass}` : ''}`, 'data-destination': mode },
        Icon(mode === 'direct' ? 'download' : mode === 'staged' ? 'monitor' : 'folder'),
        span({ class: 'destination-text' }, text),
    )
export const ErrorState = (message: string | (() => string), actions: HTMLElement | HTMLElement[]) =>
    div({ class: 'connection-error callout is-danger', role: 'alert' },
        Icon('alert'),
        div({ class: 'callout-body' },
            p({ class: 'callout-text' }, message),
            div({ class: 'connection-actions' }, actions),
        ),
    )
export function confirmAction(title: string, detail: string, action: string, destructive = false): Promise<boolean> {
    const previousFocus = document.activeElement as HTMLElement | null
    return new Promise(resolve => {
        const modal = dialog({ class: 'confirm-dialog', 'aria-labelledby': 'confirm-title', 'aria-describedby': 'confirm-detail' },
            form({ method: 'dialog' },
                div({ class: `dialog-symbol ${destructive ? 'is-destructive' : ''}` }, Icon(destructive ? 'alert' : 'check')),
                h2({ id: 'confirm-title' }, title), p({ id: 'confirm-detail' }, detail),
                div({ class: 'dialog-actions' },
                    button({ class: 'btn btn-secondary', value: 'cancel', autofocus: true }, '取消'),
                    button({ class: `btn ${destructive ? 'btn-danger' : 'btn-primary'}`, value: 'confirm' }, action),
                ),
            ),
        )
        let closing = false
        const dismiss = async (value: string) => {
            if (closing) return
            closing = true
            const current = getComputedStyle(modal)
            await animate(modal, [{ opacity: current.opacity, transform: current.transform }, { opacity: 0, transform: 'translateY(6px)' }], motion.close)
            modal.close(value)
        }
        modal.addEventListener('submit', event => {
            event.preventDefault()
            dismiss((event as SubmitEvent).submitter?.getAttribute('value') || 'cancel')
        })
        modal.addEventListener('cancel', event => { event.preventDefault(); dismiss('cancel') })
        const leave = () => dismiss('cancel')
        window.addEventListener('hashchange', leave)
        modal.addEventListener('close', () => {
            const accepted = modal.returnValue === 'confirm'
            stopMotion(modal)
            window.removeEventListener('hashchange', leave)
            modal.remove()
            if (previousFocus?.getClientRects().length) previousFocus.focus()
            resolve(accepted)
        }, { once: true })
        document.body.append(modal)
        modal.showModal()
        animate(modal, [{ opacity: 0, transform: 'translateY(8px)' }, { opacity: 1, transform: 'none' }], motion.open)
    })
}
const toastMessage = van.state('')
let toastTimer: ReturnType<typeof setTimeout>
export const ToastRegion = () => {
    const text = span()
    const message = div({ class: 'toast-message', hidden: true }, Icon('check'), text)
    let generation = 0
    van.derive(() => {
        const value = toastMessage.val
        const version = ++generation
        if (value) {
            text.textContent = value
            message.hidden = false
            animate(message, [{ opacity: 0, transform: 'translateY(6px)' }, { opacity: 1, transform: 'none' }])
        } else if (!message.hidden) {
            animate(message, [{ opacity: 1 }, { opacity: 0 }], motion.close).then(() => {
                if (version === generation) message.hidden = true
            })
        }
    })
    return div({ class: 'toast-region', role: 'status', 'aria-live': 'polite', 'aria-atomic': 'true' }, message)
}
export function notify(message: string) {
    clearTimeout(toastTimer)
    toastMessage.val = message
    toastTimer = setTimeout(() => toastMessage.val = '', 4500)
}
