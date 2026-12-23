import { AudioPreference, estimateSizeBytes, getFormatLabel, resolveOutputExt, selectAudio, selectVideo } from '../work/media'
import type { PlayInfo, TaskInDB, TaskInitData, TaskStatus } from '../work/type'

export type RetryCandidateTask = Omit<TaskInDB, 'activeConnections' | 'configuredConnections' | 'effectiveConnections' | 'throttleReason' | 'cooldownUntil' | 'directDualTrackAbort'> & { liveStatus?: TaskStatus }

export type RetryUnretryableItem = {
    id: number
    title: string
    reason: string
}

export type RetrySkippedDuplicateItem = {
    id: number
    title: string
    reason: string
}

export type RetryPlan = {
    candidates: RetryCandidateTask[]
    skippedDuplicate: RetrySkippedDuplicateItem[]
    unretryable: RetryUnretryableItem[]
}

export type RetryReport = {
    retried: number
    skippedDuplicate: RetrySkippedDuplicateItem[]
    unretryable: RetryUnretryableItem[]
    error?: string
}

const BVID_PATTERN = /^BV1[a-zA-Z0-9]{9}$/
const ALLOWED_EXTS = new Set(['', '.mp4', '.mkv', '.m4a', '.flac'])

export function isValidBvid(bvid: string): boolean {
    return BVID_PATTERN.test((bvid || '').trim())
}

export function isValidHttpURL(raw: string): boolean {
    if (!raw || !raw.trim()) return false
    try {
        const parsed = new URL(raw)
        return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && Boolean(parsed.hostname) && !parsed.username && !parsed.password
    } catch {
        return false
    }
}

export function isValidFormatCode(format: number): boolean {
    return Number.isInteger(format) && format >= 6 && format <= 200
}

export function effectiveOutputExt(task: Pick<TaskInitData, 'downloadType' | 'outputExt'>): string {
    const ext = (task.outputExt || '').trim().toLowerCase()
    if (ext === '.mp4' || ext === '.mkv' || ext === '.m4a' || ext === '.flac') return ext
    return task.downloadType === 'audio' ? '.m4a' : '.mp4'
}

export function buildRetryKey(task: Pick<TaskInitData, 'bvid' | 'cid' | 'downloadType' | 'format' | 'outputExt' | 'includeDanmaku'>): string {
    const dt = task.downloadType || 'merge'
    const inc = dt !== 'audio' && Boolean(task.includeDanmaku)
    return `${(task.bvid || '').trim()}|${task.cid}|${dt}|${task.format}|${effectiveOutputExt(task)}|${inc}`
}

export function inferPreferredCodec(videoCodec?: string, streamInfo?: string): 12 | 7 | 13 {
    const combined = `${videoCodec || ''} ${streamInfo || ''}`.toLowerCase()
    if (combined.includes('av01') || combined.includes('av1')) return 13
    if (combined.includes('avc1') || combined.includes('h264') || combined.includes('x264')) return 7
    return 12
}

export function inferAudioPreference(audioCodec?: string, audioLabel?: string, streamInfo?: string): AudioPreference {
    const combined = `${audioCodec || ''} ${audioLabel || ''} ${streamInfo || ''}`.toLowerCase()
    if (combined.includes('ec-3') || combined.includes('ac-3') || combined.includes('杜比')) return 'dolby'
    if (combined.includes('mp4a') || combined.includes('192k') || combined.includes('132k') || combined.includes('64k') || combined.includes('aac')) return 'aac'
    return 'hires'
}

