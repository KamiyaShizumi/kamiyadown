import type { TaskStatus } from '../work/type'
import type { SyncState } from './reconcile'
import { formatBytes, formatSpeed, isDownloadPhase } from './transfer'

export type OverviewHealthKind =
    | 'active'
    | 'stalled_zero'
    | 'processing'
    | 'waiting'
    | 'held_only'
    | 'attention'
    | 'ready'
    | 'idle'
    | 'stale'

export type OverviewTaskInput = {
    id: number
    status: TaskStatus
    phase: string
    speed: number
    received: number
    total: number
    known: boolean
    deliveryMode?: string
    stageStatus?: string
    queueHeld?: boolean
    audioTrackState?: string
    videoTrackState?: string
}

export type TransferOverview = {
    isStale: boolean
    syncState: SyncState
    loadedCount: number
    hasMore: boolean
    counts: {
        downloading: number
        waiting: number
        held: number
        processing: number
        readyToSave: number
        failed: number
    }
    sourceSpeedBps: number
    sourceSpeedText: string
    knownRemainingBytes: number
    knownRemainingTasks: number
    unknownRemainingTasks: number
    remainingText: string
    remainingScopeHint: string
    healthKind: OverviewHealthKind
    healthBadge: string
    healthDetail: string
    scopeText: string
}

