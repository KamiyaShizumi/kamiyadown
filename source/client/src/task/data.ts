// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import { ResJSON } from "../mixin"
import { csrfHeaders } from "../lan/workbench"
import { TaskInDB, TaskStatus, VideoFormat } from "../work/type"

export class TaskAPIError extends Error {
    constructor(public status: number, message: string) {
        super(message)
        this.name = 'TaskAPIError'
    }
}

export function isUnauthorizedError(error: unknown): boolean {
    return error instanceof TaskAPIError && error.status === 401
}

async function parseTaskResponse<T>(res: Response): Promise<T> {
    let parsed: ResJSON<T> | null = null
    try {
        parsed = await res.json() as ResJSON<T>
    } catch {
        parsed = null
    }
    if (res.status === 401) {
        throw new TaskAPIError(401, parsed?.message || '当前局域网会话已过期，请重新接入工作台')
    }
    if (!res.ok) {
        throw new TaskAPIError(res.status, parsed?.message || `请求失败（HTTP ${res.status}）`)
    }
    if (!parsed || !parsed.success) {
        throw new TaskAPIError(res.status, parsed?.message || '请求失败')
    }
    return parsed.data
}

let getActiveTaskController: AbortController | undefined

export const getActiveTask = async (): Promise<ActiveTask[] | null> => {
    getActiveTaskController?.abort()
    const controller = new AbortController()
    getActiveTaskController = controller
    try {
        const res = await fetch('/api/getActiveTask', {
            signal: AbortSignal.any([controller.signal, AbortSignal.timeout(10000)])
        })
        return await parseTaskResponse<ActiveTask[]>(res)
    } catch (error) {
        if (controller.signal.aborted && error instanceof Error && error.name === 'AbortError') return null
        throw error
    }
}

let getTaskListController: AbortController | undefined

export const getTaskList = async (page: number, pageSize: number): Promise<TaskInDB[] | null> => {
    getTaskListController?.abort()
    const controller = new AbortController()
    getTaskListController = controller
    try {
        const res = await fetch(`/api/getTaskList?page=${page}&pageSize=${pageSize}`, {
            signal: AbortSignal.any([controller.signal, AbortSignal.timeout(10000)])
        })
        return await parseTaskResponse<TaskInDB[]>(res)
    } catch (error) {
        if (controller.signal.aborted && error instanceof Error && error.name === 'AbortError') return null
        throw error
    }
}

export const showFile = async (id: number) => {
    const res = await fetch(`/api/showFile?id=${id}`).then(res => res.json()) as ResJSON
    if (!res.success) throw new Error(res.message)
}

export type TrackSnapshot = {
    state: string
    progress: number
    downloaded: number
    total: number
    speed: number
    known: boolean
    connections: number
    configuredConnections?: number
    effectiveConnections?: number
    throttleReason?: string
    cooldownUntil?: string
    chunksDone: number
    chunksTotal: number
    host?: string
    codec?: string
    label?: string
    bitrate?: number
    retries: number
}

export type MergeSnapshot = {
    state: string
    progress: number
    speed?: string
    outTime?: string
    container?: string
}

export type DanmakuSnapshot = {
    state: string
    progress: number
    doneSegs: number
    totalSegs: number
    totalCount: number
    advancedCount: number
    mode?: string
    message?: string
}

/** 用于刷新任务实时进度 */
export type ActiveTask = TaskInDB & {
    phase?: string
    downloadSpeed?: number
    downloadedBytes?: number
    totalBytes?: number
    progressKnown?: boolean
    audioTrack?: TrackSnapshot
    videoTrack?: TrackSnapshot
    mergeStage?: MergeSnapshot
    danmakuTrack?: DanmakuSnapshot
    avgSpeed?: number
    etaSeconds?: number
    elapsedSeconds?: number
    activeConnections?: number
    configuredConnections?: number
    effectiveConnections?: number
    throttleReason?: string
    cooldownUntil?: string
    errorMessage?: string
    bvid: string
    cid: number
    /** 分辨率代码 */
    format: VideoFormat
    /** 视频标题 */
    title: string
    /** 视频发布者 */
    owner: string
    /** 视频封面 */
    cover: string
    /** 任务进度 */
    status: TaskStatus
    /** 文件保存到的目录 */
    folder: string
    /** 任务 ID */
    id: number
    /** 音频文件下载进度 */
    audioProgress: number
    /** 视频文件下载进度 */
    videoProgress: number
    /** 音视频合并进度 */
    mergeProgress: number
    /** 视频时长，秒 */
    duration: number
}

export const deleteTask = async (id: number) => {
    const res = await fetch(`/api/deleteTask?id=${id}`, { method: 'POST', headers: { ...csrfHeaders() } }).then(res => res.json()) as ResJSON
    if (!res.success) throw new Error(res.message)
}

export const cancelTask = async (id: number) => {
    const res = await fetch(`/api/cancelTask?id=${id}`, { method: 'POST', headers: { ...csrfHeaders() } }).then(res => res.json()) as ResJSON
    if (!res.success) throw new Error(res.message)
}

export type PrioritizeTaskResult = {
    taskId: number
    queuePosition: number
    queuePriority: number
    alreadyFirst: boolean
}

export type HoldTaskResult = {
    taskId: number
    queueHeld: boolean
    queuePosition: number
    alreadyInState: boolean
}

export const prioritizeTask = async (id: number): Promise<ResJSON<PrioritizeTaskResult>> => {
    const res = await fetch(`/api/prioritizeTask?id=${id}`, { method: 'POST', headers: { ...csrfHeaders() } })
    let parsed: ResJSON<PrioritizeTaskResult> | null = null
    try {
        parsed = await res.json() as ResJSON<PrioritizeTaskResult>
    } catch {
        parsed = null
    }
    if (res.status === 401) {
        throw new TaskAPIError(401, parsed?.message || '当前局域网会话已过期，请重新接入工作台')
    }
    if (!res.ok || !parsed || !parsed.success) {
        throw new TaskAPIError(res.status, parsed?.message || '调整优先级失败，请重试')
    }
    return parsed
}

export const holdTask = async (id: number): Promise<ResJSON<HoldTaskResult>> => {
    const res = await fetch(`/api/holdTask?id=${id}`, { method: 'POST', headers: { ...csrfHeaders() } })
    let parsed: ResJSON<HoldTaskResult> | null = null
    try {
        parsed = await res.json() as ResJSON<HoldTaskResult>
    } catch {
        parsed = null
    }
    if (res.status === 401) {
        throw new TaskAPIError(401, parsed?.message || '当前局域网会话已过期，请重新接入工作台')
    }
    if (!res.ok || !parsed || !parsed.success) {
        throw new TaskAPIError(res.status, parsed?.message || '暂缓排队失败，请重试')
    }
    return parsed
}

export const resumeTask = async (id: number): Promise<ResJSON<HoldTaskResult>> => {
    const res = await fetch(`/api/resumeTask?id=${id}`, { method: 'POST', headers: { ...csrfHeaders() } })
    let parsed: ResJSON<HoldTaskResult> | null = null
    try {
        parsed = await res.json() as ResJSON<HoldTaskResult>
    } catch {
        parsed = null
    }
    if (res.status === 401) {
        throw new TaskAPIError(401, parsed?.message || '当前局域网会话已过期，请重新接入工作台')
    }
    if (!res.ok || !parsed || !parsed.success) {
        throw new TaskAPIError(res.status, parsed?.message || '恢复排队失败，请重试')
    }
    return parsed
}