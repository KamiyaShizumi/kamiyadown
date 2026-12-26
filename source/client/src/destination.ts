export type FileDeliveryMode = 'local' | 'legacy'

export type DestinationContext = {
    folder?: string
    stageStatus?: string
    taskStatus?: string
}

export function normalizeDeliveryMode(mode?: string): FileDeliveryMode {
    if (mode === 'staged' || mode === 'direct' || mode === 'lan' || mode === 'legacy') return 'legacy'
    return 'local'
}

export function destinationShortLabel(mode?: string): string {
    return normalizeDeliveryMode(mode) === 'legacy' ? '历史局域网记录' : '本机下载目录'
}

export function destinationText(mode?: string, ctx: DestinationContext = {}): string {
    if (normalizeDeliveryMode(mode) === 'legacy') {
        return '历史局域网记录（局域网功能已移除，仅保留记录）'
    }
    const cleanFolder = (ctx.folder || '').trim()
    return cleanFolder
        ? `保存到本机下载目录：${cleanFolder}`
        : '保存到本机下载目录'
}
