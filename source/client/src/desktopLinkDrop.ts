// SPDX-License-Identifier: AGPL-3.0-only
type DropData = {
    types: ArrayLike<string>
    items?: ArrayLike<{ kind: string }>
    files?: { length: number }
    getData: (type: string) => string
}
function acceptsText(data: DropData | null): boolean {
    if (!data) return false
    try {
        const types = Array.from(data.types, type => type.toLowerCase())
        if (types.includes('files') || types.includes('public.file-url') || data.files?.length ||
            Array.from(data.items || []).some(item => item.kind === 'file')) return false
        return types.includes('text/uri-list') || types.includes('text/plain')
    } catch { return false }
}
// Only the data attached to this drop is read. Files and HTML are never read.
export function droppedLink(data: DropData | null): string | null {
    if (!acceptsText(data)) return null
    try {
        const uri = data!.getData('text/uri-list')
        if (typeof uri !== 'string' || uri.length > 8192) return null
        const lines = uri.trim() ? uri.split(/\r?\n/).map(line => line.trim()).filter(line => line && !line.startsWith('#')) : []
        if (uri.trim() && lines.length !== 1) return null
        const raw = uri.trim() ? lines[0] : data!.getData('text/plain')
        if (typeof raw !== 'string' || raw.length > 8192) return null
        const link = raw.trim()
        if (!/^https?:\/\//i.test(link) || /[\s\\\u0000-\u001f\u007f]/.test(link)) return null
        const url = new URL(link)
        if (!['http:', 'https:'].includes(url.protocol) || !url.hostname || url.username || url.password) return null
        return link
    } catch { return null }
}
type Environment = {
    available: () => boolean
    active: () => boolean
    busy: () => boolean
    value: () => string
    commit: (link: string) => void
    confirm: () => Promise<boolean>
    focus: () => Promise<unknown>
    notify: (text: string) => void
}
export function desktopLinkDropHandlers(env: Environment): Partial<Record<'ondragover' | 'ondrop', (event: DragEvent) => void>> {
    if (!env.available()) return {}
    let pending = false
    return {
        ondragover(event) {
            event.preventDefault(); event.stopPropagation()
            if (event.dataTransfer) event.dataTransfer.dropEffect = event.isTrusted && !pending && env.active() && !env.busy() && acceptsText(event.dataTransfer) ? 'copy' : 'none'
        },
        async ondrop(event) {
            event.preventDefault(); event.stopPropagation()
            if (event.dataTransfer) event.dataTransfer.dropEffect = 'none'
            if (!event.isTrusted) return
            if (pending || !env.active() || env.busy()) { env.notify('请先完成当前操作。'); return }
            const link = droppedLink(event.dataTransfer)
            if (!link) { env.notify('请拖入单个 HTTP 或 HTTPS 链接。'); return }
            if (event.dataTransfer) event.dataTransfer.dropEffect = 'copy'
            const previous = env.value()
            pending = true
            let committed = false
            try {
                if (previous.trim() === link) { await env.focus(); return }
                if (previous && !await env.confirm()) return
                if (!env.active() || env.busy() || env.value() !== previous) return
                env.commit(link); committed = true
                await env.focus()
            } catch {
                env.notify(committed ? '链接已填入，可点击“解析视频”继续。' : '暂时无法接收链接，请重试。')
            } finally { pending = false }
        },
    }
}
