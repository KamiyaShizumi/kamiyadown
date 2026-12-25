export type FileDeliveryMode = 'local' | 'staged' | 'direct'

export type DestinationContext = {
    isLAN?: boolean
    folder?: string
    stageStatus?: string
    taskStatus?: string
}

export function normalizeDeliveryMode(mode?: string): FileDeliveryMode {
    if (mode === 'staged' || mode === 'lan') return 'staged'
    if (mode === 'direct') return 'direct'
    return 'local'
}

export function destinationShortLabel(mode?: string, isLAN = false): string {
    const m = normalizeDeliveryMode(mode)
    if (m === 'staged') return '主机暂存'
    if (m === 'direct') return '直传当前设备'
    return isLAN ? '主机预设目录' : '本机下载目录'
}

export function destinationText(mode?: string, ctx: DestinationContext = {}): string {
    const m = normalizeDeliveryMode(mode)
    const isLAN = Boolean(ctx.isLAN)
    if (m === 'staged') {
        if (ctx.taskStatus === 'done' && ctx.stageStatus === 'ready') {
            return '已在主机暂存区就绪 → 点击「保存到当前设备」（可续传，多设备可领取）'
        }
        if (ctx.stageStatus === 'cleaned' || ctx.stageStatus === 'expired') {
            return '主机暂存文件已清理或过期，当前设备无法再从暂存保存'
        }
        return '先下载到主机暂存区 → 就绪后在任务队列点「保存到当前设备」（可续传，多设备可领取）'
    }
    if (m === 'direct') {
        if (ctx.stageStatus === 'completed' || ctx.taskStatus === 'done') {
            return '已传到领取设备（主机未保留副本）'
        }
        if (ctx.stageStatus === 'interrupted' || ctx.taskStatus === 'error') {
            return '确认后由主机直接传到当前设备，主机未保留副本（不支持断点续传）'
        }
        return '确认后由主机直接传到当前设备，主机不保留副本（不支持断点续传）'
    }
    if (isLAN) {
        return '仅保留在主机预设目录（当前设备不会收到文件）'
    }
    const cleanFolder = (ctx.folder || '').trim()
    return cleanFolder
        ? `保存到本机下载目录：${cleanFolder}`
        : '保存到本机下载目录'
}