export function validateRetrySource(task: RetryCandidateTask): string[] {
    const reasons: string[] = []
    if (!isValidBvid(task.bvid)) reasons.push('缺少或无效的视频 BV 号')
    if (!Number.isInteger(task.cid) || task.cid <= 0) reasons.push('缺少有效分集 CID')
    if (task.downloadType !== 'audio' && task.downloadType !== 'video' && task.downloadType !== 'merge') {
        reasons.push('下载方式无效')
    }
    if (!isValidFormatCode(task.format)) reasons.push('缺少有效画质参数')
    if (!task.title || !task.title.trim()) reasons.push('缺少任务标题')
    if (!task.owner || !task.owner.trim()) reasons.push('缺少发布者信息')
    if (!isValidHttpURL(task.cover)) reasons.push('缺少有效封面地址')
    if (!ALLOWED_EXTS.has((task.outputExt || '').trim().toLowerCase())) reasons.push('输出容器格式无效')
    if (!Number.isFinite(task.duration) || task.duration < 0) reasons.push('视频时长参数无效')
    return reasons
}

export function planFailedTaskRetries(tasks: RetryCandidateTask[], retriedSourceIds: ReadonlySet<number>): RetryPlan {
    const candidates: RetryCandidateTask[] = []
    const skippedDuplicate: RetrySkippedDuplicateItem[] = []
    const unretryable: RetryUnretryableItem[] = []

    const activeOrDoneKeys = new Set<string>()
    const retriedParentIds = new Set<number>()
    const latestErrorIdByKey = new Map<string, number>()

    const statusOf = (t: RetryCandidateTask): TaskStatus => t.liveStatus ?? t.status

    for (const task of tasks) {
        if (task.retryOf && task.retryOf > 0) {
            retriedParentIds.add(task.retryOf)
        }
        const status = statusOf(task)
        if (status === 'waiting' || status === 'running' || status === 'done') {
            if (isValidBvid(task.bvid) && Number.isInteger(task.cid) && task.cid > 0 && isValidFormatCode(task.format)) {
                activeOrDoneKeys.add(buildRetryKey(task))
            }
        } else if (status === 'error') {
            if (validateRetrySource(task).length === 0) {
                const key = buildRetryKey(task)
                const prev = latestErrorIdByKey.get(key)
                if (prev === undefined || task.id > prev) {
                    latestErrorIdByKey.set(key, task.id)
                }
            }
        }
    }

    const seenBatchKeys = new Set<string>()

    for (const task of tasks) {
        if (statusOf(task) !== 'error') continue
        const displayTitle = task.title?.trim() || `任务 #${task.id}`

        const issues = validateRetrySource(task)
        if (issues.length > 0) {
            unretryable.push({ id: task.id, title: displayTitle, reason: issues.join('、') })
            continue
        }

        if (retriedSourceIds.has(task.id) || retriedParentIds.has(task.id)) {
            skippedDuplicate.push({ id: task.id, title: displayTitle, reason: '已提交重试，未重复创建' })
            continue
        }

        const key = buildRetryKey(task)
        if (activeOrDoneKeys.has(key)) {
            skippedDuplicate.push({ id: task.id, title: displayTitle, reason: '队列中已有相同设置的进行中或已完成任务' })
            continue
        }

        const latestId = latestErrorIdByKey.get(key)
        if (latestId !== undefined && task.id !== latestId) {
            skippedDuplicate.push({ id: task.id, title: displayTitle, reason: '已有更新的同类失败记录，已合并去重' })
            continue
        }

        if (seenBatchKeys.has(key)) {
            skippedDuplicate.push({ id: task.id, title: displayTitle, reason: '同批重复失败项已去重' })
            continue
        }

        seenBatchKeys.add(key)
        candidates.push(task)
    }

    return { candidates, skippedDuplicate, unretryable }
}

