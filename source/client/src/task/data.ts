import { ResJSON } from "../mixin"
import { csrfHeaders } from "../lan/workbench"
import { TaskInDB, TaskStatus, VideoFormat } from "../work/type"

let getActiveTaskController: AbortController | undefined

export const getActiveTask = async (): Promise<ActiveTask[] | null> => {
    getActiveTaskController?.abort()
    getActiveTaskController = new AbortController()
    try {
        const res = await fetch('/api/getActiveTask', {
            signal: AbortSignal.any([getActiveTaskController.signal, AbortSignal.timeout(10000)])
        }).then(res => res.json()) as ResJSON<ActiveTask[]>
        if (!res.success) throw new Error(res.message)
        return res.data
    } catch (error) {
        if (error instanceof Error && error.name === 'AbortError') return null
        throw error
    }
}

let getTaskListController: AbortController | undefined

export const getTaskList = async (page: number, pageSize: number): Promise<TaskInDB[] | null> => {
    getTaskListController?.abort()
    getTaskListController = new AbortController()
    try {
        const res = await fetch(`/api/getTaskList?page=${page}&pageSize=${pageSize}`, {
            signal: AbortSignal.any([getTaskListController.signal, AbortSignal.timeout(10000)])
        }).then(res => res.json()) as ResJSON<TaskInDB[]>
        if (!res.success) throw new Error(res.message)
        return res.data
    } catch (error) {
        if (error instanceof Error && error.name === 'AbortError') return null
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