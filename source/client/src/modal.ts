import { Modal as BootstrapModal } from 'bootstrap'
import { animate, motion, stopMotion } from './motion'

// Bootstrap owns focus trapping, Escape, scroll locking and accessibility.
// Its synchronous lifecycle lets a close interrupt an opening animation.
export class Modal {
    private modal: BootstrapModal
    private panel: HTMLElement
    private closing = false
    private commitClose = false
    private generation = 0
    constructor(private element: HTMLElement) {
        element.classList.remove('fade')
        this.panel = element.querySelector<HTMLElement>('.modal-content')!
        this.modal = new BootstrapModal(element)
        element.addEventListener('shown.bs.modal', () => {
            animate(this.panel, [{ opacity: 0, transform: 'translateY(8px)' }, { opacity: 1, transform: 'none' }], motion.open)
            const backdrop = this.backdrop()
            if (backdrop) animate(backdrop, [{ opacity: 0 }, { opacity: .55 }], motion.reveal)
        })
        element.addEventListener('hide.bs.modal', event => {
            if (this.commitClose) return
            event.preventDefault()
            if (this.closing) return
            this.closing = true
            const version = ++this.generation
            const current = getComputedStyle(this.panel)
            const panelAnimation = animate(this.panel, [
                { opacity: current.opacity, transform: current.transform },
                { opacity: 0, transform: 'translateY(6px)' },
            ], motion.close)
            const backdrop = this.backdrop()
            const backdropAnimation = backdrop ? animate(backdrop, [
                { opacity: getComputedStyle(backdrop).opacity }, { opacity: 0 },
            ], motion.close) : Promise.resolve()
            Promise.all([panelAnimation, backdropAnimation]).then(() => {
                if (version !== this.generation) return
                this.closing = false
                this.commitClose = true
                this.modal.hide()
                this.commitClose = false
            })
        })
    }
    private backdrop() { return document.querySelector<HTMLElement>('.modal-backdrop') }
    show() {
        if (this.closing) {
            this.generation++
            this.closing = false
            stopMotion(this.panel)
            const backdrop = this.backdrop()
            if (backdrop) stopMotion(backdrop)
        }
        this.modal.show()
    }
    hide() { this.modal.hide() }
}
