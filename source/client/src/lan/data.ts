import { ResJSON } from '../mixin'

export type DeliveryMode = 'local' | 'direct' | 'staged'

export type LANInterface = {
    name: string
    ip: string
    prefix: string
    loopback: boolean
}

export type LANConfig = {
    enabled: boolean
    bindIp: string
    port: number
    useTls: boolean
    stageTtlHours: number
    stageMaxMb: number
    claimTtlMinutes: number
}

export type LANStatus = {
    config: LANConfig
    running: boolean
    boundAddr?: string
    claimBaseUrl?: string
    tlsFingerprint?: string
    lastError?: string
    interfaces: LANInterface[]
    stagingBytes: number
    stagingFiles: number
}

export type LANClaim = {
    code: string
    taskId: number
    mode: 'direct' | 'staged'
    status: string
    expiresAt: string
    createdAt: string
    confirmedAt?: string
    lastError?: string
    transferredBytes: number
    totalBytes: number
    resumable: boolean
    claimUrl?: string
    title?: string
    outputExt?: string
    streamInfo?: string
    stageStatus?: string
    taskStatus?: string
    stageBytes?: number
    canDownload: boolean
    statusReason?: string
}

export function checkDirectModeEligibility(
    downloadType: 'audio' | 'video' | 'merge',
    containerMode: string,
    includeDanmaku: boolean,
    outputExt?: string,
): { ok: boolean; reason: string } {
    if (downloadType === 'merge') {
        return { ok: false, reason: '音视频合并需要完整文件经 FFmpeg 混流封装，不支持直传；请改选「主机暂存」。' }
    }
    if (includeDanmaku) {
        return { ok: false, reason: '包含弹幕需要本地生成并封装字幕，不支持直传；请改选「主机暂存」。' }
    }
    if (containerMode === 'mkv' || (outputExt || '').toLowerCase() === '.mkv') {
        return { ok: false, reason: 'MKV 封装需要本地混流处理，不支持直传；请改选「主机暂存」。' }
    }
    return { ok: true, reason: '' }
}

export async function getLANStatus(): Promise<LANStatus | null> {
    try {
        const res = await fetch('/api/lan/status', { signal: AbortSignal.timeout(5000) }).then(r => r.json()) as ResJSON<LANStatus>
        if (!res.success || !res.data || !res.data.config) return null
        return res.data
    } catch {
        return null
    }
}

export async function saveLANConfig(config: LANConfig): Promise<LANStatus> {
    const res = await fetch('/api/lan/config', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(config),
        signal: AbortSignal.timeout(10000),
    }).then(r => r.json()) as ResJSON<LANStatus>
    if (!res.success) throw new Error(res.message || '保存局域网设置失败')
    return res.data
}

export async function createLANClaim(taskId: number): Promise<LANClaim> {
    const res = await fetch('/api/lan/claims/create', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ taskId }),
        signal: AbortSignal.timeout(8000),
    }).then(r => r.json()) as ResJSON<LANClaim>
    if (!res.success) throw new Error(res.message || '生成领取码失败')
    return res.data
}

export async function listLANClaims(taskId = 0): Promise<LANClaim[]> {
    try {
        const qs = taskId > 0 ? `?taskId=${taskId}` : ''
        const res = await fetch(`/api/lan/claims${qs}`, { signal: AbortSignal.timeout(5000) }).then(r => r.json()) as ResJSON<LANClaim[]>
        if (!res.success || !Array.isArray(res.data)) return []
        return res.data
    } catch {
        return []
    }
}

export async function revokeLANClaim(code: string): Promise<void> {
    const res = await fetch('/api/lan/claims/revoke', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ code }),
        signal: AbortSignal.timeout(8000),
    }).then(r => r.json()) as ResJSON
    if (!res.success) throw new Error(res.message || '撤销领取码失败')
}

export async function cleanLANStage(taskId = 0): Promise<{ message: string; status?: LANStatus }> {
    const res = await fetch('/api/lan/stage/clean', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(taskId > 0 ? { taskId } : { expired: true }),
        signal: AbortSignal.timeout(8000),
    }).then(r => r.json()) as ResJSON<LANStatus>
    if (!res.success) throw new Error(res.message || '清理暂存失败')
    return { message: res.message, status: res.data }
}
