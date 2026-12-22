import { ResJSON } from '../mixin'
import { csrfHeaders } from './workbench'

export type DeliveryMode = 'local' | 'direct' | 'staged'

export type StagingSpaceStatus = 'sufficient' | 'tight' | 'insufficient' | 'unknown'
export type StagingSizeBasis = 'known' | 'estimated' | 'unknown'

export type StagingSpaceCheckItem = {
    knownBytes?: number
    estimatedBytes?: number
    downloadType?: 'audio' | 'video' | 'merge'
    outputExt?: string
    includeDanmaku?: boolean
}

export type StagingSpaceAssessment = {
    status: StagingSpaceStatus
    statusLabel: string
    sizeBasis: StagingSizeBasis
    sizeBasisLabel: string
    estimatedOutputBytes: number
    requiredPeakBytes: number
    canSubmit: boolean
    directEligible: boolean
    directIneligibleReason?: string
    limitingFactor?: 'disk' | 'quota' | ''
    summary: string
    nextStep?: string
}

export async function checkStagingSpace(items: StagingSpaceCheckItem[], signal?: AbortSignal): Promise<StagingSpaceAssessment> {
    const combined = signal ? AbortSignal.any([signal, AbortSignal.timeout(6000)]) : AbortSignal.timeout(6000)
    const res = await fetch('/api/workbench/staging/check', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
        body: JSON.stringify({ items }),
        signal: combined,
    })
    const json = await res.json() as ResJSON<StagingSpaceAssessment>
    if (!res.ok || !json.success || !json.data) {
        throw new Error(json.message || '暂时无法检查主机空间')
    }
    return json.data
}

export type DirectBufferTier = 'small' | 'medium' | 'large'

export type DirectBufferTierOption = {
    tier: DirectBufferTier
    label: string
    capacityMiB: number
    chunkKiB: number
    tempDiskBytes: number
    note: string
}

export const DIRECT_BUFFER_CHUNK_KIB = 256
export const DIRECT_BUFFER_GLOBAL_CAP_MIB = 96

export const DIRECT_BUFFER_TIERS: DirectBufferTierOption[] = [
    {
        tier: 'small',
        label: '小档',
        capacityMiB: 4,
        chunkKiB: DIRECT_BUFFER_CHUNK_KIB,
        tempDiskBytes: 0,
        note: '低内存占用，适合内存受限主机或网络稳定的局域网环境。',
    },
    {
        tier: 'medium',
        label: '中档（默认）',
        capacityMiB: 16,
        chunkKiB: DIRECT_BUFFER_CHUNK_KIB,
        tempDiskBytes: 0,
        note: '内存与平滑抖动之间的均衡默认档位。',
    },
    {
        tier: 'large',
        label: '大档',
        capacityMiB: 48,
        chunkKiB: DIRECT_BUFFER_CHUNK_KIB,
        tempDiskBytes: 0,
        note: '大档用于吸收短暂读写不均，可能改善抖动时的稳定吞吐，但不改变网卡协商速率、不保证更快。',
    },
]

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

export type LANServiceDiscovery = {
    protocol: string
    serviceType: string
    serviceName?: string
    active: boolean
    reason: string
}

export type LANDiscoveredDevice = {
    sessionId: string
    label: string
    deviceType: 'mobile' | 'tablet' | 'desktop' | 'browser'
    remoteIp: string
    status: 'online' | 'stale'
    willing: boolean
    sseConnected: boolean
    firstSeen: string
    lastSeen: string
}

export type LANDevicesSnapshot = {
    serviceDiscovery: LANServiceDiscovery
    devices: LANDiscoveredDevice[]
    updatedAt: string
}

export function formatBinaryBytes(bytes: number): string {
    if (!Number.isFinite(bytes) || bytes <= 0) return '0 B'
    if (bytes < 1024) return `${Math.round(bytes)} B`
    if (bytes < 1024 * 1024) {
        const v = bytes / 1024
        return `${Number.isInteger(v) ? v : v.toFixed(1).replace(/\.0$/, '')} KiB`
    }
    if (bytes < 1024 * 1024 * 1024) {
        const v = bytes / (1024 * 1024)
        return `${Number.isInteger(v) ? v : v.toFixed(1).replace(/\.0$/, '')} MiB`
    }
    const v = bytes / (1024 * 1024 * 1024)
    return `${Number.isInteger(v) ? v : v.toFixed(2).replace(/\.00$/, '')} GiB`
}

export type LANStatus = {
    config: LANConfig
    running: boolean
    boundAddr?: string
    claimBaseUrl?: string
    claimEntryUrl?: string
    workbenchEntryUrl?: string
    activeSessions?: number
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
    directBufferInUseBytes?: number
    directBufferCapBytes?: number
    directBufferChunkBytes?: number
    serviceDiscovery?: LANServiceDiscovery
    discoveredDevices?: LANDiscoveredDevice[]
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
        headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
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
        headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
        body: JSON.stringify({ code }),
        signal: AbortSignal.timeout(8000),
    }).then(r => r.json()) as ResJSON
    if (!res.success) throw new Error(res.message || '撤销领取码失败')
}

export async function revokeAllLANSessions(): Promise<{ message: string; status?: LANStatus }> {
    const res = await fetch('/api/lan/sessions/revoke', {
        method: 'POST',
        signal: AbortSignal.timeout(8000),
    }).then(r => r.json()) as ResJSON<LANStatus>
    if (!res.success) throw new Error(res.message || '撤销会话失败')
    return { message: res.message, status: res.data }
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

export async function listLANDevices(): Promise<LANDevicesSnapshot | null> {
    try {
        const res = await fetch('/api/lan/devices', { signal: AbortSignal.timeout(5000) }).then(r => r.json()) as ResJSON<LANDevicesSnapshot>
        if (!res.success || !res.data) return null
        return res.data
    } catch {
        return null
    }
}

export async function sendLANHandoff(code: string, sessionId: string): Promise<{ message: string; device?: LANDiscoveredDevice }> {
    const res = await fetch('/api/lan/handoff', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ code, sessionId }),
        signal: AbortSignal.timeout(8000),
    }).then(r => r.json()) as ResJSON<LANDiscoveredDevice>
    if (!res.success) throw new Error(res.message || '发送领取提示失败')
    return { message: res.message, device: res.data }
}