export function computeTransferOverview(
    tasks: OverviewTaskInput[],
    opts: { syncState: SyncState; hasMore: boolean; isLAN: boolean },
): TransferOverview {
    const isStale =
        opts.syncState === 'offline' ||
        opts.syncState === 'stale' ||
        opts.syncState === 'syncing' ||
        opts.syncState === 'unauthorized'

    let downloading = 0
    let waiting = 0
    let held = 0
    let processing = 0
    let readyToSave = 0
    let failed = 0

    let sourceSpeedBps = 0
    let knownRemainingBytes = 0
    let knownRemainingTasks = 0
    let unknownRemainingTasks = 0
    let hasUnstartedTrack = false

    for (const t of tasks) {
        const isTerminal = t.status === 'done' || t.status === 'error' || t.status === 'canceled'
        const isDownloading = t.status === 'running' && isDownloadPhase(t.phase)
        const isProcessing =
            (t.status === 'running' && (t.phase === 'waiting_merge' || t.phase === 'merging')) ||
            (!isTerminal &&
                t.deliveryMode === 'direct' &&
                (t.stageStatus === 'awaiting_claim' || t.stageStatus === 'streaming'))
        const isHeld = t.status === 'waiting' && Boolean(t.queueHeld) && t.deliveryMode !== 'direct'
        const isWaiting = t.status === 'waiting' && !t.queueHeld && t.deliveryMode !== 'direct'

        if (isDownloading) {
            downloading++
            if (!isStale) {
                const spd = Number.isFinite(t.speed) ? Math.max(0, t.speed) : 0
                sourceSpeedBps += spd
                if (t.known && Number.isFinite(t.total) && t.total > 0) {
                    knownRemainingTasks++
                    const received = Number.isFinite(t.received) ? Math.max(0, t.received) : 0
                    knownRemainingBytes += Math.max(0, t.total - received)
                } else {
                    unknownRemainingTasks++
                }
                if (t.audioTrackState === 'waiting' || t.videoTrackState === 'waiting') {
                    hasUnstartedTrack = true
                }
            }
        } else if (isProcessing) {
            processing++
        } else if (isHeld) {
            held++
        } else if (isWaiting) {
            waiting++
        } else if (t.status === 'done' && t.deliveryMode === 'staged' && t.stageStatus === 'ready') {
            readyToSave++
        } else if (t.status === 'error') {
            failed++
        }
    }

    const sourceSpeedText = isStale ? '—（旧快照）' : formatSpeed(sourceSpeedBps)

    let remainingText: string
    if (isStale) {
        remainingText = '旧快照（未同步）'
    } else if (downloading === 0) {
        remainingText = '—'
    } else if (knownRemainingTasks > 0 && unknownRemainingTasks > 0) {
        remainingText = `至少 ${formatBytes(knownRemainingBytes)} + ${unknownRemainingTasks} 项未知`
    } else if (knownRemainingTasks === 0 && unknownRemainingTasks > 0) {
        remainingText = `体积未知（${unknownRemainingTasks} 项）`
    } else {
        remainingText = formatBytes(knownRemainingBytes)
    }

    let remainingScopeHint: string
    if (isStale) {
        remainingScopeHint = '恢复同步后再更新源站拉取估算'
    } else if (downloading === 0) {
        remainingScopeHint = '当前无活跃源站拉取'
    } else if (hasUnstartedTrack || waiting > 0 || held > 0) {
        remainingScopeHint = '仅统计当前拉取轨道，不含未开始轨道、排队项与合并耗时'
    } else {
        remainingScopeHint = '仅统计当前源站拉取轨道，非整队完成时间'
    }

    let healthKind: OverviewHealthKind
    let healthBadge: string
    let healthDetail: string
    if (isStale) {
        healthKind = 'stale'
        healthBadge = opts.syncState === 'syncing' ? '旧快照 · 同步中' : '旧快照 · 未同步'
        healthDetail = '离线或未完成对账，以下数量为上次同步快照，非实时状态。'
    } else if (downloading > 0 && sourceSpeedBps > 0) {
        healthKind = 'active'
        healthBadge = '队列推进中'
        healthDetail = `正在从源站拉取 ${downloading} 项${waiting > 0 ? `，另有 ${waiting} 项排队` : ''}${held > 0 ? `、${held} 项已暂缓` : ''}。`
    } else if (downloading > 0 && sourceSpeedBps === 0) {
        healthKind = 'stalled_zero'
        healthBadge = '拉取暂未见速率'
        healthDetail = `${downloading} 项处于拉取阶段但源站速率为 0，可能刚启动、等待响应或短暂卡顿。`
    } else if (processing > 0) {
        healthKind = 'processing'
        healthBadge = '处理/交付中'
        healthDetail = `${processing} 项正在封装或等待直传交付。`
    } else if (waiting > 0) {
        healthKind = 'waiting'
        healthBadge = '等待调度'
        healthDetail = `${waiting} 项正在排队等待主机空槽。`
    } else if (held > 0) {
        healthKind = 'held_only'
        healthBadge = '队列已暂缓'
        healthDetail = `剩余 ${held} 项均已暂缓排队，不会自动启动；点击「恢复排队」才会继续。`
    } else if (failed > 0) {
        healthKind = 'attention'
        healthBadge = '需关注失败项'
        healthDetail = `当前无活跃传输，有 ${failed} 项失败待处理。`
    } else if (readyToSave > 0) {
        healthKind = 'ready'
        healthBadge = '可保存'
        healthDetail = `暂无活跃传输，${readyToSave} 项主机暂存已就绪，可保存到本设备。`
    } else {
        healthKind = 'idle'
        healthBadge = '队列空闲'
        healthDetail = '当前会话没有进行中的下载或排队任务。'
    }

    const scopeText = opts.isLAN
        ? `仅统计本设备当前会话已加载 ${tasks.length} 项${opts.hasMore ? '（未含未加载历史页）' : ''}`
        : `已加载 ${tasks.length} 项${opts.hasMore ? '（仅统计已加载页）' : ''}`

    return {
        isStale,
        syncState: opts.syncState,
        loadedCount: tasks.length,
        hasMore: opts.hasMore,
        counts: { downloading, waiting, held, processing, readyToSave, failed },
        sourceSpeedBps,
        sourceSpeedText,
        knownRemainingBytes,
        knownRemainingTasks,
        unknownRemainingTasks,
        remainingText,
        remainingScopeHint,
        healthKind,
        healthBadge,
        healthDetail,
        scopeText,
    }
}
