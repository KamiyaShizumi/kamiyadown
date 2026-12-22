import van from 'vanjs-core'
import { ResJSON } from '../mixin'
import type { TaskInDB } from '../work/type'

export type TaskRecoveryStatus = {
    taskId: number
    active: boolean
    hint?: string
    createdAt?: string
    lastUsedAt?: string
}

export type TaskRecoveryIssue = {
    taskId: number
    code: string
    hint: string
    createdAt: string
}

export type RecoveryReport = {
    bootAt: string
    readyStagedCount: number
    expiredStagedCount: number
    interruptedStagedCount: number
    interruptedDirectCount: number
    interruptedLocalCount: number
}

export type WorkbenchContext = {
    mode: 'local' | 'lan'
    authorized: boolean
    csrfToken?: string
    sessionId?: string
    sessionLabel?: string
    expiresAt?: string
    hostLoggedIn: boolean
    lanRunning: boolean
    directBufferCapBytes?: number
    stageMaxMb?: number
    hostPresetStorageEnabled?: boolean
    hostOs?: string
    recovery?: RecoveryReport
}

export const WORKBENCH_CTX = van.state<WorkbenchContext>({
    mode: 'local',
    authorized: true,
    hostLoggedIn: false,
    lanRunning: false,
})
export const WORKBENCH_READY = van.state(false)
export const HOST_OFFLINE = van.state(false)
export const HOST_OFFLINE_REASON = van.state('')

export function isLANMode(): boolean {
    return WORKBENCH_CTX.val.mode === 'lan'
}

export function csrfHeaders(): Record<string, string> {
    const tok = WORKBENCH_CTX.val.csrfToken
    if (isLANMode() && tok) {
        return { 'X-Kamiya-CSRF': tok }
    }
    return {}
}

/** Infer device label & type prioritizing touch/pointer/viewport capabilities over UA alone. */
export function inferClientDevice(): { label: string; deviceType: 'mobile' | 'tablet' | 'desktop' | 'browser' } {
    const ua = navigator.userAgent || ''
    const touchPoints = navigator.maxTouchPoints || 0
    const coarse = typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches
    const minDim = Math.min(window.innerWidth || 0, window.innerHeight || 0)

    if (/iPad/i.test(ua) || (/Macintosh/i.test(ua) && touchPoints > 1)) {
        return { label: 'iPad 浏览器', deviceType: 'tablet' }
    }
    if (/iPhone/i.test(ua)) {
        return { label: 'iPhone 浏览器', deviceType: 'mobile' }
    }
    if (/Android/i.test(ua)) {
        const isTablet = minDim >= 600 || !/Mobile/i.test(ua)
        return { label: isTablet ? 'Android 平板' : 'Android 手机', deviceType: isTablet ? 'tablet' : 'mobile' }
    }
    if (coarse || touchPoints > 0) {
        if (minDim >= 600) return { label: '平板触控浏览器', deviceType: 'tablet' }
        return { label: '手机触控浏览器', deviceType: 'mobile' }
    }
    if (/Windows/i.test(ua)) return { label: 'Windows 浏览器', deviceType: 'desktop' }
    if (/Macintosh|Mac OS X/i.test(ua)) return { label: 'macOS 浏览器', deviceType: 'desktop' }
    if (/Linux/i.test(ua)) return { label: 'Linux 浏览器', deviceType: 'desktop' }
    return { label: '浏览器设备', deviceType: 'browser' }
}

export async function loadWorkbenchContext(): Promise<WorkbenchContext> {
    try {
        const res = await fetch('/api/workbench/context', { signal: AbortSignal.timeout(5000) })
        if (!res.ok) throw new Error(`HTTP ${res.status}`)
        const json = await res.json() as ResJSON<WorkbenchContext>
        if (json.success && json.data) {
            WORKBENCH_CTX.val = json.data
            HOST_OFFLINE.val = false
            HOST_OFFLINE_REASON.val = ''
        }
    } catch {
        // Fallback safely when running under older mocked tests where /api/workbench/context is absent.
        if (WORKBENCH_READY.val) {
            HOST_OFFLINE.val = true
            HOST_OFFLINE_REASON.val = '主机暂时离线或已休眠，请确认主机运行后重试。'
        }
    } finally {
        WORKBENCH_READY.val = true
        startHealthWatcher()
    }
    return WORKBENCH_CTX.val
}

export async function submitLANConsent(label: string, willingReceive = true): Promise<WorkbenchContext> {
    const dev = inferClientDevice()
    const res = await fetch('/api/workbench/session/consent', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
            consent: true,
            label: (label || '').trim() || dev.label,
            deviceType: dev.deviceType,
            willingReceive,
        }),
        signal: AbortSignal.timeout(8000),
    })
    const json = await res.json() as ResJSON<WorkbenchContext>
    if (!res.ok || !json.success || !json.data) {
        throw new Error(json.message || '接入工作台失败，请重试')
    }
    WORKBENCH_CTX.val = json.data
    HOST_OFFLINE.val = false
    HOST_OFFLINE_REASON.val = ''
    return json.data
}

