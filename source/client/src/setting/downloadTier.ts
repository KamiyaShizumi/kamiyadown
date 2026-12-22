export type DownloadTier = {
    value: string
    label: '最快' | '极快' | '快' | '普通'
    connections: number
    detail: string
}

export const DEFAULT_DOWNLOAD_THREADS = '4'
export const GLOBAL_MEDIA_CONN_LIMIT = 24

export const DOWNLOAD_TIERS: DownloadTier[] = [
    {
        value: '16',
        label: '最快',
        connections: 16,
        detail: '单任务最多 16 连接',
    },
    {
        value: '8',
        label: '极快',
        connections: 8,
        detail: '单任务最多 8 连接',
    },
    {
        value: '4',
        label: '快',
        connections: 4,
        detail: '单任务最多 4 连接（默认）',
    },
    {
        value: '1',
        label: '普通',
        connections: 1,
        detail: '真单线程 · 1 连接（音视频顺序拉取）',
    },
]

export function findDownloadTier(raw: string | undefined): DownloadTier | null {
    const val = (raw ?? '').trim()
    return DOWNLOAD_TIERS.find(t => t.value === val) ?? null
}

export function normalizeLoadedDownloadThreads(raw: string | undefined): string {
    const trimmed = (raw ?? '').trim()
    if (!trimmed) return DEFAULT_DOWNLOAD_THREADS
    const n = Number(trimmed)
    if (Number.isInteger(n) && n >= 1 && n <= 16) return String(n)
    return DEFAULT_DOWNLOAD_THREADS
}

export function describeLegacyThreads(raw: string | undefined): string {
    const trimmed = (raw ?? '').trim()
    if (!trimmed || findDownloadTier(trimmed)) return ''
    return `当前沿用旧设置：单任务最多 ${trimmed} 连接（未自动改动，点击上方四个档位后切换）`
}
