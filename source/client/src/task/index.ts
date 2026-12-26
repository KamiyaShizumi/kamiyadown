// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van, { State } from 'vanjs-core'
import PQueue from 'p-queue'
import { Route, goto, now } from '../router'
import { checkLogin, GLOBAL_HAS_LOGIN } from '../mixin'
import { ActiveTask, cancelTask, DanmakuSnapshot, deleteTask, getActiveTask, getTaskList, holdTask, isUnauthorizedError, MergeSnapshot, prioritizeTask, resumeTask, showFile, TrackSnapshot } from './data'
import { checkDirectModeEligibility, cleanLANStage, createLANClaim, getLANStatus, LANClaim, LANDiscoveredDevice, listLANClaims, listLANDevices, revokeLANClaim, sendLANHandoff } from '../lan/data'
import { createTaskRecovery, getTaskRecoveryStatuses, isLANMode, markHostReachable, markHostUnreachable, recoverTaskByCode, registerHostReconnectListener, revokeTaskRecovery, TaskRecoveryStatus, WORKBENCH_CTX } from '../lan/workbench'
import {
    captureTaskSnapshots,
    diffTaskSnapshots,
    formatReconcileHeadline,
    formatSyncClock,
    ReconcileSummary,
    ResumeCoalescer,
    SyncState,
    TaskSyncSnapshot,
} from './reconcile'
import { createTask, getPlayInfo } from '../work/data'
import { TaskInDB, TaskInitData, TaskStatus } from '../work/type'
import { LoadingBox, PageHeading, EmptyState, DestinationLine, confirmAction, notify } from '../view'
import { GLOBAL_ACTIVE_TASK_COUNT } from '../header'
import { destinationText, normalizeDeliveryMode } from '../destination'
import { PlayerModalComp } from './playerModal'
import { Icon } from '../icons'
import {
    computeTransferOverview,
    TransferOverview,
} from './overview'
import {
    CreateTaskResponseData,
    formatRetryTargetStatus,
    parseSingleRetryReceipt,
    resolveTrackedRetryChild,
    SingleRetryReceipt,
} from './retryReceipt'
import {
    buildRetryTaskInit,
    formatRetrySummary,
    planFailedTaskRetries,
    RetryReport,
    RetrySkippedDuplicateItem,
    RetryUnretryableItem,
    validateRetrySource,
} from './retry'
import {
    formatBitrate,
    formatBytes,
    formatDuration,
    formatSpeed,
    isDownloadPhase,
    phaseLabels,
    trackStateLabels,
    transferPhase,
} from './transfer'
import { resolveDirectThrottleView } from './directThrottle'

type ViewTask = Omit<TaskInDB, 'activeConnections' | 'configuredConnections' | 'effectiveConnections' | 'throttleReason' | 'cooldownUntil' | 'directDualTrackAbort'> & {
    state: State<TaskStatus>
    progress: State<number>
    step: State<string>
    busy: State<boolean>
    phase: State<string>
    speed: State<number>
    received: State<number>
    total: State<number>
    known: State<boolean>
    expanded: State<boolean>
    audioTrack: State<TrackSnapshot | null>
    videoTrack: State<TrackSnapshot | null>
    mergeStage: State<MergeSnapshot | null>
    danmakuTrack: State<DanmakuSnapshot | null>
    hasDanmaku: State<boolean>
    avgSpeed: State<number>
    etaSeconds: State<number>
    elapsedSeconds: State<number>
    activeConnections: State<number>
    configuredConnections: State<number>
    effectiveConnections: State<number>
    throttleReason: State<string>
    cooldownUntil: State<string>
    directDualTrackAbort: State<boolean>
    errorText: State<string>
    streamSummary: State<string>
    stageStatusState: State<string>
    stageBytesState: State<number>
    stageSpaceStatusState: State<string>
    stageSizeBasisState: State<string>
    queuePositionState: State<number>
    queuePriorityState: State<number>
    queueHeldState: State<boolean>
    prioritizing: State<boolean>
    holdBusy: State<boolean>
    retryChildIdState: State<number>
    retryChildStatusState: State<string>
    retryChildStageStatusState: State<string>
    retryReceipt: State<SingleRetryReceipt | null>
    retryJumpNotice: State<string>
    retryJumpFilteredOut: State<boolean>
}

type Filter = 'all' | 'active' | 'done' | 'error' | 'canceled'
const { a, button, div, img, input, li, p, span, ul } = van.tags
const PAGE_SIZE = 60

export class TaskRoute {
    element: HTMLElement
    player = new PlayerModalComp()
    loading = van.state(false)
    moreBusy = van.state(false)
    hasMore = van.state(false)
    retryingFailed = van.state(false)
    retriedSourceIds = new Set<number>()
    retryReport = van.state<RetryReport | null>(null)
    retryControllers: AbortController[] = []
    tasks = van.state<ViewTask[]>([])
    taskMap = new Map<number, ViewTask>()
    filter = van.state<Filter>('all')
    query = van.state('')
    error = van.state('')
    pollError = van.state('')
    syncState = van.state<SyncState>('idle')
    syncMessage = van.state('')
    lastSyncedAt = van.state(0)
    reconcileSummary = van.state<ReconcileSummary | null>(null)
    highlightedTaskId = van.state<number | null>(null)
    private awaySnapshot: Map<number, TaskSyncSnapshot> | null = null
    private resumeCoalescer = new ResumeCoalescer(() => this.reconcileInPlace(), 180)
    private highlightTimer?: ReturnType<typeof setTimeout>
    private cooldownTimer?: ReturnType<typeof setInterval>
    clockNow = van.state(Date.now())
    totalSpeed = van.state(0)
    downloadCount = van.state(0)
    pollInFlight?: number
    page = 0
    generation = 0
    timer?: ReturnType<typeof setTimeout>
    lanRunning = van.state(false)
    lanClaims = van.state<Record<number, LANClaim[]>>({})
    lanDevices = van.state<LANDiscoveredDevice[]>([])
    handoffFeedback = van.state<Record<number, string>>({})
    openClaimTaskId = van.state<number | null>(null)
    lanActionBusy = van.state(false)
    savingTaskIds = van.state<Record<number, boolean>>({})
    recoveryStatuses = van.state<Record<number, TaskRecoveryStatus>>({})
    issuedRecoveryCodes = van.state<Record<number, string>>({})
    recoverInput = van.state('')
    recoverBusy = van.state(false)
    recoverMessage = van.state('')
    recoverError = van.state('')
    private lastClaimPollAt = 0
    failedCount = van.derive(() => this.tasks.val.filter(t => t.state.val === 'error').length)
    overview = van.derive<TransferOverview>(() => computeTransferOverview(
        this.tasks.val.map(t => ({
            id: t.id,
            status: t.state.val,
            phase: t.phase.val,
            speed: t.speed.val,
            received: t.received.val,
            total: t.total.val,
            known: t.known.val,
            deliveryMode: t.deliveryMode,
            stageStatus: t.stageStatusState.val,
            queueHeld: t.queueHeldState.val,
            audioTrackState: t.audioTrack.val?.state,
            videoTrackState: t.videoTrack.val?.state,
        })),
        {
            syncState: this.syncState.val,
            hasMore: this.hasMore.val,
            isLAN: isLANMode(),
        },
    ))
    filtered = van.derive(() => this.tasks.val.filter(task => {
        const matchesStatus = this.filter.val === 'all' || (this.filter.val === 'active' ? ['waiting', 'running'].includes(task.state.val) : task.state.val === this.filter.val)
        return matchesStatus && (task.title + ' ' + task.owner).toLocaleLowerCase().includes(this.query.val.toLocaleLowerCase().trim())
    }))
    visibleTasks = van.derive(() => new Set(this.filtered.val))

    constructor() {
        window.addEventListener('hashchange', () => {
            if (!this.active()) {
                clearTimeout(this.timer)
                this.resumeCoalescer.dispose()
                this.generation++
                this.issuedRecoveryCodes.val = {}
                for (const c of this.retryControllers) c.abort()
                this.retryControllers = []
            }
        })
        const markAway = (reason: 'hidden' | 'offline') => {
            clearTimeout(this.timer)
            if (!this.active() || this.loading.val) return
            if (this.tasks.val.length > 0 && !this.awaySnapshot) {
                this.awaySnapshot = this.captureCurrentSnapshots()
            }
            if (reason === 'offline') {
                this.syncState.val = 'offline'
                this.syncMessage.val = '当前设备已断开网络，列表暂显示旧快照（未同步）。'
            } else if (this.syncState.val !== 'offline' && this.syncState.val !== 'unauthorized') {
                this.syncState.val = 'stale'
                this.syncMessage.val = '切回前台后将自动核对主机状态，当前为旧快照。'
            }
        }
        const scheduleResume = (fromOnlineEvent = false) => {
            if (!this.active() || this.loading.val) return
            if (this.syncState.val === 'unauthorized' && !fromOnlineEvent) return
            if (fromOnlineEvent) {
                // Never treat browser 'online' as host reachable; keep honest syncing/stale wording.
                if (this.syncState.val !== 'syncing') {
                    this.syncState.val = 'syncing'
                    this.syncMessage.val = '网络已恢复，正在向主机核对最新状态（当前暂显示旧快照）…'
                }
            } else if (this.awaySnapshot || this.syncState.val !== 'synced') {
                if (this.syncState.val !== 'syncing') {
                    this.syncState.val = 'syncing'
                    this.syncMessage.val = '正在与主机重新同步，当前暂显示旧快照…'
                }
            } else {
                // Already synced and no away snapshot recorded — stay calm.
                return
            }
            this.resumeCoalescer.schedule()
        }
        document.addEventListener('visibilitychange', () => {
            if (document.hidden) {
                markAway('hidden')
            } else {
                scheduleResume(false)
            }
        })
        window.addEventListener('offline', () => markAway('offline'))
        window.addEventListener('online', () => scheduleResume(true))
        window.addEventListener('pageshow', () => {
            if (!document.hidden) scheduleResume(false)
        })
        window.addEventListener('focus', () => {
            if (!document.hidden) scheduleResume(false)
        })
        registerHostReconnectListener(() => {
            if (this.active() && !this.loading.val) this.triggerManualReconnect()
        })
        van.derive(() => {
            GLOBAL_ACTIVE_TASK_COUNT.val = this.tasks.val.filter(t => t.state.val === 'waiting' || t.state.val === 'running').length
        })
        this.element = Route({
            rule: 'task',
            Loader: () => div(
                div({ class: 'task-heading-row' },
                    PageHeading('任务队列', '查看文件去向、实时传输进度与重试状态，或展开详情管理已保存的内容。'),
                    div({ class: 'task-heading-actions' },
                        button({
                            class: 'btn btn-secondary retry-failed-btn',
                            type: 'button',
                            'aria-label': '仅重试失败项',
                            disabled: () => this.retryingFailed.val || this.failedCount.val === 0,
                            title: () => this.failedCount.val === 0 ? '当前没有失败任务' : `重试失败项（当前 ${this.failedCount.val} 项失败）`,
                            onclick: () => this.retryFailedTasks(),
                        }, Icon('refresh'), span(() => this.retryingFailed.val ? '正在重试…' : '仅重试失败项')),
                        a({ class: 'btn btn-primary new-download', href: '#/work', 'aria-label': '新建下载' }, Icon('plus'), span('新建下载')),
                    ),
                ),
                this.Toolbar(),
                this.SyncStatusBar(),
                this.ReconcileSummaryBanner(),
                this.LANRecoveryBar(),
                this.RetryReportBanner(),
                div({ class: 'task-error', role: 'alert', hidden: () => !this.error.val && !this.pollError.val },
                    p(() => this.error.val || this.pollError.val), button({ class: 'btn btn-secondary', onclick: () => this.load() }, '重试'),
                ),
                () => this.loading.val ? LoadingBox() : div(
                    this.TransferOverviewCard(),
                    this.TaskList(),
                    () => this.filtered.val.length ? '' : div(this.tasks.val.length
                        ? EmptyState('download', '没有匹配的下载', '试试其他状态，或更换搜索词。')
                        : div(EmptyState('download', '还没有下载任务', '解析视频并选择画质后，下载任务会显示在这里。'),
                            div({ class: 'empty-action' }, a({ class: 'btn btn-primary', href: '#/work' }, '去解析视频')),
                        )),
                    div({ class: 'load-more', hidden: () => !this.hasMore.val },
                        button({ class: 'btn btn-secondary', disabled: this.moreBusy, onclick: () => this.loadMore() }, () => this.moreBusy.val ? '正在加载…' : '加载更多记录'),
                    ),
                ),
            ),
            async onFirst() { await checkLogin() },
            onLoad: () => { if (!GLOBAL_HAS_LOGIN.val) return goto('login'); this.load() },
        })
    }

    active() { return now.val.split('/')[0] === 'task' }