export async function logoutLANSession(): Promise<void> {
    const res = await fetch('/api/workbench/session/logout', {
        method: 'POST',
        headers: { ...csrfHeaders() },
        signal: AbortSignal.timeout(8000),
    })
    const json = await res.json() as ResJSON
    if (!res.ok || !json.success) {
        throw new Error(json.message || '退出会话失败')
    }
    WORKBENCH_CTX.val = {
        ...WORKBENCH_CTX.val,
        authorized: false,
        csrfToken: undefined,
        sessionId: undefined,
        sessionLabel: undefined,
        expiresAt: undefined,
    }
}

export async function getTaskRecoveryStatuses(): Promise<Record<number, TaskRecoveryStatus>> {
    if (!isLANMode()) return {}
    try {
        const res = await fetch('/api/workbench/task/recovery/status', { signal: AbortSignal.timeout(5000) })
        if (!res.ok) return {}
        const json = await res.json() as ResJSON<Record<number, TaskRecoveryStatus>>
        return json.success && json.data ? json.data : {}
    } catch {
        return {}
    }
}

export async function createTaskRecovery(taskId: number): Promise<TaskRecoveryIssue> {
    const res = await fetch('/api/workbench/task/recovery/create', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
        body: JSON.stringify({ taskId }),
        signal: AbortSignal.timeout(8000),
    })
    const json = await res.json() as ResJSON<TaskRecoveryIssue>
    if (!res.ok || !json.success || !json.data) {
        throw new Error(json.message || '生成恢复凭证失败')
    }
    return json.data
}

export async function revokeTaskRecovery(taskId: number): Promise<void> {
    const res = await fetch('/api/workbench/task/recovery/revoke', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
        body: JSON.stringify({ taskId }),
        signal: AbortSignal.timeout(8000),
    })
    const json = await res.json() as ResJSON
    if (!res.ok || !json.success) {
        throw new Error(json.message || '撤销恢复凭证失败')
    }
}

export async function recoverTaskByCode(recoveryCode: string): Promise<{ message: string; task: TaskInDB }> {
    const res = await fetch('/api/workbench/task/recover', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', ...csrfHeaders() },
        body: JSON.stringify({ recoveryCode }),
        signal: AbortSignal.timeout(8000),
    })
    const json = await res.json() as ResJSON<TaskInDB>
    if (!res.ok || !json.success || !json.data) {
        throw new Error(json.message || '恢复凭证无效或已撤销')
    }
    return { message: json.message || '已找回该条任务', task: json.data }
}

let healthTimer: ReturnType<typeof setTimeout> | undefined
let resumeHealthTimer: ReturnType<typeof setTimeout> | undefined
let healthStarted = false
const reconnectListeners = new Set<() => void>()

export function registerHostReconnectListener(fn: () => void): () => void {
    reconnectListeners.add(fn)
    return () => { reconnectListeners.delete(fn) }
}

export function markHostReachable() {
    HOST_OFFLINE.val = false
    HOST_OFFLINE_REASON.val = ''
}

export function markHostUnreachable(reason?: string) {
    HOST_OFFLINE.val = true
    HOST_OFFLINE_REASON.val = reason || '主机暂时离线、已休眠或网络中断，任务将在主机恢复后保持安全状态。'
}

export async function requestHostReconnect(): Promise<boolean> {
    const ok = await checkHostHealthNow()
    for (const fn of reconnectListeners) {
        try { fn() } catch {}
    }
    return ok
}

function scheduleResumeHealthCheck() {
    if (resumeHealthTimer) return
    resumeHealthTimer = setTimeout(() => {
        resumeHealthTimer = undefined
        void checkHostHealthNow()
    }, 200)
}

export async function checkHostHealthNow(): Promise<boolean> {
    try {
        const res = await fetch('/api/health', { signal: AbortSignal.timeout(4000) })
        if (!res.ok) throw new Error(`HTTP ${res.status}`)
        markHostReachable()
        return true
    } catch {
        markHostUnreachable(navigator.onLine
            ? '设备已联网，但主机仍暂不可达；当前暂显示旧快照。'
            : '当前设备已断开网络，暂显示旧快照。')
        return false
    }
}

function scheduleHealthCheck() {
    clearTimeout(healthTimer)
    if (document.hidden) return
    healthTimer = setTimeout(async () => {
        await checkHostHealthNow()
        scheduleHealthCheck()
    }, 15000)
}

export function startHealthWatcher() {
    if (healthStarted) return
    healthStarted = true
    window.addEventListener('offline', () => {
        clearTimeout(resumeHealthTimer)
        resumeHealthTimer = undefined
        markHostUnreachable('当前设备已断开网络，暂显示旧快照。')
    })
    window.addEventListener('online', () => {
        // Do NOT clear HOST_OFFLINE here; wait for an actual host response.
        if (HOST_OFFLINE.val) {
            HOST_OFFLINE_REASON.val = '网络已恢复，正在确认主机可达性…'
        }
        scheduleResumeHealthCheck()
    })
    document.addEventListener('visibilitychange', () => {
        if (document.hidden) {
            clearTimeout(healthTimer)
            clearTimeout(resumeHealthTimer)
            resumeHealthTimer = undefined
        } else {
            scheduleResumeHealthCheck()
            scheduleHealthCheck()
        }
    })
    scheduleHealthCheck()
}
