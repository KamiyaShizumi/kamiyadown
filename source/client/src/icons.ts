import van from 'vanjs-core'

const { svg, path, rect, polyline, line, circle } = van.tags('http://www.w3.org/2000/svg')
export type IconName = 'download' | 'link' | 'settings' | 'folder' | 'sun' | 'moon' | 'monitor' | 'check' | 'refresh' | 'trash' | 'play' | 'arrow' | 'login' | 'alert' | 'account' | 'close' | 'external' | 'search' | 'plus' | 'chevronDown' | 'stop' | 'info' | 'clear'

export function Icon(name: IconName, className = '') {
    const shapes = {
        plus: () => [path({ d: 'M12 4v16M4 12h16' })],
        chevronDown: () => [polyline({ points: '6 9 12 15 18 9' })],
        stop: () => [rect({ x: 6, y: 6, width: 12, height: 12, rx: 2 })],
        info: () => [circle({ cx: 12, cy: 12, r: 9 }), line({ x1: 12, y1: 11, x2: 12, y2: 16 }), circle({ cx: 12, cy: 8, r: .5 })],
        clear: () => [circle({ cx: 12, cy: 12, r: 9 }), path({ d: 'm9 9 6 6M9 15l6-6' })],
        account: () => [circle({ cx: 12, cy: 8, r: 4 }), path({ d: 'M4 21v-2a8 8 0 0 1 16 0v2' })],
        close: () => [path({ d: 'm6 6 12 12M6 18 18 6' })],
        external: () => [path({ d: 'M14 3h7v7m0-7L10 14M10 3H3v18h18v-7' })],
        search: () => [circle({ cx: 10, cy: 10, r: 6 }), path({ d: 'm15 15 6 6' })],
        download: () => [path({ d: 'M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4' })],
        link: () => [path({ d: 'm10 13 4-4m-5 7-2 2a4.24 4.24 0 0 1-6-6l4-4a4.24 4.24 0 0 1 6 0m2 0 2-2a4.24 4.24 0 0 1 6 6l-4 4a4.24 4.24 0 0 1-6 0', transform: 'translate(1 0)' })],
        settings: () => [path({ d: 'm9 3-1 3-3 1-2 3 2 2-1 3 3 2 1 3h4l1-3 3-1 3-3-2-2 1-3-3-2-1-3Z' }), circle({ cx: 10.5, cy: 11.5, r: 3 })],
        folder: () => [path({ d: 'M3 7V5h6l2 2h10v13H3Zm0 4h18' })],
        sun: () => [circle({ cx: 12, cy: 12, r: 4 }), path({ d: 'M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5' })],
        moon: () => [path({ d: 'M20 14.1A8.5 8.5 0 0 1 9.9 4a8.5 8.5 0 1 0 10.2 10.2Z' })],
        monitor: () => [rect({ x: 3, y: 4, width: 18, height: 13, rx: 2 }), path({ d: 'M8 21h8m-4-4v4' })],
        check: () => [polyline({ points: '5,12 10,17 19,7' })],
        refresh: () => [path({ d: 'M20 7v5h-5M4 17v-5h5M6 6a8 8 0 0 1 13 3M5 15a8 8 0 0 0 13 3' })],
        trash: () => [path({ d: 'M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7m4-7v7' })],
        play: () => [path({ d: 'm9 5 11 7-11 7Z' })],
        arrow: () => [path({ d: 'M5 12h14m-6-6 6 6-6 6' })],
        login: () => [path({ d: 'M14 3h7v18h-7M3 12h12m-4-4 4 4-4 4' })],
        alert: () => [path({ d: 'm12 3 10 18H2Z' }), line({ x1: 12, y1: 9, x2: 12, y2: 14 }), circle({ cx: 12, cy: 17, r: .5 })],
    }
    return svg({ class: `icon ${className}`, viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', 'stroke-width': 1.7, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' }, ...shapes[name]())
}

export function BrandMark() {
    return van.tags.img({ class: 'brand-mark', src: '/favicon.svg', alt: '', 'aria-hidden': 'true', width: 40, height: 40 })
}
export function ArchiveArt(icon: IconName) {
    const src = icon === 'link' ? '/art/empty-parse.svg' : '/art/empty-download.svg'
    return van.tags.img({ class: 'archive-art', src, alt: '', 'aria-hidden': 'true', width: 230, height: 164 })
}