    make(task: TaskInDB): ViewTask {
        return {
            ...task,
            state: van.state(task.status),
            progress: van.state(0),
            step: van.state('正在准备下载'),
            busy: van.state(false),
            phase: van.state(''),
            speed: van.state(0),
            received: van.state(0),
            total: van.state(0),
            known: van.state(true),
            expanded: van.state(false),
            audioTrack: van.state<TrackSnapshot | null>(null),
            videoTrack: van.state<TrackSnapshot | null>(null),
            mergeStage: van.state<MergeSnapshot | null>(null),
            danmakuTrack: van.state<DanmakuSnapshot | null>(task.includeDanmaku && task.danmakuStatus ? {
                state: task.danmakuStatus === 'empty' ? 'empty' : task.danmakuStatus.startsWith('error:') ? 'error' : 'done',
                progress: 1,
                doneSegs: 0,
                totalSegs: 0,
                totalCount: task.danmakuCount || 0,
                advancedCount: 0,
                mode: task.danmakuStatus === 'embedded' || task.danmakuStatus === 'sidecar' ? task.danmakuStatus : undefined,
                message: task.danmakuStatus === 'empty'
                    ? '该视频暂无弹幕'
                    : task.danmakuStatus.startsWith('error:')
                        ? task.danmakuStatus.slice(6)
                        : task.danmakuCount
                            ? `共 ${task.danmakuCount} 条 (${task.danmakuStatus === 'embedded' ? 'MKV 内嵌 danmaku 轨' : 'MP4 外挂 .ass'})`
                            : undefined,
            } : null),
            hasDanmaku: van.state(Boolean(task.includeDanmaku && (task.danmakuStatus === 'embedded' || task.danmakuStatus === 'sidecar' || (task.danmakuCount ?? 0) > 0))),
            avgSpeed: van.state(0),
            etaSeconds: van.state(0),
            elapsedSeconds: van.state(0),
            activeConnections: van.state(task.status === 'running' ? Math.max(0, task.activeConnections || 0) : 0),
            configuredConnections: van.state(Math.max(0, task.configuredConnections || 0)),
            effectiveConnections: van.state(Math.max(0, task.effectiveConnections || 0)),
            throttleReason: van.state(task.throttleReason || ''),
            cooldownUntil: van.state(task.cooldownUntil || ''),
            directDualTrackAbort: van.state(Boolean(task.directDualTrackAbort)),
            errorText: van.state(task.errorMessage || ''),
            streamSummary: van.state(task.streamInfo || ''),
            stageStatusState: van.state(task.stageStatus || ''),
            stageBytesState: van.state(task.stageBytes || 0),
            stageSpaceStatusState: van.state(task.stageSpaceStatus || ''),
            stageSizeBasisState: van.state(task.stageSizeBasis || ''),
            queuePositionState: van.state(task.queuePosition || 0),
            queuePriorityState: van.state(task.queuePriority || 0),
            queueHeldState: van.state(task.status === 'waiting' && Boolean(task.queueHeld)),
            prioritizing: van.state(false),
            holdBusy: van.state(false),
            retryChildIdState: van.state(task.retryChildId || 0),
            retryChildStatusState: van.state(task.retryChildStatus || ''),
            retryChildStageStatusState: van.state(task.retryChildStageStatus || ''),
            retryReceipt: van.state<SingleRetryReceipt | null>(null),
            retryJumpNotice: van.state(''),
            retryJumpFilteredOut: van.state(false),
        }
    }

    private formatCooldown(untilIso: string, nowMs: number): string {
        if (!untilIso) return ''
        const untilMs = Date.parse(untilIso)
        if (!Number.isFinite(untilMs) || untilMs <= nowMs) return ''
        const remainSec = Math.max(1, Math.ceil((untilMs - nowMs) / 1000))
        const untilDate = new Date(untilMs)
        const hh = String(untilDate.getHours()).padStart(2, '0')
        const mm = String(untilDate.getMinutes()).padStart(2, '0')
        const ss = String(untilDate.getSeconds()).padStart(2, '0')
        return `冷却等待 ${remainSec}s（至 ${hh}:${mm}:${ss}）`
    }

    private needsCooldownTick(t: ViewTask, nowMs: number): boolean {
        if (!t.cooldownUntil.val) return false
        const isActive = t.state.val === 'running'
        const isDirectInterrupted = t.deliveryMode === 'direct' && (t.state.val === 'error' || t.stageStatusState.val === 'interrupted')
        if (!isActive && !isDirectInterrupted) return false
        const ms = Date.parse(t.cooldownUntil.val)
        return Number.isFinite(ms) && ms > nowMs
    }

    private ensureCooldownClock() {
        const now = Date.now()
        const hasActiveCooldown = this.tasks.val.some(t => this.needsCooldownTick(t, now))
        if (hasActiveCooldown && !this.cooldownTimer) {
            this.clockNow.val = now
            this.cooldownTimer = setInterval(() => {
                const tick = Date.now()
                this.clockNow.val = tick
                const stillWaiting = this.tasks.val.some(t => this.needsCooldownTick(t, tick))
                if (!stillWaiting && this.cooldownTimer) {
                    clearInterval(this.cooldownTimer)
                    this.cooldownTimer = undefined
                }
            }, 1000)
        } else if (!hasActiveCooldown && this.cooldownTimer) {
            clearInterval(this.cooldownTimer)
            this.cooldownTimer = undefined
        }
    }

    private syncTaskMap(list: ViewTask[]) {
        this.taskMap.clear()
        for (const t of list) this.taskMap.set(t.id, t)
    }

    private captureCurrentSnapshots(): Map<number, TaskSyncSnapshot> {
        return captureTaskSnapshots(this.tasks.val.map(t => ({
            id: t.id,
            title: t.title,
            status: t.state.val,
            stageStatus: t.stageStatusState.val || '',
            deliveryMode: t.deliveryMode || '',
            errorMessage: t.errorText.val || '',
        })))
    }

    private applyActiveSnapshotToTask(task: ViewTask, item: ActiveTask, preferDBStageState = false) {
        const phase = transferPhase(item)
        const downloading = item.status === 'running' && isDownloadPhase(phase)
        const rawSpeed = item.downloadSpeed ?? 0
        const speed = downloading && Number.isFinite(rawSpeed) ? Math.max(0, rawSpeed) : 0
        if (task.state.val !== item.status) task.state.val = item.status
        if (task.phase.val !== phase) task.phase.val = phase
        if (task.speed.val !== speed) task.speed.val = speed
        const received = Math.max(0, item.downloadedBytes ?? 0)
        if (task.received.val !== received) task.received.val = received
        const total = Math.max(0, item.totalBytes ?? 0)
        if (task.total.val !== total) task.total.val = total
        const known = item.progressKnown ?? true
        if (task.known.val !== known) task.known.val = known
        const rawProgress = phase === 'audio' ? item.audioProgress : phase === 'video' ? item.videoProgress : phase === 'merging' ? item.mergeProgress : 0
        const pct = Math.max(0, Math.min(100, Number.isFinite(rawProgress) ? rawProgress * 100 : 0))
        if (task.progress.val !== pct) task.progress.val = pct
        const nextStep = phaseLabels[phase] || '正在准备下载'
        if (task.step.val !== nextStep) task.step.val = nextStep
        task.audioTrack.val = item.audioTrack || null
        task.videoTrack.val = item.videoTrack || null
        task.mergeStage.val = item.mergeStage || null
        if (item.danmakuTrack) {
            task.danmakuTrack.val = item.danmakuTrack
            task.hasDanmaku.val = item.danmakuTrack.state === 'done' && item.danmakuTrack.totalCount > 0
        }
        task.avgSpeed.val = Math.max(0, item.avgSpeed ?? 0)
        task.etaSeconds.val = Math.max(0, item.etaSeconds ?? 0)
        task.elapsedSeconds.val = Math.max(0, item.elapsedSeconds ?? 0)
        task.activeConnections.val = Math.max(0, item.activeConnections ?? 0)
        if (typeof item.configuredConnections === 'number' && item.configuredConnections > 0) {
            task.configuredConnections.val = item.configuredConnections
        }
        if (typeof item.effectiveConnections === 'number' && item.effectiveConnections > 0) {
            task.effectiveConnections.val = item.effectiveConnections
        } else if (task.configuredConnections.val > 0 && !item.throttleReason) {
            task.effectiveConnections.val = task.configuredConnections.val
        }
        task.throttleReason.val = item.throttleReason || ''
        task.cooldownUntil.val = item.cooldownUntil || ''
        this.ensureCooldownClock()
        if (item.errorMessage && (!preferDBStageState || item.status === 'waiting' || item.status === 'running')) {
            task.errorText.val = item.errorMessage
        }
        if (item.streamInfo) task.streamSummary.val = item.streamInfo
        // DB stage state is authoritative for terminal tasks (e.g. cleaned/expired while offline).
        const keepDBStage = (preferDBStageState && !['waiting', 'running'].includes(item.status)) ||
            (!['waiting', 'running'].includes(item.status) && ['cleaned', 'expired'].includes(task.stageStatusState.val))
        if (!keepDBStage) {
            if (item.stageStatus) task.stageStatusState.val = item.stageStatus
            if (typeof item.stageBytes === 'number') task.stageBytesState.val = item.stageBytes
            if (item.stageSpaceStatus) task.stageSpaceStatusState.val = item.stageSpaceStatus
            if (item.stageSizeBasis) task.stageSizeBasisState.val = item.stageSizeBasis
        }
        const nextPos = item.status === 'waiting' && typeof item.queuePosition === 'number' ? item.queuePosition : 0
        if (task.queuePositionState.val !== nextPos) task.queuePositionState.val = nextPos
        if (typeof item.queuePriority === 'number' && task.queuePriorityState.val !== item.queuePriority) {
            task.queuePriorityState.val = item.queuePriority
        }
        const nextHeld = item.status === 'waiting' && Boolean(item.queueHeld)
        if (task.queueHeldState.val !== nextHeld) task.queueHeldState.val = nextHeld
        return { speed, downloading }
    }

    private triggerManualReconnect() {
        if (!this.active() || this.loading.val) return
        if (!this.awaySnapshot && this.tasks.val.length > 0) {
            this.awaySnapshot = this.captureCurrentSnapshots()
        }
        this.syncState.val = 'syncing'
        this.syncMessage.val = '正在重新连接并核对主机状态（当前暂显示旧快照）…'
        this.resumeCoalescer.schedule({ immediate: true })
    }

