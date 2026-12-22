export function formatBytes(value: number): string {
    if (!Number.isFinite(value) || value <= 0) return '0 B'
    const units = ['B', 'KB', 'MB', 'GB', 'TB']
    const index = Math.max(0, Math.min(units.length - 1, Math.floor(Math.log(value) / Math.log(1024))))
    const scaled = value / 1024 ** index
    return `${scaled.toFixed(index === 0 || scaled >= 100 ? 0 : 1)} ${units[index]}`
}
export const formatSpeed = (value: number) => `${formatBytes(value)}/s`

export function formatDuration(seconds: number): string {
    if (!Number.isFinite(seconds) || seconds <= 0) return '0秒'
    const s = Math.floor(seconds)
    const h = Math.floor(s / 3600)
    const m = Math.floor((s % 3600) / 60)
    const rem = s % 60
    if (h > 0) return `${h}时${m}分${rem}秒`
    if (m > 0) return `${m}分${rem}秒`
    return `${rem}秒`
}

export function formatBitrate(bps: number): string {
    if (!Number.isFinite(bps) || bps <= 0) return ''
    if (bps >= 1000000) return `${(bps / 1000000).toFixed(1)} Mbps`
    return `${Math.round(bps / 1000)} kbps`
}

export function transferPhase(item: { phase?: string; downloadType: string; audioProgress: number; videoProgress: number; mergeProgress: number }) {
    if (item.phase) return item.phase
    if (item.downloadType === 'audio') return 'audio'
    if (item.downloadType === 'video') return 'video'
    return item.videoProgress === 0 ? 'audio' : item.mergeProgress === 0 ? 'video' : 'merging'
}

export const phaseLabels: Record<string, string> = {
    waiting: '等待下载', held: '已暂缓排队', audio: '正在下载音频', video: '正在下载视频', waiting_merge: '等待处理媒体', merging: '正在处理媒体', done: '已完成', error: '下载失败', canceled: '已取消',
}

export const trackStateLabels: Record<string, string> = {
    waiting: '等待中', downloading: '下载中', fetching: '拉取中', converting: '转换中', waiting_merge: '等待封装', merging: '封装中', empty: '暂无弹幕', done: '已完成', error: '失败', canceled: '已取消',
}

export const isDownloadPhase = (phase: string) => phase === 'audio' || phase === 'video'
