import type { TaskStatus } from '../work/type'

export type SyncState = 'idle' | 'synced' | 'stale' | 'syncing' | 'offline' | 'unauthorized'

export type TaskSyncSnapshot = {
    id: number
    title: string
    status: TaskStatus
    stageStatus: string
    deliveryMode: string
    errorMessage: string
}

export type TaskChangeKind = 'completed' | 'failed' | 'expired' | 'cleaned' | 'interrupted' | 'canceled' | 'added'

export type TaskChangeItem = {
    id: number
    title: string
    kind: TaskChangeKind
    label: string
    nextAction: string
}

export type ReconcileSummary = {
    syncedAt: number
    changes: TaskChangeItem[]
    headline: string
}

export function captureTaskSnapshots(tasks: readonly TaskSyncSnapshot[]): Map<number, TaskSyncSnapshot> {
    const map = new Map<number, TaskSyncSnapshot>()
    for (const t of tasks) {
        map.set(t.id, {
            id: t.id,
            title: t.title,
            status: t.status,
            stageStatus: t.stageStatus || '',
            deliveryMode: t.deliveryMode || '',
            errorMessage: t.errorMessage || '',
        })
    }
    return map
}

export function diffTaskSnapshots(
    before: ReadonlyMap<number, TaskSyncSnapshot>,
    after: readonly TaskSyncSnapshot[],
): TaskChangeItem[] {
    if (before.size === 0) return []
    const changes: TaskChangeItem[] = []
    for (const curr of after) {
        const prev = before.get(curr.id)
        if (!prev) {
            changes.push({
                id: curr.id,
                title: curr.title,
                kind: 'added',
                label: '新增任务',
                nextAction: '查看当前进度',
            })
            continue
        }
        const isStaged = curr.deliveryMode === 'staged'
        const prevActive = prev.status === 'waiting' || prev.status === 'running'
        const becameCompleted = (prevActive && curr.status === 'done') ||
            (isStaged && prev.stageStatus !== 'ready' && curr.stageStatus === 'ready' && curr.status === 'done')
        if (becameCompleted) {
            changes.push({
                id: curr.id,
                title: curr.title,
                kind: 'completed',
                label: isStaged ? '已完成 · 可保存' : '已完成',
                nextAction: isStaged ? '可直接保存到当前设备' : '可播放或查看',
            })
            continue
        }
        if (prev.status !== 'error' && curr.status === 'error') {
            changes.push({
                id: curr.id,
                title: curr.title,
                kind: 'failed',
                label: '失败',
                nextAction: '查看原因并重试',
            })
            continue
        }
        if (prev.stageStatus !== 'expired' && curr.stageStatus === 'expired') {
            changes.push({
                id: curr.id,
                title: curr.title,
                kind: 'expired',
                label: '暂存已过期',
                nextAction: '需重新解析下载',
            })
            continue
        }
        if (prev.stageStatus !== 'cleaned' && curr.stageStatus === 'cleaned') {
            changes.push({
                id: curr.id,
                title: curr.title,
                kind: 'cleaned',
                label: '暂存已清理',
                nextAction: '需重新解析下载',
            })
            continue
        }
        if (prev.stageStatus !== 'interrupted' && curr.stageStatus === 'interrupted') {
            changes.push({
                id: curr.id,
                title: curr.title,
                kind: 'interrupted',
                label: '直传中断',
                nextAction: '可改选暂存或重试',
            })
            continue
        }
        if (prevActive && curr.status === 'canceled') {
            changes.push({
                id: curr.id,
                title: curr.title,
                kind: 'canceled',
                label: '已取消',
                nextAction: '可重新下载',
            })
        }
    }
    return changes
}

export function formatReconcileHeadline(changes: readonly TaskChangeItem[]): string {
    if (!changes.length) return ''
    const counts: Record<TaskChangeKind, number> = {
        completed: 0,
        failed: 0,
        expired: 0,
        cleaned: 0,
        interrupted: 0,
        canceled: 0,
        added: 0,
    }
    for (const item of changes) {
        counts[item.kind]++
    }
    const parts: string[] = []
    if (counts.completed) parts.push(`${counts.completed} 项已完成`)
    if (counts.failed) parts.push(`${counts.failed} 项失败`)
    if (counts.expired) parts.push(`${counts.expired} 项已过期`)
    if (counts.cleaned) parts.push(`${counts.cleaned} 项已清理`)
    if (counts.interrupted) parts.push(`${counts.interrupted} 项中断`)
    if (counts.canceled) parts.push(`${counts.canceled} 项已取消`)
    if (counts.added) parts.push(`${counts.added} 项新增`)
    return `离开期间有 ${changes.length} 项任务变化：${parts.join('、')}`
}

export function formatSyncClock(ts: number): string {
    if (!Number.isFinite(ts) || ts <= 0) return ''
    const d = new Date(ts)
    const pad = (n: number) => String(n).padStart(2, '0')
    return `${pad(d.getHours())}:${pad(d.getMinutes())}:${pad(d.getSeconds())}`
}

/**
 * Coalesces bursts of foreground/network resume events (online, visibilitychange, pageshow, focus)
 * into a single non-overlapping reconciliation run.
 */
export class ResumeCoalescer {
    private timer: ReturnType<typeof setTimeout> | undefined
    private inFlight = false
    private pendingManual = false

    constructor(
        private readonly runner: () => Promise<void>,
        private readonly windowMs = 180,
    ) {}

    schedule(options?: { immediate?: boolean }) {
        const immediate = Boolean(options?.immediate)
        if (this.inFlight) {
            if (immediate) this.pendingManual = true
            return
        }
        if (immediate) {
            if (this.timer) {
                clearTimeout(this.timer)
                this.timer = undefined
            }
            void this.run()
            return
        }
        if (this.timer) {
            // Keep the existing scheduled window so a rapid burst collapses into one execution.
            return
        }
        this.timer = setTimeout(() => {
            this.timer = undefined
            void this.run()
        }, this.windowMs)
    }

    private async run() {
        if (this.inFlight) return
        this.inFlight = true
        try {
            await this.runner()
        } finally {
            this.inFlight = false
            if (this.pendingManual) {
                this.pendingManual = false
                void this.run()
            }
        }
    }

    dispose() {
        if (this.timer) {
            clearTimeout(this.timer)
            this.timer = undefined
        }
        this.pendingManual = false
    }
}