    private async reconcileInPlace() {
        if (!this.active() || this.loading.val) return
        clearTimeout(this.timer)
        const version = this.generation
        const before = this.awaySnapshot ?? this.captureCurrentSnapshots()
        if (this.syncState.val !== 'syncing') {
            this.syncState.val = 'syncing'
            this.syncMessage.val = '正在与主机重新同步，当前暂显示旧快照…'
        }
        try {
            const fetchSize = Math.min(200, Math.max(PAGE_SIZE, (this.page + 1) * PAGE_SIZE))
            const [list, active, claims, recStatuses] = await Promise.all([
                getTaskList(0, fetchSize),
                getActiveTask(),
                listLANClaims(0),
                isLANMode() ? getTaskRecoveryStatuses() : Promise.resolve({} as Record<number, TaskRecoveryStatus>),
            ])
            if (version !== this.generation || !this.active()) return
            if (!list) {
                // Aborted by a newer request; keep state honest until the winner settles.
                return
            }

            let listMutated = false
            const updatedList: ViewTask[] = []
            const seenIds = new Set<number>()
            for (const item of list) {
                seenIds.add(item.id)
                const existing = this.taskMap.get(item.id)
                if (existing) {
                    if (existing.state.val !== item.status) existing.state.val = item.status
                    if (item.stageStatus !== undefined && existing.stageStatusState.val !== item.stageStatus) {
                        existing.stageStatusState.val = item.stageStatus
                    }
                    if (typeof item.stageBytes === 'number' && existing.stageBytesState.val !== item.stageBytes) {
                        existing.stageBytesState.val = item.stageBytes
                    }
                    if (item.stageSpaceStatus !== undefined && existing.stageSpaceStatusState.val !== item.stageSpaceStatus) {
                        existing.stageSpaceStatusState.val = item.stageSpaceStatus
                    }
                    if (item.stageSizeBasis !== undefined && existing.stageSizeBasisState.val !== item.stageSizeBasis) {
                        existing.stageSizeBasisState.val = item.stageSizeBasis
                    }
                    if (item.errorMessage !== undefined && existing.errorText.val !== item.errorMessage) {
                        existing.errorText.val = item.errorMessage
                    }
                    if (typeof item.configuredConnections === 'number' && item.configuredConnections > 0 && existing.configuredConnections.val !== item.configuredConnections) {
                        existing.configuredConnections.val = item.configuredConnections
                    }
                    if (typeof item.effectiveConnections === 'number' && item.effectiveConnections > 0 && existing.effectiveConnections.val !== item.effectiveConnections) {
                        existing.effectiveConnections.val = item.effectiveConnections
                    }
                    if (item.status !== 'running' && existing.activeConnections.val !== 0) {
                        existing.activeConnections.val = 0
                    }
                    if (item.throttleReason !== undefined && existing.throttleReason.val !== item.throttleReason) {
                        existing.throttleReason.val = item.throttleReason
                    }
                    if (item.cooldownUntil !== undefined && existing.cooldownUntil.val !== item.cooldownUntil) {
                        existing.cooldownUntil.val = item.cooldownUntil
                    }
                    const nextDirectAbort = Boolean(item.directDualTrackAbort)
                    if (nextDirectAbort && !existing.directDualTrackAbort.val) {
                        existing.directDualTrackAbort.val = true
                    }
                    if (item.streamInfo !== undefined && item.streamInfo !== '' && existing.streamSummary.val !== item.streamInfo) {
                        existing.streamSummary.val = item.streamInfo
                    }
                    const nextPos = item.status === 'waiting' && typeof item.queuePosition === 'number' ? item.queuePosition : 0
                    if (existing.queuePositionState.val !== nextPos) existing.queuePositionState.val = nextPos
                    if (typeof item.queuePriority === 'number' && existing.queuePriorityState.val !== item.queuePriority) {
                        existing.queuePriorityState.val = item.queuePriority
                    }
                    const nextHeld = item.status === 'waiting' && Boolean(item.queueHeld)
                    if (existing.queueHeldState.val !== nextHeld) existing.queueHeldState.val = nextHeld
                    const nextRetryChildId = item.retryChildId || 0
                    if (nextRetryChildId > 0 && existing.retryChildIdState.val !== nextRetryChildId) {
                        existing.retryChildIdState.val = nextRetryChildId
                    }
                    if (item.retryChildStatus !== undefined && existing.retryChildStatusState.val !== item.retryChildStatus) {
                        existing.retryChildStatusState.val = item.retryChildStatus
                    }
                    if (item.retryChildStageStatus !== undefined && existing.retryChildStageStatusState.val !== item.retryChildStageStatus) {
                        existing.retryChildStageStatusState.val = item.retryChildStageStatus
                    }
                    updatedList.push(existing)
                } else {
                    const created = this.make(item)
                    this.taskMap.set(item.id, created)
                    updatedList.push(created)
                    listMutated = true
                }
            }
            for (const existing of this.tasks.val) {
                if (!seenIds.has(existing.id)) {
                    this.taskMap.delete(existing.id)
                    listMutated = true
                }
            }
            if (listMutated || updatedList.length !== this.tasks.val.length) {
                this.tasks.val = updatedList
            }

            if (active) {
                let totalSpeed = 0
                let count = 0
                const additions: ViewTask[] = []
                for (const item of active) {
                    let task = this.taskMap.get(item.id)
                    if (!task && ['waiting', 'running'].includes(item.status)) {
                        task = this.make(item)
                        this.taskMap.set(item.id, task)
                        additions.push(task)
                    }
                    if (!task) continue
                    const { speed, downloading } = this.applyActiveSnapshotToTask(task, item, true)
                    totalSpeed += speed
                    if (downloading) count++
                }
                if (additions.length) {
                    this.tasks.val = additions.reverse().concat(this.tasks.val)
                }
                this.totalSpeed.val = totalSpeed
                this.downloadCount.val = count
            }

            this.syncClaims(claims)
            this.recoveryStatuses.val = recStatuses
            this.ensureCooldownClock()
            this.pollError.val = ''
            this.error.val = ''
            markHostReachable()

            const changes = diffTaskSnapshots(before, Array.from(this.captureCurrentSnapshots().values()))
            this.awaySnapshot = null
            const nowTs = Date.now()
            this.lastSyncedAt.val = nowTs
            this.syncState.val = 'synced'
            this.syncMessage.val = ''
            if (changes.length > 0) {
                this.reconcileSummary.val = {
                    syncedAt: nowTs,
                    changes,
                    headline: formatReconcileHeadline(changes),
                }
            }
            const busy = this.tasks.val.some(task => ['waiting', 'running'].includes(task.state.val))
            this.timer = setTimeout(() => this.poll(version), busy ? 1000 : 5000)
        } catch (err) {
            if (version !== this.generation || !this.active()) return
            this.totalSpeed.val = 0
            this.downloadCount.val = 0
            this.tasks.val.forEach(task => task.speed.val = 0)
            if (isUnauthorizedError(err)) {
                this.syncState.val = 'unauthorized'
                this.syncMessage.val = '当前局域网会话已过期（401），列表仅显示旧快照（未同步）。'
                return
            }
            const msg = navigator.onLine
                ? '设备已联网，但主机仍暂不可达；当前显示旧快照（未同步）。'
                : '当前设备已断开网络，列表显示旧快照（未同步）。'
            this.syncState.val = 'offline'
            this.syncMessage.val = msg
            markHostUnreachable(msg)
        }
    }