export function buildRetryTaskInit(
    task: RetryCandidateTask,
    playInfo: PlayInfo,
    overrideDeliveryMode?: 'local' | 'staged' | 'direct',
): { ok: true; init: TaskInitData } | { ok: false; reason: string } {
    if (!playInfo?.dash) {
        return { ok: false, reason: '未获取到可用的媒体流信息' }
    }

    const downloadType = task.downloadType || 'merge'
    const preferredCodec = inferPreferredCodec(task.videoCodec, task.streamInfo)
    const audioPref = inferAudioPreference(task.audioCodec, task.audioLabel, task.streamInfo)

    let videoInfo = {
        video: '',
        backupUrls: [] as string[],
        width: task.videoWidth || 0,
        height: task.videoHeight || 0,
        codecs: task.videoCodec || '',
        frameRate: '',
        bandwidth: 0,
        label: task.videoLabel || '',
    }
    if (downloadType !== 'audio') {
        try {
            videoInfo = selectVideo(playInfo, task.format, preferredCodec)
        } catch {
            return { ok: false, reason: `原选画质（${getFormatLabel(playInfo, task.format)}）当前不可用` }
        }
    }

    let audioInfo = {
        audio: '',
        backupUrls: [] as string[],
        id: 0,
        codecs: task.audioCodec || '',
        bandwidth: 0,
        label: task.audioLabel || '',
    }
    if (downloadType !== 'video') {
        try {
            audioInfo = selectAudio(playInfo, audioPref)
        } catch {
            return { ok: false, reason: '未获取到可用的音频流地址' }
        }
    }

    const wantDanmaku = downloadType !== 'audio' && Boolean(task.includeDanmaku)
    const rawExt = (task.outputExt || '').trim().toLowerCase()
    const outputExt = rawExt === '.mp4' || rawExt === '.mkv' || rawExt === '.m4a' || rawExt === '.flac'
        ? rawExt
        : resolveOutputExt(downloadType, 'auto', audioInfo.codecs, wantDanmaku)

    let streamInfo = task.streamInfo || ''
    if (!streamInfo) {
        const parts: string[] = []
        if (videoInfo.label) parts.push(videoInfo.label)
        if (audioInfo.label) parts.push(audioInfo.label)
        parts.push(outputExt.slice(1).toUpperCase())
        if (wantDanmaku) parts.push(outputExt === '.mkv' ? '含弹幕' : '外挂 ASS')
        streamInfo = parts.join(' · ')
    }

    const deliveryMode = overrideDeliveryMode ?? (task.deliveryMode || undefined)
    const duration = playInfo.dash.duration || task.duration || 0
    const estimatedBytes = estimateSizeBytes(duration, videoInfo.bandwidth || 0, audioInfo.bandwidth || 0, outputExt)
    return {
        ok: true,
        init: {
            bvid: task.bvid.trim(),
            cid: task.cid,
            format: task.format,
            title: task.title.trim(),
            owner: task.owner.trim(),
            cover: task.cover,
            audio: audioInfo.audio,
            video: videoInfo.video,
            audioBackupUrls: audioInfo.backupUrls,
            videoBackupUrls: videoInfo.backupUrls,
            audioCodec: audioInfo.codecs,
            audioLabel: audioInfo.label,
            audioBitrate: audioInfo.bandwidth,
            videoCodec: videoInfo.codecs,
            videoLabel: videoInfo.label,
            videoBitrate: videoInfo.bandwidth,
            outputExt,
            streamInfo,
            includeDanmaku: wantDanmaku,
            videoWidth: videoInfo.width,
            videoHeight: videoInfo.height,
            epid: task.epid || 0,
            retryOf: task.id,
            deliveryMode,
            directBufferTier: deliveryMode === 'direct' ? (task.directBufferTier || 'medium') : undefined,
            estimatedBytes: estimatedBytes > 0 ? estimatedBytes : undefined,
            duration,
            downloadType,
        },
    }
}

export function formatRetrySummary(report: RetryReport): string {
    const parts: string[] = [`已重试 ${report.retried} 项`]
    if (report.unretryable.length > 0) {
        parts.push(`${report.unretryable.length} 项因缺少必要数据无法重试`)
    }
    if (report.skippedDuplicate.length > 0) {
        parts.push(`${report.skippedDuplicate.length} 项已跳过重复重试`)
    }
    return parts.join('，')
}
