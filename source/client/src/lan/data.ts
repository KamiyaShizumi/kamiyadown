import { ResJSON } from '../mixin'

export type DeliveryMode = 'local' | 'direct' | 'staged'

export type LANInterface = {
    name: string
    ip: string
    prefix: string
    loopback: boolean
    macAddress?: string
    networkName?: string
    description?: string
    connectionType?: 'wired' | 'wifi' | 'loopback' | 'virtual' | 'unknown'
    rxLinkSpeedMbps?: number
    txLinkSpeedMbps?: number
    linkSpeedDisplay?: string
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
    activeInterface?: LANInterface
    stagingBytes: number
    stagingFiles: number
    activeConnections: number
    activeTransfers: number
    activeDirect: number
    activeStaged: number
    maxConcurrentTransfers: number
    transferStatus: string
    updatedAt: string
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
    recoverable: boolean
    recoveryHint?: string
    streamingMux?: boolean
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

export type DirectEligibility = {
    ok: boolean
    reason: string
    streamingMux: boolean
    suggestMkv?: boolean
    notice?: string
}

export function checkDirectModeEligibility(
    downloadType: 'audio' | 'video' | 'merge',
    containerMode: string,
    includeDanmaku: boolean,
    outputExt?: string,
): DirectEligibility {
    const ext = (outputExt || '').toLowerCase()
    if (downloadType === 'audio' && includeDanmaku) {
        return {
            ok: false,
            streamingMux: false,
            reason: '仅音频模式不支持内嵌弹幕；请取消「包含弹幕」或改选「主机暂存」。',
        }
    }
    if (downloadType === 'audio' && (containerMode === 'mkv' || ext === '.mkv')) {
        return {
            ok: false,
            streamingMux: false,
            reason: '仅音频不支持 MKV 直传；请改选自动/MP4 容器，或改选「主机暂存」。',
        }
    }
    if (includeDanmaku && (containerMode === 'mp4' || ext === '.mp4')) {
        return {
            ok: false,
            streamingMux: true,
            suggestMkv: true,
            reason: 'MP4 容器无法在单流直传中无损保留 ASS 弹幕（外挂 .ass 需双文件输出）；请改选「MKV 容器」以流式无损内嵌 danmaku 轨，或改选「主机暂存」。',
        }
    }
    if (downloadType === 'merge' || includeDanmaku || containerMode === 'mkv' || ext === '.mkv') {
        return {
            ok: true,
            streamingMux: true,
            reason: '',
            notice: '将使用 FFmpeg 有界缓冲流式封装（fMP4 / MKV）直传且不在主机留副本；流式封装不支持字节断点续传，中断后需从头重试或改选「主机暂存」。',
        }
    }
    return {
        ok: true,
        streamingMux: false,
        reason: '',
        notice: '目标设备确认领取后主机才开始边下边传，不在主机留副本；上游支持 Range 时可安全断点续传。',
    }
}

export async function getLANStatus(refresh = false): Promise<LANStatus | null> {
    try {
        const qs = refresh ? '?refresh=1' : ''
        const res = await fetch(`/api/lan/status${qs}`, { signal: AbortSignal.timeout(5000) }).then(r => r.json()) as ResJSON<LANStatus>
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