    private focusChangedTask(taskId: number) {
        const target = this.taskMap.get(taskId)
        if (!target) return
        if (!this.visibleTasks.val.has(target)) {
            this.filter.val = 'all'
            this.query.val = ''
        }
        this.highlightedTaskId.val = taskId
        clearTimeout(this.highlightTimer)
        this.highlightTimer = setTimeout(() => {
            if (this.highlightedTaskId.val === taskId) this.highlightedTaskId.val = null
        }, 4000)
        requestAnimationFrame(() => {
            const el = this.element.querySelector(`[data-task-id="${taskId}"]`) as HTMLElement | null
            if (!el) return
            const reduce = typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches
            el.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'center' })
            const actionBtn = el.querySelector('.lan-save-local-btn, .task-switch-direct-btn, .task-retry-one-btn, .task-title:not(:disabled), .task-expand-btn') as HTMLElement | null
            actionBtn?.focus({ preventScroll: true })
        })
    }

    TransferOverviewCard() {
        const { section, h2 } = van.tags
        return () => {
            const ov = this.overview.val
            return section({
                class: () => `transfer-overview is-${ov.healthKind}${ov.isStale ? ' is-stale' : ''}`,
                'aria-label': '当前设备传输概览',
                'data-health': ov.healthKind,
                'data-stale': ov.isStale ? 'true' : 'false',
            },
                div({ class: 'overview-head' },
                    div({ class: 'overview-title-group' },
                        h2({ class: 'overview-title' }, '当前设备传输概览'),
                        span({ class: `overview-health-pill is-${ov.healthKind}`, role: 'status' }, ov.healthBadge),
                    ),
                    this.syncState.val === 'synced' && this.lastSyncedAt.val > 0
                        ? span({ class: 'sync-fresh-pill', 'data-sync-state': 'synced' }, `已同步 ${formatSyncClock(this.lastSyncedAt.val)}`)
                        : ov.isStale
                            ? span({ class: 'sync-fresh-pill is-stale', 'data-sync-state': this.syncState.val }, '旧快照')
                            : '',
                ),
                p({ class: 'overview-health-detail' }, ov.healthDetail),
                div({ class: 'overview-counts' },
                    div({ class: 'overview-stat', 'data-overview-bucket': 'downloading' },
                        span({ class: 'overview-stat-label' }, '下载中'),
                        span({ class: 'overview-stat-value' }, String(ov.counts.downloading)),
                    ),
                    div({ class: 'overview-stat', 'data-overview-bucket': 'waiting' },
                        span({ class: 'overview-stat-label' }, '排队中'),
                        span({ class: 'overview-stat-value' }, String(ov.counts.waiting)),
                    ),
                    div({ class: 'overview-stat', 'data-overview-bucket': 'held' },
                        span({ class: 'overview-stat-label' }, '已暂缓'),
                        span({ class: 'overview-stat-value' }, String(ov.counts.held)),
                    ),
                    div({ class: 'overview-stat', 'data-overview-bucket': 'processing' },
                        span({ class: 'overview-stat-label' }, '处理/交付'),
                        span({ class: 'overview-stat-value' }, String(ov.counts.processing)),
                    ),
                ),
                (ov.counts.readyToSave > 0 || ov.counts.failed > 0)
                    ? div({ class: 'overview-secondary-chips' },
                        ov.counts.readyToSave > 0
                            ? span({ class: 'overview-chip is-ready', 'data-overview-bucket': 'readyToSave' }, `暂存可保存 ${ov.counts.readyToSave}`)
                            : '',
                        ov.counts.failed > 0
                            ? span({ class: 'overview-chip is-failed', 'data-overview-bucket': 'failed' }, `失败 ${ov.counts.failed}`)
                            : '',
                    )
                    : '',
                div({ class: 'overview-metrics' },
                    div({ class: 'overview-metric overview-metric-speed total-download-speed', 'aria-label': '源站拉取速率' },
                        div({ class: 'overview-metric-head' },
                            span({ class: 'overview-metric-label' }, Icon('download'), span('源站拉取速率')),
                            span({ class: 'speed-value' }, ov.sourceSpeedText),
                        ),
                        p({ class: 'overview-metric-hint' }, '主机向源站抓取速度，非局域网交付或网卡速率'),
                    ),
                    div({ class: 'overview-metric overview-metric-remaining', 'aria-label': '当前拉取轨道剩余' },
                        div({ class: 'overview-metric-head' },
                            span({ class: 'overview-metric-label' }, '当前拉取轨道剩余'),
                            span({ class: 'overview-remaining-value' }, ov.remainingText),
                        ),
                        p({ class: 'overview-metric-hint' }, ov.remainingScopeHint),
                    ),
                ),
                div({ class: 'overview-foot' },
                    p({ class: 'task-count', role: 'status' }, () => `${ov.scopeText} · 当前筛选显示 ${this.filtered.val.length} 项`),
                    button({
                        class: 'btn btn-link summary-expand-all',
                        type: 'button',
                        hidden: () => !this.filtered.val.length,
                        onclick: () => {
                            const anyCollapsed = this.filtered.val.some(t => !t.expanded.val)
                            this.filtered.val.forEach(t => t.expanded.val = anyCollapsed)
                        },
                    }, () => this.filtered.val.some(t => !t.expanded.val) ? '全部展开' : '全部收起'),
                ),
            )
        }
    }

    SyncStatusBar() {
        return () => {
            const st = this.syncState.val
            if (st === 'idle' || st === 'synced') return ''
            const labels: Record<string, string> = {
                stale: '旧快照 · 待核对',
                syncing: '正在重新同步…',
                offline: '主机暂不可达 · 旧快照未同步',
                unauthorized: '会话已过期（401）· 旧快照未同步',
            }
            return div({
                class: `sync-status-bar is-${st}`,
                'data-sync-state': st,
                role: st === 'unauthorized' || st === 'offline' ? 'alert' : 'status',
            },
                div({ class: 'sync-status-copy' },
                    span({ class: 'sync-status-badge' }, labels[st] || st),
                    this.syncMessage.val ? p({ class: 'sync-status-text' }, this.syncMessage.val) : '',
                ),
                div({ class: 'sync-status-actions' },
                    st === 'unauthorized' ? button({
                        class: 'btn btn-primary btn-sm sync-reauth-btn',
                        type: 'button',
                        onclick: () => {
                            WORKBENCH_CTX.val = { ...WORKBENCH_CTX.val, authorized: false }
                        },
                    }, '重新接入工作台') : '',
                    button({
                        class: st === 'unauthorized' ? 'btn btn-secondary btn-sm sync-reconnect-btn' : 'btn btn-primary btn-sm sync-reconnect-btn',
                        type: 'button',
                        disabled: st === 'syncing',
                        onclick: () => this.triggerManualReconnect(),
                    }, st === 'syncing' ? '同步中…' : '重新连接并同步'),
                ),
            )
        }
    }

    ReconcileSummaryBanner() {
        return () => {
            const summary = this.reconcileSummary.val
            if (!summary || !summary.changes.length) return ''
            return div({ class: 'reconcile-summary-banner', role: 'status', 'data-reconcile-count': String(summary.changes.length) },
                div({ class: 'reconcile-summary-head' },
                    p({ class: 'reconcile-summary-title' }, summary.headline),
                    button({
                        class: 'btn btn-link btn-sm reconcile-dismiss-btn',
                        type: 'button',
                        onclick: () => { this.reconcileSummary.val = null },
                    }, '知道了'),
                ),
                div({ class: 'reconcile-jump-list' },
                    summary.changes.map(item => button({
                        class: `reconcile-jump-btn is-${item.kind}`,
                        type: 'button',
                        'data-jump-task-id': String(item.id),
                        onclick: () => this.focusChangedTask(item.id),
                    },
                        span({ class: 'reconcile-jump-title' }, item.title),
                        span({ class: 'reconcile-jump-meta' }, `${item.label} · ${item.nextAction}`),
                    )),
                ),
            )
        }
    }

    async load() {
        clearTimeout(this.timer)
        const version = ++this.generation
        this.loading.val = true
        this.error.val = ''
        this.pollError.val = ''
        this.totalSpeed.val = 0
        this.downloadCount.val = 0
        this.page = 0
        try {
            const [list, lanSt, claims, recStatuses] = await Promise.all([
                getTaskList(0, PAGE_SIZE),
                isLANMode() ? Promise.resolve(null) : getLANStatus(),
                listLANClaims(0),
                isLANMode() ? getTaskRecoveryStatuses() : Promise.resolve({} as Record<number, TaskRecoveryStatus>),
            ])
            if (!list || version !== this.generation || !this.active()) return
            const mapped = list.map(task => this.make(task))
            this.syncTaskMap(mapped)
            this.tasks.val = mapped
            this.hasMore.val = list.length === PAGE_SIZE
            this.lanRunning.val = isLANMode() ? true : Boolean(lanSt?.running)
            this.lanDevices.val = lanSt?.discoveredDevices || []
            this.syncClaims(claims)
            this.recoveryStatuses.val = recStatuses
            this.ensureCooldownClock()
            this.awaySnapshot = null
            this.lastSyncedAt.val = Date.now()
            this.syncState.val = 'synced'
            this.syncMessage.val = ''
            markHostReachable()
        } catch (error) {
            if (version === this.generation) {
                if (isUnauthorizedError(error)) {
                    this.syncState.val = 'unauthorized'
                    this.syncMessage.val = '当前局域网会话已过期（401），请重新接入工作台。'
                    this.error.val = ''
                } else {
                    this.error.val = error instanceof Error ? error.message : '无法读取下载列表，请重试。'
                }
            }
        } finally {
            if (version === this.generation) {
                this.loading.val = false
                if (this.active() && this.syncState.val !== 'unauthorized') this.poll(version)
            }
        }
    }

    private syncClaims(claims: LANClaim[]) {
        const grouped: Record<number, LANClaim[]> = {}
        for (const c of claims) {
            if (!grouped[c.taskId]) grouped[c.taskId] = []
            grouped[c.taskId].push(c)
        }
        this.lanClaims.val = grouped
    }

    private async refreshClaims(taskId = 0) {
        const claims = await listLANClaims(0)
        this.syncClaims(claims)
        if (taskId > 0) this.openClaimTaskId.val = taskId
    }

    private async refreshLANDevices() {
        if (isLANMode()) return
        const snap = await listLANDevices()
        if (snap) this.lanDevices.val = snap.devices || []
    }

    async loadMore() {
        if (this.moreBusy.val) return
        const version = this.generation
        this.moreBusy.val = true
        try {
            const list = await getTaskList(this.page + 1, PAGE_SIZE)
            if (!list || version !== this.generation) return
            const extra = list.filter(t => !this.taskMap.has(t.id)).map(t => this.make(t))
            for (const t of extra) this.taskMap.set(t.id, t)
            this.tasks.val = this.tasks.val.concat(extra)
            this.page++
            this.hasMore.val = list.length === PAGE_SIZE
        } catch (error) { this.error.val = error instanceof Error ? error.message : '加载失败，请重试。' }
        finally { this.moreBusy.val = false }
    }

    async poll(version: number) {
        if (version !== this.generation || !this.active() || document.hidden || this.pollInFlight === version) return
        this.pollInFlight = version
        try {
            const active = await getActiveTask()
            if (!active || version !== this.generation || !this.active()) return
            this.pollError.val = ''
            const additions: ViewTask[] = []
            let totalSpeed = 0
            let count = 0
            for (const item of active) {
                let task = this.taskMap.get(item.id)
                if (!task && ['waiting', 'running'].includes(item.status)) {
                    task = this.make(item)
                    additions.push(task)
                    this.taskMap.set(item.id, task)
                }
                if (!task) continue
                const { speed, downloading } = this.applyActiveSnapshotToTask(task, item)
                totalSpeed += speed
                if (downloading) count++
            }
            if (additions.length) this.tasks.val = additions.reverse().concat(this.tasks.val)
            this.totalSpeed.val = totalSpeed
            this.downloadCount.val = count
            if (this.syncState.val !== 'syncing') {
                this.lastSyncedAt.val = Date.now()
                this.syncState.val = 'synced'
                this.syncMessage.val = ''
                markHostReachable()
            }
            const hasActiveLAN = this.lanRunning.val && this.tasks.val.some(t =>
                (t.deliveryMode === 'direct' || t.deliveryMode === 'staged') &&
                ['waiting', 'running'].includes(t.state.val),
            )
            if (hasActiveLAN && Date.now() - this.lastClaimPollAt >= 2000) {
                this.lastClaimPollAt = Date.now()
                listLANClaims(0).then(c => {
                    if (version !== this.generation || !this.active()) return
                    this.syncClaims(c)
                    const shouldReconcile = c.some(cl => {
                        if (!['interrupted', 'completed', 'revoked', 'error'].includes(cl.status)) return false
                        const t = this.taskMap.get(cl.taskId)
                        return Boolean(t && t.deliveryMode === 'direct' && ['waiting', 'running'].includes(t.state.val))
                    })
                    if (shouldReconcile) {
                        this.resumeCoalescer.schedule({ immediate: true })
                    }
                })
            }
        } catch (err) {
            if (version === this.generation) {
                this.totalSpeed.val = 0
                this.downloadCount.val = 0
                this.tasks.val.forEach(task => task.speed.val = 0)
                if (!this.awaySnapshot && this.tasks.val.length > 0) {
                    this.awaySnapshot = this.captureCurrentSnapshots()
                }
                if (isUnauthorizedError(err)) {
                    this.syncState.val = 'unauthorized'
                    this.syncMessage.val = '当前局域网会话已过期（401），列表仅显示旧快照（未同步）。'
                    this.pollError.val = ''
                    return
                }
                this.syncState.val = 'offline'
                this.syncMessage.val = navigator.onLine
                    ? '设备已联网，但主机仍暂不可达；当前显示旧快照（未同步）。'
                    : '当前设备已断开网络，列表显示旧快照（未同步）。'
                this.pollError.val = ''
                markHostUnreachable(this.syncMessage.val)
            }
        } finally {
            if (this.pollInFlight === version) this.pollInFlight = undefined
            if (version === this.generation && this.active() && !document.hidden && this.syncState.val !== 'unauthorized') {
                const busy = this.tasks.val.some(task => ['waiting', 'running'].includes(task.state.val))
                this.timer = setTimeout(() => this.poll(version), busy ? 1000 : 5000)
            }
        }
    }

    LANRecoveryBar() {
        return () => {
            if (!isLANMode()) return ''
            const submit = async (event: Event) => {
                event.preventDefault()
                const code = this.recoverInput.val.trim()
                if (!code || this.recoverBusy.val) return
                this.recoverBusy.val = true
                this.recoverError.val = ''
                this.recoverMessage.val = ''
                try {
                    const res = await recoverTaskByCode(code)
                    this.recoverInput.val = ''
                    this.recoverMessage.val = res.message
                    notify('已找回该条任务')
                    await this.load()
                } catch (err) {
                    this.recoverError.val = err instanceof Error ? err.message : '恢复凭证无效或已撤销'
                } finally {
                    this.recoverBusy.val = false
                }
            }
            return div({ class: 'lan-recover-bar' },
                div({ class: 'lan-recover-copy' },
                    p({ class: 'lan-recover-title' }, '隔夜或会话过期后找回单条任务'),
                    p({ class: 'lan-recover-hint' }, '输入此前保存的单任务恢复凭证，仅找回该条任务，不会访问其他设备或主机任务。'),
                ),
                van.tags.form({ class: 'lan-recover-form', onsubmit: submit },
                    input({
                        class: 'form-control lan-recover-input',
                        type: 'password',
                        autocomplete: 'off',
                        spellcheck: false,
                        placeholder: '输入单任务恢复凭证（KMR-…）',
                        'aria-label': '单任务恢复凭证',
                        value: this.recoverInput,
                        oninput: (e: Event) => this.recoverInput.val = (e.target as HTMLInputElement).value,
                    }),
                    button({
                        class: 'btn btn-secondary lan-recover-submit',
                        type: 'submit',
                        disabled: () => this.recoverBusy.val || !this.recoverInput.val.trim(),
                    }, () => this.recoverBusy.val ? '正在找回…' : '找回任务'),
                ),
                () => this.recoverMessage.val ? p({ class: 'lan-recover-status', role: 'status' }, this.recoverMessage.val) : '',
                () => this.recoverError.val ? p({ class: 'lan-recover-error', role: 'alert' }, this.recoverError.val) : '',
            )
        }
    }

    private TaskRecoveryControls(task: ViewTask) {
        return () => {
            if (!isLANMode()) return ''
            const st = this.recoveryStatuses.val[task.id]
            const issued = this.issuedRecoveryCodes.val[task.id]
            return div({ class: 'lan-recovery-row' },
                div({ class: 'lan-recovery-actions' },
                    span({ class: 'lan-recovery-badge' }, st?.active ? `已设恢复凭证（${st.hint || '已启用'}）` : '未设恢复凭证'),
                    button({
                        class: 'btn btn-secondary btn-sm lan-recovery-create-btn',
                        type: 'button',
                        disabled: this.lanActionBusy,
                        onclick: async () => {
                            this.lanActionBusy.val = true
                            try {
                                const res = await createTaskRecovery(task.id)
                                this.recoveryStatuses.val = {
                                    ...this.recoveryStatuses.val,
                                    [task.id]: { taskId: task.id, active: true, hint: res.hint, createdAt: res.createdAt },
                                }
                                this.issuedRecoveryCodes.val = { ...this.issuedRecoveryCodes.val, [task.id]: res.code }
                                notify('已生成单任务恢复凭证，请妥善保存')
                            } catch (err) {
                                this.error.val = err instanceof Error ? err.message : '生成恢复凭证失败'
                            } finally {
                                this.lanActionBusy.val = false
                            }
                        },
                    }, st?.active ? '轮换恢复凭证' : '生成恢复凭证'),
                    st?.active ? button({
                        class: 'btn btn-outline-danger btn-sm lan-recovery-revoke-btn',
                        type: 'button',
                        disabled: this.lanActionBusy,
                        onclick: async () => {
                            this.lanActionBusy.val = true
                            try {
                                await revokeTaskRecovery(task.id)
                                const nextSt = { ...this.recoveryStatuses.val }
                                delete nextSt[task.id]
                                this.recoveryStatuses.val = nextSt
                                const nextIssued = { ...this.issuedRecoveryCodes.val }
                                delete nextIssued[task.id]
                                this.issuedRecoveryCodes.val = nextIssued
                                notify('单任务恢复凭证已撤销')
                            } catch (err) {
                                this.error.val = err instanceof Error ? err.message : '撤销恢复凭证失败'
                            } finally {
                                this.lanActionBusy.val = false
                            }
                        },
                    }, '撤销凭证') : '',
                ),
                issued ? div({ class: 'lan-recovery-secret-box', role: 'status' },
                    div({ class: 'lan-recovery-secret-head' },
                        van.tags.code({ class: 'lan-recovery-secret-code' }, issued),
                        button({
                            class: 'btn btn-secondary btn-sm',
                            type: 'button',
                            onclick: async () => {
                                try {
                                    await navigator.clipboard.writeText(issued)
                                    notify('恢复凭证已复制')
                                } catch {
                                    notify('请手动选中并复制凭证')
                                }
                            },
                        }, '复制凭证'),
                        button({
                            class: 'btn btn-link btn-sm',
                            type: 'button',
                            onclick: () => {
                                const next = { ...this.issuedRecoveryCodes.val }
                                delete next[task.id]
                                this.issuedRecoveryCodes.val = next
                            },
                        }, '已保存，隐藏'),
                    ),
                    p({ class: 'lan-recovery-secret-note' }, '仅本次显示，不写入 URL 或日志；会话过期或换浏览器后凭此凭证仅可找回本条任务。'),
                ) : '',
            )
        }
    }

    private getTrackedRetry(task: ViewTask) {
        return resolveTrackedRetryChild(
            {
                id: task.id,
                retryChildId: task.retryChildIdState.val,
                retryChildStatus: task.retryChildStatusState.val,
                retryChildStageStatus: task.retryChildStageStatusState.val,
            },
            this.tasks.val.map(t => ({
                id: t.id,
                retryOf: t.retryOf,
                status: t.state.val,
                stageStatus: t.stageStatusState.val,
            })),
            task.retryReceipt.val,
        )
    }

    private isSingleRetryDisabled(task: ViewTask) {
        if (task.busy.val) return true
        if (this.retriedSourceIds.has(task.id)) return true
        return Boolean(this.getTrackedRetry(task))
    }

    private jumpToRetryTarget(sourceTask: ViewTask, targetId: number, clearFilter = false) {
        sourceTask.retryJumpNotice.val = ''
        sourceTask.retryJumpFilteredOut.val = false
        const target = this.taskMap.get(targetId)
        if (!target) {
            sourceTask.retryJumpNotice.val = this.hasMore.val
                ? `重试任务 #${targetId} 不在当前已加载页，请点击底部「加载更多记录」后再查看。`
                : `未在当前会话已加载列表中找到重试任务 #${targetId}（可能已被删除或不在当前页）。`
            return
        }
        if (!this.visibleTasks.val.has(target)) {
            if (!clearFilter) {
                sourceTask.retryJumpFilteredOut.val = true
                sourceTask.retryJumpNotice.val = `重试任务 #${targetId} 已被当前筛选或搜索条件隐藏。`
                return
            }
            this.filter.val = 'all'
            this.query.val = ''
        }
        this.highlightedTaskId.val = targetId
        clearTimeout(this.highlightTimer)
        this.highlightTimer = setTimeout(() => {
            if (this.highlightedTaskId.val === targetId) this.highlightedTaskId.val = null
        }, 4000)
        requestAnimationFrame(() => {
            const el = this.element.querySelector(`[data-task-id="${targetId}"]`) as HTMLElement | null
            if (!el) return
            const reduce = typeof window.matchMedia === 'function' && window.matchMedia('(prefers-reduced-motion: reduce)').matches
            el.scrollIntoView({ behavior: reduce ? 'auto' : 'smooth', block: 'center' })
            const actionBtn = el.querySelector('.lan-save-local-btn, .task-switch-direct-btn, .task-retry-one-btn, .task-title:not(:disabled), .task-expand-btn') as HTMLElement | null
            actionBtn?.focus({ preventScroll: true })
        })
    }

    private RetryTrackerPanel(task: ViewTask) {
        return () => {
            const receipt = task.retryReceipt.val
            const tracked = this.getTrackedRetry(task)
            const notice = task.retryJumpNotice.val
            const filteredOut = task.retryJumpFilteredOut.val
            if (!receipt && !tracked && !notice) return ''
            const kind = receipt?.kind || (tracked?.status === 'done' ? 'existing_done' : 'existing_retry')
            const targetId = tracked?.targetTaskId || receipt?.targetTaskId || 0
            const statusText = tracked
                ? formatRetryTargetStatus(tracked.status, tracked.stageStatus)
                : receipt?.targetStatus
                    ? formatRetryTargetStatus(receipt.targetStatus, receipt.targetStageStatus)
                    : ''
            return div({ class: 'task-retry-tracker', 'data-retry-kind': kind },
                receipt ? div({ class: `task-retry-receipt is-${receipt.kind}`, role: 'status' },
                    p({ class: 'task-retry-receipt-head' }, receipt.headline),
                    receipt.detail ? p({ class: 'task-retry-receipt-detail' }, receipt.detail) : '',
                ) : '',
                tracked ? div({ class: 'task-retry-followup' },
                    span({ class: 'task-retry-followup-text' },
                        `已追踪到重试任务 #${tracked.targetTaskId}${statusText ? ` · ${statusText}` : ''}${!tracked.inLoadedList ? '（不在当前已加载页）' : ''}`,
                    ),
                    button({
                        class: 'btn btn-secondary btn-sm task-view-retry-btn',
                        type: 'button',
                        onclick: () => this.jumpToRetryTarget(task, tracked.targetTaskId, false),
                    }, '查看重试任务'),
                ) : '',
                notice ? div({ class: 'task-retry-jump-notice', role: 'status' },
                    span(notice),
                    filteredOut && targetId > 0 ? button({
                        class: 'btn btn-link btn-sm task-clear-filter-jump-btn',
                        type: 'button',
                        onclick: () => this.jumpToRetryTarget(task, targetId, true),
                    }, '清除筛选并定位') : '',
                ) : '',
            )
        }
    }

    private async retrySingleTask(task: ViewTask, overrideDeliveryMode?: 'staged' | 'direct' | 'local') {
        if (task.busy.val) return
        const existingTracked = this.getTrackedRetry(task)
        if (existingTracked) {
            task.retryReceipt.val = {
                kind: existingTracked.status === 'done' ? 'existing_done' : 'existing_retry',
                headline: existingTracked.status === 'done' ? '已有同类已完成任务，无需重复下载' : '已有重试任务，未重复新建',
                detail: `已追踪到任务 #${existingTracked.targetTaskId}（当前状态：${formatRetryTargetStatus(existingTracked.status, existingTracked.stageStatus)}），未重复提交。`,
                targetTaskId: existingTracked.targetTaskId,
                targetStatus: existingTracked.status,
                targetStageStatus: existingTracked.stageStatus,
            }
            this.retriedSourceIds.add(task.id)
            notify(task.retryReceipt.val.headline)
            return
        }
        const issues = validateRetrySource(task)
        if (issues.length > 0) {
            this.error.val = `无法重试“${task.title}”：${issues.join('、')}`
            return
        }
        task.busy.val = true
        task.retryJumpNotice.val = ''
        task.retryJumpFilteredOut.val = false
        this.error.val = ''
        const controller = new AbortController()
        this.retryControllers.push(controller)
        try {
            const playInfo = await getPlayInfo(task.bvid, task.cid, controller, task.epid || 0)
            const built = buildRetryTaskInit(task, playInfo, overrideDeliveryMode)
            if (!built.ok) {
                this.error.val = `无法重试“${task.title}”：${built.reason}`
                return
            }
            const res = await createTask([built.init])
            const receipt = parseSingleRetryReceipt(
                task.id,
                (res.data || null) as CreateTaskResponseData,
                overrideDeliveryMode,
            )
            task.retryReceipt.val = receipt
            if (receipt.kind === 'created' || receipt.kind === 'existing_retry' || receipt.kind === 'existing_done') {
                this.retriedSourceIds.add(task.id)
            }
            if (receipt.targetTaskId && receipt.targetTaskId > 0) {
                task.retryChildIdState.val = receipt.targetTaskId
                if (receipt.targetStatus) task.retryChildStatusState.val = receipt.targetStatus
                if (receipt.targetStageStatus !== undefined) task.retryChildStageStatusState.val = receipt.targetStageStatus
            }
            notify(receipt.headline)
            await this.reconcileInPlace()
        } catch (err) {
            const errMsg = err instanceof Error ? err.message : ''
            task.retryReceipt.val = {
                kind: 'uncertain',
                headline: '无法确认重试是否已新建',
                detail: errMsg
                    ? `请求未收到完整回执（${errMsg}）。正在核对列表；若未出现重试任务可再次尝试（服务端会自动去重，不会重复拉取）。`
                    : '请求中断或超时，未收到服务端回执。正在核对列表；若未出现重试任务可再次尝试（服务端会自动去重）。',
            }
            notify('未收到服务端回执，正在核对列表')
            try {
                await this.reconcileInPlace()
            } catch {
                // Keep honest uncertain receipt if follow-up reconcile also fails.
            }
        } finally {
            task.busy.val = false
            this.retryControllers = this.retryControllers.filter(c => c !== controller)
        }
    }

    RetryReportBanner() {
        return () => {
            const report = this.retryReport.val
            if (!report) return ''
            return div({ class: 'retry-report', role: 'status' },
                div({ class: 'retry-report-head' },
                    p(formatRetrySummary(report)),
                    button({
                        class: 'icon-button retry-report-close',
                        type: 'button',
                        'aria-label': '关闭重试结果提示',
                        onclick: () => this.retryReport.val = null,
                    }, Icon('close')),
                ),
                report.error ? p({ class: 'retry-report-error', role: 'alert' }, report.error) : '',
                report.unretryable.length ? ul({ class: 'retry-report-list' },
                    report.unretryable.map(item => li(`${item.title}：${item.reason}`)),
                ) : '',
            )
        }
    }

    async retryFailedTasks() {
        if (this.retryingFailed.val) return
        this.retryingFailed.val = true
        this.retryReport.val = null
        this.error.val = ''
        const controllers: AbortController[] = []
        this.retryControllers = controllers
        try {
            const snapshot = this.tasks.val.map(t => ({
                ...t,
                liveStatus: t.state.val,
            }))
            const plan = planFailedTaskRetries(snapshot, this.retriedSourceIds)
            const unretryable: RetryUnretryableItem[] = [...plan.unretryable]
            const skippedDuplicate: RetrySkippedDuplicateItem[] = [...plan.skippedDuplicate]

            if (!plan.candidates.length) {
                this.retryReport.val = { retried: 0, skippedDuplicate, unretryable }
                return
            }

            const resolved: { sourceId: number; title: string; init: TaskInitData }[] = []
            const queue = new PQueue({ concurrency: 4 })
            for (const cand of plan.candidates) {
                queue.add(async () => {
                    const controller = new AbortController()
                    controllers.push(controller)
                    try {
                        const playInfo = await getPlayInfo(cand.bvid, cand.cid, controller, cand.epid || 0)
                        const built = buildRetryTaskInit(cand, playInfo)
                        if (built.ok) {
                            resolved.push({ sourceId: cand.id, title: cand.title, init: built.init })
                        } else {
                            unretryable.push({ id: cand.id, title: cand.title, reason: built.reason })
                        }
                    } catch (err) {
                        unretryable.push({
                            id: cand.id,
                            title: cand.title,
                            reason: err instanceof Error ? err.message : '无法获取视频流地址',
                        })
                    }
                })
            }
            await queue.onIdle()

            let created = 0
            let serverSkippedDup = 0
            let submitError = ''
            const succeededSourceIds: number[] = []
            for (let i = 0; i < resolved.length; i += 200) {
                const chunk = resolved.slice(i, i + 200)
                try {
                    const res = await createTask(chunk.map(item => item.init))
                    const payload = (res.data || null) as { created?: number; skippedDuplicate?: number } | null
                    const chunkCreated = typeof payload?.created === 'number' ? payload.created : chunk.length
                    created += chunkCreated
                    if (typeof payload?.skippedDuplicate === 'number') {
                        serverSkippedDup += payload.skippedDuplicate
                    }
                    for (const item of chunk) {
                        succeededSourceIds.push(item.sourceId)
                    }
                } catch (err) {
                    submitError = err instanceof Error ? err.message : '提交重试任务失败'
                    break
                }
            }

            for (const sid of succeededSourceIds) {
                this.retriedSourceIds.add(sid)
            }
            for (let i = 0; i < serverSkippedDup; i++) {
                skippedDuplicate.push({ id: 0, title: '', reason: '后端检测到重复重试并已跳过' })
            }

            if (created > 0) {
                notify(`已重试 ${created} 项失败任务`)
                try {
                    const latest = await getTaskList(0, PAGE_SIZE)
                    if (latest && this.active()) {
                        const additions: ViewTask[] = []
                        for (const item of latest) {
                            if (!this.taskMap.has(item.id)) {
                                const view = this.make(item)
                                this.taskMap.set(item.id, view)
                                additions.push(view)
                            }
                        }
                        if (additions.length) {
                            this.tasks.val = additions.concat(this.tasks.val)
                        }
                    }
                } catch {}
                if (this.active()) {
                    this.poll(this.generation)
                }
            }

            this.retryReport.val = {
                retried: created,
                skippedDuplicate,
                unretryable,
                ...(submitError ? { error: submitError } : {}),
            }
        } finally {
            this.retryControllers = []
            this.retryingFailed.val = false
        }
    }

    Toolbar() {
        const filters: [Filter, string][] = [['all', '全部'], ['active', '进行中'], ['done', '已完成'], ['error', '失败'], ['canceled', '已取消']]
        return div({ class: 'task-toolbar' },
            div({ class: 'task-filters', role: 'group', 'aria-label': '按下载状态筛选' },
                filters.map(([value, title]) => button({
                    class: () => `filter-button ${this.filter.val === value ? 'active' : ''}`,
                    'aria-pressed': () => String(this.filter.val === value), onclick: () => this.filter.val = value,
                }, title)),
            ),
            div({ class: 'task-search-wrap' }, Icon('search'), input({
                class: 'form-control task-search', type: 'search', placeholder: '搜索标题或发布者', 'aria-label': '搜索下载记录', value: this.query,
                oninput: event => this.query.val = event.target.value,
            })),
        )
    }

    TaskList() {
        const list = div({ class: 'task-list', hidden: () => !this.filtered.val.length })
        const rows = new Map<ViewTask, HTMLElement>()
        // Keep rows connected while filtering so focus and reactive bindings survive.
        return div(() => {
            const tasks = this.tasks.val
            const current = new Set(tasks)
            for (const [task, row] of rows) if (!current.has(task)) { row.remove(); rows.delete(task) }
            tasks.forEach((task, index) => {
                let row = rows.get(task)
                if (!row) { row = this.TaskItem(task); rows.set(task, row) }
                if (list.children[index] !== row) list.insertBefore(row, list.children[index] || null)
            })
            return list
        })
    }

    private TrackCard(title: string, trackState: State<TrackSnapshot | null>) {
        return () => {
            const tr = trackState.val
            if (!tr) return ''
            const pct = Math.round(Math.max(0, Math.min(1, tr.progress)) * 100)
            const spec = [tr.label, tr.codec ? tr.codec.split('.')[0] : '', formatBitrate(tr.bitrate || 0)].filter(Boolean).join(' · ')
            const stats: string[] = []
            if (tr.total > 0) stats.push(`${formatBytes(tr.downloaded)} / ${formatBytes(tr.total)}`)
            else if (tr.downloaded > 0) stats.push(formatBytes(tr.downloaded))
            if (tr.state === 'downloading' && tr.speed > 0) stats.push(formatSpeed(tr.speed))
            if (tr.chunksTotal > 1) stats.push(`分片 ${tr.chunksDone}/${tr.chunksTotal}`)
            if (tr.effectiveConnections && tr.configuredConnections && tr.effectiveConnections < tr.configuredConnections) {
                stats.push(`活跃 ${tr.connections} / 当前上限 ${tr.effectiveConnections}（所选 ${tr.configuredConnections}）`)
            } else if (tr.connections > 0) {
                stats.push(`活跃 ${tr.connections} 线程`)
            }
            if (tr.host) stats.push(tr.host)
            if (tr.retries > 0) stats.push(`重试 ${tr.retries}`)
            const cooldownText = this.formatCooldown(tr.cooldownUntil || '', this.clockNow.val)

            return div({ class: 'track-card' },
                div({ class: 'track-head' },
                    span({ class: 'track-name' }, title),
                    span({ class: 'track-state' }, `${trackStateLabels[tr.state] || tr.state}${tr.known ? ` ${pct}%` : ''}`),
                ),
                div({ class: `track-bar ${tr.state === 'downloading' && !tr.known ? 'progress-indeterminate' : ''}` },
                    div({ style: tr.known ? `transform: scaleX(${pct / 100})` : '' }),
                ),
                spec ? p({ class: 'track-spec' }, spec) : '',
                p({ class: 'track-meta' }, stats.join(' · ') || '准备中'),
                tr.throttleReason || cooldownText
                    ? p({ class: 'track-throttle-note' }, [tr.throttleReason, cooldownText].filter(Boolean).join(' · '))
                    : '',
            )
        }
    }

    private MergeCard(task: ViewTask) {
        return () => {
            const m = task.mergeStage.val
            if (!m) return ''
            const pct = Math.round(Math.max(0, Math.min(1, m.progress)) * 100)
            const meta = [m.container ? `容器 ${m.container}` : '', m.speed ? `速率 ${m.speed}` : '', m.outTime ? `已处理 ${m.outTime}` : ''].filter(Boolean).join(' · ')
            return div({ class: 'track-card' },
                div({ class: 'track-head' },
                    span({ class: 'track-name' }, '媒体封装'),
                    span({ class: 'track-state' }, `${trackStateLabels[m.state] || m.state}${m.state === 'merging' && task.duration > 0 ? ` ${pct}%` : ''}`),
                ),
                div({ class: 'track-bar' },
                    div({ style: `transform: scaleX(${pct / 100})` }),
                ),
                p({ class: 'track-meta' }, meta || (task.downloadType === 'audio' ? '单轨封装与元数据写入' : '无损混流与元数据写入')),
            )
        }
    }

    private DanmakuCard(task: ViewTask) {
        return () => {
            const d = task.danmakuTrack.val
            if (!d) return ''
            const pct = Math.round(Math.max(0, Math.min(1, d.progress)) * 100)
            const stats: string[] = []
            if (d.totalSegs > 0) stats.push(`分段 ${d.doneSegs}/${d.totalSegs}`)
            if (d.mode === 'embedded') stats.push('MKV danmaku 轨')
            else if (d.mode === 'sidecar') stats.push('MP4 外挂 .ass')
            if (d.message) stats.push(d.message)
            else if (d.totalCount > 0) stats.push(`已获取 ${d.totalCount} 条${d.advancedCount > 0 ? `（高级 ${d.advancedCount} 条）` : ''}`)
            return div({ class: 'track-card' },
                div({ class: 'track-head' },
                    span({ class: 'track-name' }, '弹幕轨'),
                    span({ class: 'track-state' }, `${trackStateLabels[d.state] || d.state}${['fetching', 'converting'].includes(d.state) ? ` ${pct}%` : ''}`),
                ),
                div({ class: 'track-bar' },
                    div({ style: `transform: scaleX(${pct / 100})` }),
                ),
                p({ class: 'track-meta' }, stats.join(' · ') || '准备拉取弹幕'),
            )
        }
    }

    private DetailDrawer(task: ViewTask, drawerId: string) {
        return div({ id: drawerId, class: 'task-detail-drawer', hidden: () => !task.expanded.val },
            div({ class: 'track-grid' },
                this.TrackCard('视频轨', task.videoTrack),
                this.TrackCard('音频轨', task.audioTrack),
                this.DanmakuCard(task),
                this.MergeCard(task),
            ),
            div({ class: 'telemetry-grid', hidden: () => !['waiting', 'running'].includes(task.state.val) },
                div(span({ class: 'telemetry-label' }, '实时速度'), span({ class: 'telemetry-value speed-value' }, () => formatSpeed(task.speed.val))),
                div(span({ class: 'telemetry-label' }, '平均速度'), span({ class: 'telemetry-value speed-value' }, () => formatSpeed(task.avgSpeed.val))),
                div(span({ class: 'telemetry-label' }, '预计剩余'), span({ class: 'telemetry-value' }, () => task.etaSeconds.val > 0 ? formatDuration(task.etaSeconds.val) : '计算中')),
                div(span({ class: 'telemetry-label' }, '已用时间'), span({ class: 'telemetry-value' }, () => formatDuration(task.elapsedSeconds.val))),
                div(span({ class: 'telemetry-label' }, '并发连接'), span({ class: 'telemetry-value' }, () => {
                    const active = task.activeConnections.val
                    const cfg = task.configuredConnections.val
                    const eff = task.effectiveConnections.val
                    if (cfg > 0 && eff > 0 && eff < cfg) {
                        return `活跃 ${active} 路 / 上限 ${cfg} 路（已降档至 ${eff} 路）`
                    }
                    if (cfg > 0) {
                        return `活跃 ${active} 路 / 上限 ${cfg} 路`
                    }
                    return `${active} 路`
                })),
                div(
                    button({
                        class: 'btn btn-outline-danger btn-sm task-cancel-btn',
                        type: 'button',
                        disabled: task.busy,
                        onclick: async () => {
                            task.busy.val = true
                            try {
                                await cancelTask(task.id)
                                task.state.val = 'canceled'
                                task.phase.val = 'canceled'
                                task.speed.val = 0
                                notify('已取消下载任务')
                            }
                            catch (error) { this.error.val = error instanceof Error ? error.message : '取消失败' }
                            finally { task.busy.val = false }
                        },
                    }, Icon('stop'), '取消任务'),
                ),
            ),
            () => {
                if (task.state.val !== 'running') return ''
                const reason = task.throttleReason.val
                const cd = this.formatCooldown(task.cooldownUntil.val, this.clockNow.val)
                const cfg = task.configuredConnections.val
                const eff = task.effectiveConnections.val
                const active = task.activeConnections.val
                const degraded = cfg > 0 && eff > 0 && eff < cfg
                if (!reason && !cd && !degraded) return ''
                const parts: string[] = []
                if (reason) parts.push(reason)
                else if (degraded) parts.push(`已自动降并发至 ${eff} 路`)
                if (cd) parts.push(cd)
                if (cfg > 0) parts.push(`活跃 ${active} 路 · 已选上限 ${cfg} 路（已保存偏好未改变）`)
                return div({ class: 'task-throttle-banner', role: 'status', 'aria-live': 'polite' },
                    parts.join(' · '),
                )
            },
            p({ class: 'task-detail-error', role: 'alert', hidden: () => task.state.val !== 'error' || !task.errorText.val },
                () => `失败原因：${task.errorText.val}`,
            ),
        )
    }

    TaskItem(task: ViewTask) {
        const downloading = () => task.state.val === 'running' && isDownloadPhase(task.phase.val)
        const status = () => ({ waiting: task.queueHeldState.val ? '已暂缓' : '等待下载', running: task.step.val + (task.known.val ? ` ${task.progress.val.toFixed(0)}%` : ''), done: '已完成', error: '下载失败', canceled: '已取消' })[task.state.val]
        const ext = task.outputExt || (task.downloadType === 'audio' ? '.m4a' : '.mp4')
        const open = () => {
            if (task.state.val === 'done') {
                this.player.open(
                    `/api/downloadVideo?id=${task.id}`,
                    task.title,
                    task.downloadType === 'audio' ? 'audio' : 'video',
                    ext,
                    { hasDanmaku: task.hasDanmaku.val, danmakuUrl: `/api/downloadDanmaku?id=${task.id}` },
                )
            }
        }
        const drawerId = `task-detail-${task.id}`

        return div({
            class: () => `task-item ${['waiting', 'running'].includes(task.state.val) ? 'is-active' : ''} ${this.highlightedTaskId.val === task.id ? 'is-reconcile-highlight' : ''}`,
            'data-task-id': String(task.id),
            hidden: () => !this.visibleTasks.val.has(task),
        },
            img({ class: 'task-artwork', src: task.cover, alt: '', loading: 'lazy', referrerPolicy: 'no-referrer', onerror: event => event.target.style.visibility = 'hidden' }),
            div({ class: 'task-info' },
                button({ class: 'task-title', disabled: () => task.state.val !== 'done', onclick: open, title: task.title }, task.title),
                div({ class: 'task-meta' },
                    span({ class: () => {
                        const tone = task.state.val === 'done' ? 'success' : task.state.val === 'error' ? 'danger' : task.state.val === 'running' ? 'info' : 'neutral'
                        return `chip is-${tone} status-badge status-${task.state.val}`
                    } },
                        () => Icon(task.state.val === 'done' ? 'check' : task.state.val === 'error' ? 'alert' : task.state.val === 'canceled' ? 'stop' : 'download'), span(status)),
                    span(task.downloadType === 'audio' ? '音频' : task.downloadType === 'video' ? '仅视频' : '视频'),
                    span(task.owner),
                    span({ class: 'task-stream-tag', hidden: () => !task.streamSummary.val }, task.streamSummary),
                    task.deliveryMode === 'direct' || task.deliveryMode === 'staged'
                        ? span({
                            class: () => {
                                const st = task.stageStatusState.val
                                const state = task.state.val
                                const mod = task.deliveryMode === 'staged' && state === 'done' && st === 'ready'
                                    ? 'is-ready'
                                    : state === 'error' || st === 'interrupted' || st === 'expired' || st === 'cleaned' || st === 'error'
                                        ? 'is-interrupted'
                                        : 'is-working'
                                return `lan-badge is-${task.deliveryMode} ${mod}`
                            },
                        }, () => {
                            const st = task.stageStatusState.val
                            const state = task.state.val
                            if (task.deliveryMode === 'staged') {
                                if (state === 'waiting' || state === 'running' || st === 'staging') return '主机暂存 · 源站拉取/混流中'
                                if (state === 'done' && st === 'ready') return '主机暂存 · 已就绪'
                                const stagedLabels: Record<string, string> = {
                                    cleaned: '已清理',
                                    expired: '已过期',
                                    revoked: '已撤销',
                                    canceled: '已取消',
                                    interrupted: '已中断',
                                    error: '失败',
                                }
                                return `主机暂存 · ${stagedLabels[st] || st || '待处理'}`
                            }
                            const directLabels: Record<string, string> = {
                                awaiting_claim: '等待领取',
                                streaming: '直传中',
                                completed: '直传完成',
                                interrupted: '中断无副本',
                                expired: '已过期',
                                revoked: '已撤销',
                                canceled: '已取消',
                                error: '失败',
                            }
                            return `直传 · ${directLabels[st] || st || '处理中'}`
                        })
                        : '',
                    task.deliveryMode === 'staged'
                        ? () => {
                            const sp = task.stageSpaceStatusState.val
                            const basis = task.stageSizeBasisState.val
                            if (!sp) return ''
                            const spLabels: Record<string, string> = {
                                sufficient: '空间足够',
                                tight: '可能不足',
                                insufficient: '不足',
                                unknown: '暂时无法估算',
                            }
                            const basisLabels: Record<string, string> = {
                                known: '已知',
                                estimated: '估算',
                                unknown: '未知',
                            }
                            const label = spLabels[sp]
                            if (!label) return ''
                            const bLabel = basisLabels[basis] || ''
                            return span({
                                class: `space-badge is-${sp}`,
                                'data-space-status': sp,
                            }, bLabel ? `${label}（${bLabel}）` : label)
                        }
                        : '',
                    () => {
                        const direct429 = resolveDirectThrottleView({
                            deliveryMode: task.deliveryMode,
                            status: task.state.val,
                            stageStatus: task.stageStatusState.val,
                            errorText: task.errorText.val,
                            configuredConnections: task.configuredConnections.val,
                            effectiveConnections: task.effectiveConnections.val,
                            throttleReason: task.throttleReason.val,
                            cooldownUntil: task.cooldownUntil.val,
                            directDualTrackAbort: task.directDualTrackAbort.val,
                        }, this.clockNow.val)
                        if (direct429.isDirect429Abort) {
                            const text = direct429.cooldownState === 'cooling'
                                ? `429 降为 ${direct429.effectiveConnections} 路 · 剩余 ${direct429.remainingSeconds}s`
                                : direct429.cooldownState === 'expired'
                                    ? '429 已中断 · 冷却已到期'
                                    : '429 限流中断'
                            return span({ class: 'throttle-badge', role: 'status' }, text)
                        }
                        if (task.state.val !== 'running') return ''
                        const reason = task.throttleReason.val
                        const cd = this.formatCooldown(task.cooldownUntil.val, this.clockNow.val)
                        const cfg = task.configuredConnections.val
                        const eff = task.effectiveConnections.val
                        const degraded = cfg > 0 && eff > 0 && eff < cfg
                        if (!reason && !cd && !degraded) return ''
                        const text = [cd || (degraded ? `降档 ${eff}/${cfg} 路` : ''), reason ? '限流退避' : ''].filter(Boolean).join(' · ')
                        return span({ class: 'throttle-badge', role: 'status' }, text || '已降并发')
                    },
                    () => {
                        if (task.state.val !== 'waiting' || task.deliveryMode === 'direct') return ''
                        if (task.queueHeldState.val) {
                            return span({
                                class: 'queue-order-badge is-held',
                                'data-queue-held': 'true',
                            }, '已暂缓排队（不占槽）')
                        }
                        const pos = task.queuePositionState.val
                        const prio = task.queuePriorityState.val
                        const isTopPrio = prio > 0 && pos === 1
                        const text = isTopPrio
                            ? '下一项优先 · 排队第 1 位'
                            : prio > 0 && pos > 1
                                ? `已优先 · 排队第 ${pos} 位`
                                : pos > 0
                                    ? `排队第 ${pos} 位`
                                    : '等待调度'
                        return span({
                            class: `queue-order-badge ${prio > 0 ? 'is-priority' : ''}`,
                            'data-queue-position': String(pos),
                        }, text)
                    },
                ),
                () => {
                    if (task.state.val !== 'waiting' || task.deliveryMode === 'direct') return ''
                    const held = task.queueHeldState.val
                    const isTopPrio = task.queuePriorityState.val > 0 && task.queuePositionState.val === 1
                    if (held) {
                        return div({ class: 'task-queue-actions' },
                            button({
                                class: 'btn btn-primary btn-sm task-resume-btn',
                                type: 'button',
                                disabled: () => task.holdBusy.val || task.busy.val,
                                onclick: async () => {
                                    if (task.holdBusy.val || task.busy.val) return
                                    task.holdBusy.val = true
                                    try {
                                        const res = await resumeTask(task.id)
                                        if (res.data) {
                                            task.queueHeldState.val = res.data.queueHeld
                                            task.queuePositionState.val = res.data.queuePosition
                                        }
                                        await this.reconcileInPlace()
                                        notify(res.message || '已恢复排队')
                                    } catch (err) {
                                        if (isUnauthorizedError(err)) {
                                            this.syncState.val = 'unauthorized'
                                            this.syncMessage.val = '当前局域网会话已过期（401），请重新接入工作台。'
                                        } else {
                                            this.error.val = err instanceof Error ? err.message : '恢复排队失败，请重试'
                                        }
                                    } finally {
                                        task.holdBusy.val = false
                                    }
                                },
                            }, () => task.holdBusy.val ? '恢复中…' : '恢复排队'),
                        )
                    }
                    return div({ class: 'task-queue-actions' },
                        button({
                            class: `btn btn-sm task-prioritize-btn ${isTopPrio ? 'btn-secondary is-top' : 'btn-secondary'}`,
                            type: 'button',
                            disabled: () => task.prioritizing.val || task.holdBusy.val || task.busy.val || isTopPrio,
                            onclick: async () => {
                                if (task.prioritizing.val || task.holdBusy.val || task.busy.val || (task.queuePriorityState.val > 0 && task.queuePositionState.val === 1)) return
                                task.prioritizing.val = true
                                try {
                                    const res = await prioritizeTask(task.id)
                                    if (res.data) {
                                        task.queuePriorityState.val = res.data.queuePriority
                                        task.queuePositionState.val = res.data.queuePosition
                                    }
                                    await this.reconcileInPlace()
                                    notify(res.message || '已设为下一项优先执行')
                                } catch (err) {
                                    if (isUnauthorizedError(err)) {
                                        this.syncState.val = 'unauthorized'
                                        this.syncMessage.val = '当前局域网会话已过期（401），请重新接入工作台。'
                                    } else {
                                        this.error.val = err instanceof Error ? err.message : '调整优先级失败，请重试'
                                    }
                                } finally {
                                    task.prioritizing.val = false
                                }
                            },
                        }, () => task.prioritizing.val ? '调整中…' : isTopPrio ? '已是下一项优先' : '下一项优先'),
                        button({
                            class: 'btn btn-secondary btn-sm task-hold-btn',
                            type: 'button',
                            disabled: () => task.holdBusy.val || task.prioritizing.val || task.busy.val,
                            onclick: async () => {
                                if (task.holdBusy.val || task.prioritizing.val || task.busy.val) return
                                task.holdBusy.val = true
                                try {
                                    const res = await holdTask(task.id)
                                    if (res.data) {
                                        task.queueHeldState.val = res.data.queueHeld
                                        task.queuePositionState.val = res.data.queuePosition
                                    }
                                    await this.reconcileInPlace()
                                    notify(res.message || '已暂缓排队')
                                } catch (err) {
                                    if (isUnauthorizedError(err)) {
                                        this.syncState.val = 'unauthorized'
                                        this.syncMessage.val = '当前局域网会话已过期（401），请重新接入工作台。'
                                    } else {
                                        this.error.val = err instanceof Error ? err.message : '暂缓排队失败，请重试'
                                    }
                                } finally {
                                    task.holdBusy.val = false
                                }
                            },
                        }, () => task.holdBusy.val ? '暂缓中…' : '暂缓排队'),
                    )
                },
                () => {
                    if (task.deliveryMode === 'staged' && ['waiting', 'running'].includes(task.state.val)) {
                        return p({ class: 'task-stage-hint' }, '主机正在从源站拉取并混流，完成后可直接保存到本设备。')
                    }
                    if (task.deliveryMode === 'staged' && task.state.val === 'done' && task.stageStatusState.val === 'ready') {
                        return p({ class: 'task-stage-hint' }, '主机暂存已就绪，可直接保存到本设备（支持断点续传，不重复拉取源站）。')
                    }
                    if (task.deliveryMode === 'direct' && ['awaiting_claim', 'streaming'].includes(task.stageStatusState.val) && task.state.val !== 'error') {
                        return p({ class: 'task-stage-hint' }, '确认后由主机有界内存缓冲直传到设备，不在主机保留完整副本。')
                    }
                    return ''
                },
                () => {
                    const mode = normalizeDeliveryMode(task.deliveryMode)
                    return DestinationLine(
                        mode,
                        destinationText(mode, {
                            isLAN: isLANMode(),
                            folder: isLANMode() ? '' : task.folder,
                            stageStatus: task.stageStatusState.val,
                            taskStatus: task.state.val,
                        }),
                    )
                },
                p({ class: 'task-path', hidden: () => task.state.val !== 'done' || task.deliveryMode === 'direct' || task.deliveryMode === 'staged', title: task.folder }, task.folder),
                () => {
                    const st = task.stageStatusState.val
                    const state = task.state.val
                    if (task.deliveryMode === 'direct' && (state === 'error' || st === 'interrupted')) {
                        const direct429 = resolveDirectThrottleView({
                            deliveryMode: task.deliveryMode,
                            status: state,
                            stageStatus: st,
                            errorText: task.errorText.val,
                            configuredConnections: task.configuredConnections.val,
                            effectiveConnections: task.effectiveConnections.val,
                            throttleReason: task.throttleReason.val,
                            cooldownUntil: task.cooldownUntil.val,
                            directDualTrackAbort: task.directDualTrackAbort.val,
                        }, this.clockNow.val)
                        if (direct429.isDirect429Abort) {
                            return div({
                                class: 'task-next-step is-direct-429',
                                role: 'alert',
                                'data-direct-429': 'true',
                                'data-cooldown-state': direct429.cooldownState,
                            },
                                p({ class: 'direct-throttle-why' }, direct429.whyStopped),
                                div({ class: 'direct-throttle-metrics' },
                                    span({ class: 'direct-throttle-metric' }, `当前活跃：${direct429.activeConnections} 路`),
                                    span({ class: 'direct-throttle-metric' }, `限流后上限：${direct429.effectiveConnections} 路`),
                                    direct429.configuredConnections > 0
                                        ? span({ class: 'direct-throttle-metric' }, `已选档位上限：${direct429.configuredConnections} 路`)
                                        : '',
                                ),
                                p({ class: `direct-throttle-cooldown is-${direct429.cooldownState}`, role: 'status' }, direct429.cooldownNotice),
                                p({ class: 'task-next-step-hint' }, direct429.nextStepNotice),
                                div({ class: 'task-next-step-actions' },
                                    button({
                                        class: 'btn btn-primary btn-sm task-switch-staged-btn',
                                        type: 'button',
                                        disabled: () => this.isSingleRetryDisabled(task),
                                        onclick: () => this.retrySingleTask(task, 'staged'),
                                    }, '改选主机暂存重新下载'),
                                    button({
                                        class: 'btn btn-secondary btn-sm task-retry-one-btn',
                                        type: 'button',
                                        disabled: () => this.isSingleRetryDisabled(task) || !direct429.canManualDirectRetry,
                                        onclick: () => this.retrySingleTask(task, 'direct'),
                                    }, direct429.cooldownState === 'cooling'
                                        ? `冷却中（${direct429.remainingSeconds}s 后可重试直传）`
                                        : '手动重试直传'),
                                ),
                                this.RetryTrackerPanel(task),
                            )
                        }
                        return div({ class: 'task-next-step', role: 'alert' },
                            p(task.errorText.val || '直传中断且主机未保留副本，无法直接续传。'),
                            p({ class: 'task-next-step-hint' }, '下一步：可改选「主机暂存」下载一次后再保存，或显式重试直传。'),
                            div({ class: 'task-next-step-actions' },
                                button({
                                    class: 'btn btn-primary btn-sm task-switch-staged-btn',
                                    type: 'button',
                                    disabled: () => this.isSingleRetryDisabled(task),
                                    onclick: () => this.retrySingleTask(task, 'staged'),
                                }, '改选主机暂存重新下载'),
                                button({
                                    class: 'btn btn-secondary btn-sm task-retry-one-btn',
                                    type: 'button',
                                    disabled: () => this.isSingleRetryDisabled(task),
                                    onclick: () => this.retrySingleTask(task, 'direct'),
                                }, '重试直传'),
                            ),
                            this.RetryTrackerPanel(task),
                        )
                    }
                    if (task.deliveryMode === 'staged' && (st === 'expired' || st === 'cleaned')) {
                        return div({ class: 'task-next-step', role: 'status' },
                            p(task.errorText.val || '主机暂存文件已过期或已清理，无法继续从暂存保存。'),
                            p({ class: 'task-next-step-hint' }, '下一步：如需再次获取，请重新解析并下载该视频。'),
                            div({ class: 'task-next-step-actions' },
                                a({ class: 'btn btn-secondary btn-sm', href: `#/work/bv/${task.bvid}` }, '重新解析并下载'),
                            ),
                        )
                    }
                    if (state === 'error') {
                        const errMsg = task.errorText.val || ''
                        const isSpaceErr = task.deliveryMode === 'staged' && (
                            task.stageSpaceStatusState.val === 'insufficient' ||
                            errMsg.includes('空间不足') ||
                            errMsg.includes('磁盘上限') ||
                            errMsg.includes('配额不足')
                        )
                        if (isSpaceErr) {
                            const taskExt = (task.outputExt || (task.downloadType === 'audio' ? '.m4a' : '.mp4')).toLowerCase()
                            const containerMode = taskExt === '.mkv' ? 'mkv' : taskExt === '.mp4' ? 'mp4' : 'auto'
                            const directChk = checkDirectModeEligibility(task.downloadType, containerMode, Boolean(task.includeDanmaku), taskExt)
                            return div({ class: 'task-next-step is-space-error', role: 'alert' },
                                p(errMsg || '主机空间不足，暂存写入已中止并释放本任务临时占用（未删除已有文件）。'),
                                p({ class: 'task-next-step-hint' }, directChk.ok
                                    ? '下一步：可先清理主机空间后再试暂存，或主动改选「直传」（不留主机副本）。'
                                    : `下一步：可先清理主机空间后再试暂存，或重新解析调整格式（${directChk.reason}）。`),
                                div({ class: 'task-next-step-actions' },
                                    button({
                                        class: 'btn btn-secondary btn-sm task-retry-one-btn',
                                        type: 'button',
                                        disabled: () => this.isSingleRetryDisabled(task),
                                        onclick: () => this.retrySingleTask(task, 'staged'),
                                    }, '重新尝试暂存'),
                                    directChk.ok ? button({
                                        class: 'btn btn-primary btn-sm task-switch-direct-btn',
                                        type: 'button',
                                        disabled: () => this.isSingleRetryDisabled(task),
                                        onclick: () => this.retrySingleTask(task, 'direct'),
                                    }, '改选直传下载') : a({
                                        class: 'btn btn-secondary btn-sm',
                                        href: `#/work/bv/${task.bvid}`,
                                    }, '重新解析调整选项'),
                                ),
                                this.RetryTrackerPanel(task),
                            )
                        }
                        return div({ class: 'task-next-step', role: 'alert' },
                            p(errMsg || '源站下载或混流失败。'),
                            p({ class: 'task-next-step-hint' }, '下一步：确认网络正常后点击「重试此项」，或使用顶部「仅重试失败项」。'),
                            div({ class: 'task-next-step-actions' },
                                button({
                                    class: 'btn btn-secondary btn-sm task-retry-one-btn',
                                    type: 'button',
                                    disabled: () => this.isSingleRetryDisabled(task),
                                    onclick: () => this.retrySingleTask(task),
                                }, '重试此项'),
                            ),
                            this.RetryTrackerPanel(task),
                        )
                    }
                    return ''
                },
                () => {
                    if (task.deliveryMode !== 'direct' && task.deliveryMode !== 'staged') return ''
                    const claimList = this.lanClaims.val[task.id] || []
                    const activeClaim = claimList.find(c => ['active', 'confirmed', 'streaming', 'interrupted'].includes(c.status)) || claimList[0]
                    const showBox = this.openClaimTaskId.val === task.id || (task.deliveryMode === 'direct' && Boolean(activeClaim))
                    return div({ class: 'lan-task-panel' },
                        div({ class: 'lan-task-actions' },
                            task.deliveryMode === 'staged' && task.state.val === 'done' && task.stageStatusState.val === 'ready'
                                ? a({
                                    class: () => `btn btn-primary btn-sm lan-save-local-btn ${this.savingTaskIds.val[task.id] ? 'is-saving' : ''}`,
                                    href: `/api/saveStaged?id=${task.id}`,
                                    download: '',
                                    'aria-disabled': () => String(Boolean(this.savingTaskIds.val[task.id])),
                                    onclick: (event: MouseEvent) => {
                                        if (this.savingTaskIds.val[task.id]) {
                                            event.preventDefault()
                                            return
                                        }
                                        this.savingTaskIds.val = { ...this.savingTaskIds.val, [task.id]: true }
                                        setTimeout(() => {
                                            const next = { ...this.savingTaskIds.val }
                                            delete next[task.id]
                                            this.savingTaskIds.val = next
                                        }, 1500)
                                    },
                                }, () => this.savingTaskIds.val[task.id] ? '正在发起保存…' : (isLANMode() ? '保存到当前设备' : '保存到本机'))
                                : '',
                            task.deliveryMode === 'direct' && activeClaim && ['active', 'confirmed', 'interrupted'].includes(activeClaim.status) && activeClaim.canDownload && isLANMode()
                                ? button({
                                    class: 'btn btn-primary btn-sm lan-direct-save-btn',
                                    type: 'button',
                                    disabled: () => this.lanActionBusy.val || task.busy.val,
                                    onclick: async () => {
                                        if (this.lanActionBusy.val || task.busy.val) return
                                        this.lanActionBusy.val = true
                                        task.busy.val = true
                                        try {
                                            const res = await fetch('/claim/api/confirm', {
                                                method: 'POST',
                                                headers: { 'Content-Type': 'application/json' },
                                                body: JSON.stringify({ code: activeClaim.code }),
                                            }).then(r => r.json()) as { success: boolean; message?: string; data?: { downloadUrl?: string } }
                                            if (!res.success || !res.data?.downloadUrl) {
                                                this.error.val = res.message || '直传确认失败'
                                                return
                                            }
                                            const link = document.createElement('a')
                                            link.href = res.data.downloadUrl
                                            link.download = ''
                                            document.body.appendChild(link)
                                            link.click()
                                            link.remove()
                                            notify('已开始直传保存到当前设备')
                                        } catch (err) {
                                            this.error.val = err instanceof Error ? err.message : '直传请求失败'
                                        } finally {
                                            task.busy.val = false
                                            this.lanActionBusy.val = false
                                        }
                                    },
                                }, '确认并直传保存')
                                : '',
                            task.stageStatusState.val !== 'cleaned' && task.stageStatusState.val !== 'expired' && task.state.val !== 'canceled'
                                ? button({
                                    class: 'btn btn-secondary btn-sm lan-claim-btn',
                                    type: 'button',
                                    disabled: () => this.lanActionBusy.val || !this.lanRunning.val,
                                    onclick: async () => {
                                        if (activeClaim && ['active', 'confirmed', 'interrupted'].includes(activeClaim.status) && this.openClaimTaskId.val !== task.id) {
                                            this.openClaimTaskId.val = task.id
                                            this.refreshLANDevices()
                                            return
                                        }
                                        this.lanActionBusy.val = true
                                        try {
                                            await createLANClaim(task.id)
                                            await Promise.all([this.refreshClaims(task.id), this.refreshLANDevices()])
                                            notify('已生成限时领取码')
                                        } catch (err) {
                                            this.error.val = err instanceof Error ? err.message : '生成领取码失败'
                                        } finally {
                                            this.lanActionBusy.val = false
                                        }
                                    },
                                }, activeClaim && ['active', 'confirmed', 'interrupted'].includes(activeClaim.status) ? (isLANMode() ? '跨设备转交' : '查看领取码') : (isLANMode() ? '生成转交码' : '生成领取码'))
                                : '',
                            !isLANMode() && task.deliveryMode === 'staged' && task.stageStatusState.val === 'ready'
                                ? button({
                                    class: 'btn btn-outline-danger btn-sm lan-clean-btn',
                                    type: 'button',
                                    disabled: this.lanActionBusy,
                                    onclick: async () => {
                                        this.lanActionBusy.val = true
                                        try {
                                            await cleanLANStage(task.id)
                                            task.stageStatusState.val = 'cleaned'
                                            task.stageBytesState.val = 0
                                            await this.refreshClaims()
                                            notify('已清理暂存文件')
                                        } catch (err) {
                                            this.error.val = err instanceof Error ? err.message : '清理失败'
                                        } finally {
                                            this.lanActionBusy.val = false
                                        }
                                    },
                                }, '清理暂存')
                                : '',
                        ),
                        showBox && activeClaim ? div({ class: 'lan-claim-box', 'data-claim-code': activeClaim.code },
                            div({ class: 'lan-claim-head' },
                                span('领取码：'),
                                span({ class: 'lan-claim-code' }, activeClaim.code),
                                ['active', 'confirmed', 'streaming', 'interrupted'].includes(activeClaim.status)
                                    ? button({
                                        class: 'btn btn-outline-danger btn-sm lan-revoke-btn',
                                        type: 'button',
                                        disabled: this.lanActionBusy,
                                        onclick: async () => {
                                            this.lanActionBusy.val = true
                                            try {
                                                await revokeLANClaim(activeClaim.code)
                                                await this.refreshClaims(task.id)
                                                notify('已撤销领取码')
                                            } catch (err) {
                                                this.error.val = err instanceof Error ? err.message : '撤销失败'
                                            } finally {
                                                this.lanActionBusy.val = false
                                            }
                                        },
                                    }, '撤销领取码')
                                    : '',
                            ),
                            div({ class: 'lan-claim-body' },
                                ['active', 'confirmed', 'interrupted'].includes(activeClaim.status)
                                    ? img({
                                        class: 'lan-claim-qr',
                                        src: `/api/lan/qrcode?code=${encodeURIComponent(activeClaim.code)}`,
                                        alt: '单次领取二维码',
                                        width: 96,
                                        height: 96,
                                    })
                                    : '',
                                div({ class: 'lan-claim-details' },
                                    activeClaim.claimUrl ? p({ class: 'lan-claim-url' }, `领取地址：${activeClaim.claimUrl}`) : '',
                                    p({ class: 'lan-claim-meta' }, `${activeClaim.statusReason || activeClaim.status}${task.stageExpiresAt ? ` · 保留至 ${task.stageExpiresAt}` : ''}`),
                                ),
                            ),
                            !isLANMode() && ['active', 'confirmed', 'interrupted'].includes(activeClaim.status) ? div({ class: 'lan-handoff-bar' },
                                div({ class: 'lan-handoff-head' },
                                    span({ class: 'lan-handoff-title' }, '单次交接到在线接收页'),
                                    button({
                                        class: 'btn btn-link btn-sm',
                                        type: 'button',
                                        onclick: () => this.refreshLANDevices(),
                                    }, '刷新在线设备'),
                                ),
                                () => {
                                    const readyDevices = this.lanDevices.val.filter(d => d.status === 'online' && d.willing)
                                    if (!readyDevices.length) {
                                        return p({ class: 'lan-claim-meta' }, '暂无在线且愿意接收的接收页；请目标设备扫描上方二维码、打开 /claim 接收页或手工输入领取码。')
                                    }
                                    return div({ class: 'lan-handoff-list' },
                                        readyDevices.map(dev => div({ class: 'lan-handoff-item', 'data-session-id': dev.sessionId },
                                            span(`${dev.label} (${dev.remoteIp})`),
                                            button({
                                                class: 'btn btn-secondary btn-sm lan-handoff-btn',
                                                type: 'button',
                                                disabled: this.lanActionBusy,
                                                onclick: async () => {
                                                    this.lanActionBusy.val = true
                                                    try {
                                                        const res = await sendLANHandoff(activeClaim.code, dev.sessionId)
                                                        this.handoffFeedback.val = { ...this.handoffFeedback.val, [task.id]: res.message }
                                                        notify('已发送单次领取提示')
                                                    } catch (err) {
                                                        const msg = err instanceof Error ? err.message : '发送领取提示失败'
                                                        this.handoffFeedback.val = { ...this.handoffFeedback.val, [task.id]: msg }
                                                    } finally {
                                                        this.lanActionBusy.val = false
                                                    }
                                                },
                                            }, '发送领取提示'),
                                        )),
                                    )
                                },
                                () => this.handoffFeedback.val[task.id]
                                    ? p({ class: 'lan-handoff-feedback', role: 'status' }, this.handoffFeedback.val[task.id])
                                    : '',
                            ) : '',
                        ) : '',
                    )
                },
                this.TaskRecoveryControls(task),
            ),
            div({ class: 'task-transfer', hidden: () => !downloading() },
                span({ class: 'task-speed speed-value', 'aria-label': '下载速度' }, () => formatSpeed(task.speed.val)),
                span({ class: 'task-received', hidden: () => task.received.val === 0 }, () => formatBytes(task.received.val) + (task.total.val > 0 ? ` / ${formatBytes(task.total.val)}` : '')),
            ),
            () => div({
                class: `task-progress ${task.known.val ? '' : 'progress-indeterminate'}`, 'data-phase': task.phase.val, role: 'progressbar', 'aria-label': task.title + '下载进度', 'aria-valuemin': 0, 'aria-valuemax': 100,
                ...(task.known.val ? { 'aria-valuenow': () => Math.round(task.progress.val) } : {}), 'aria-valuetext': status,
                hidden: () => !['running', 'waiting'].includes(task.state.val),
            }, div({ style: () => task.known.val ? `transform: scaleX(${task.progress.val / 100})` : '' })),
            div({ class: 'task-actions' },
                button({
                    class: () => `icon-button task-expand-btn ${task.expanded.val ? 'is-expanded' : ''}`,
                    type: 'button',
                    title: () => task.expanded.val ? '收起详细进度' : '展开详细进度',
                    'aria-label': () => `${task.expanded.val ? '收起' : '展开'}详细进度：${task.title}`,
                    'aria-expanded': () => String(task.expanded.val),
                    'aria-controls': drawerId,
                    onclick: () => task.expanded.val = !task.expanded.val,
                }, Icon('chevronDown')),
                button({ class: 'icon-button', title: '播放', 'aria-label': `播放 ${task.title}`, hidden: () => task.state.val !== 'done' || task.deliveryMode === 'direct' || task.deliveryMode === 'staged', onclick: open }, Icon('play')),
                button({
                    class: 'icon-button', title: '打开文件位置', 'aria-label': `打开文件位置：${task.title}`, disabled: task.busy,
                    hidden: () => isLANMode() || task.state.val !== 'done' || task.deliveryMode === 'direct' || task.deliveryMode === 'staged', onclick: async () => {
                        task.busy.val = true
                        try { await showFile(task.id) }
                        catch (error) { this.error.val = error instanceof Error ? error.message : '无法打开文件位置' }
                        finally { task.busy.val = false }
                    },
                }, Icon('folder')),
                button({
                    class: 'icon-button danger', title: '删除', 'aria-label': `删除 ${task.title}`, disabled: task.busy,
                    hidden: () => !['done', 'error', 'canceled'].includes(task.state.val), onclick: async () => {
                        if (!await confirmAction('删除这项下载？', `“${task.title}”的下载记录和本地文件将被删除。`, '删除', true)) return
                        task.busy.val = true
                        try {
                            await deleteTask(task.id)
                            this.taskMap.delete(task.id)
                            this.tasks.val = this.tasks.val.filter(t => t.id !== task.id)
                            notify('下载记录已删除')
                        }
                        catch (error) { this.error.val = error instanceof Error ? error.message : '删除失败，请重试' }
                        finally { task.busy.val = false }
                    },
                }, Icon('trash')),
            ),
            this.DetailDrawer(task, drawerId),
        )
    }
}

export default () => new TaskRoute().element
