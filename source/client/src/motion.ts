const preference = window.matchMedia('(prefers-reduced-motion: reduce)')
const active = new Map<HTMLElement, Animation>()
export const motion = { control: 120, reveal: 180, open: 220, close: 140, easing: 'cubic-bezier(.2,.8,.2,1)' }

export function stopMotion(element: HTMLElement) {
    active.get(element)?.cancel()
    active.delete(element)
}

// Browser-driven interpolation keeps animation work out of application polling.
// Cancellation settles the promise so cleanup and dismissal can always finish.
export function animate(element: HTMLElement, frames: Keyframe[], duration = motion.reveal): Promise<void> {
    stopMotion(element)
    if (preference.matches || document.hidden || !element.isConnected || !element.animate) return Promise.resolve()
    const animation = element.animate(frames, { duration, easing: motion.easing, fill: 'both' })
    active.set(element, animation)
    return animation.finished.catch(() => {}).then(() => {
        if (active.get(element) === animation) active.delete(element)
        animation.cancel()
    })
}

function stopAll() { for (const element of active.keys()) stopMotion(element) }
preference.addEventListener('change', () => { if (preference.matches) stopAll() })
document.addEventListener('visibilitychange', () => { if (document.hidden) stopAll() })
