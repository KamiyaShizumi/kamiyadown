import { test, expect } from '@playwright/test'
import {
    buildRetryTaskInit,
    formatRetrySummary,
    inferAudioPreference,
    inferPreferredCodec,
    planFailedTaskRetries,
    RetryCandidateTask,
    validateRetrySource,
} from '../src/task/retry'
import type { PlayInfo } from '../src/work/type'

const baseTask = (overrides: Partial<RetryCandidateTask> = {}): RetryCandidateTask => ({
    id: 1,
    bvid: 'BV1KX4y1V7sA',
    cid: 101,
    format: 80,
    title: '测试视频',
    owner: '测试UP',
    cover: 'https://example.com/cover.jpg',
    audio: '',
    video: '',
    outputExt: '.mp4',
    includeDanmaku: false,
    duration: 120,
    downloadType: 'merge',
    folder: 'D:/Downloads/kamiyadown',
    createAt: '2026-12-15T00:00:00Z',
    status: 'error',
    ...overrides,
})

test('planFailedTaskRetries 只筛选失败项并跳过已完成、已取消与进行中任务', () => {
    const tasks: RetryCandidateTask[] = [
        baseTask({ id: 1, cid: 11, status: 'done', title: '已完成项' }),
        baseTask({ id: 2, cid: 12, status: 'canceled', title: '已取消项' }),
        baseTask({ id: 3, cid: 13, status: 'running', title: '进行中项' }),
        baseTask({ id: 4, cid: 14, status: 'waiting', title: '等待中项' }),
        baseTask({ id: 5, cid: 15, status: 'error', title: '失败项A' }),
        baseTask({ id: 6, cid: 16, status: 'error', liveStatus: 'canceled', title: '实时已取消项' }),
    ]
    const plan = planFailedTaskRetries(tasks, new Set())
    expect(plan.candidates.map(t => t.id)).toEqual([5])
    expect(plan.unretryable).toEqual([])
    expect(plan.skippedDuplicate).toEqual([])
})

test('planFailedTaskRetries 对重复触发、已有进行中/完成任务与同批重复失败去重', () => {
    const tasks: RetryCandidateTask[] = [
        baseTask({ id: 10, cid: 201, status: 'error', title: '已提交过重试' }),
        baseTask({ id: 11, cid: 202, status: 'done', title: '相同设置已完成' }),
        baseTask({ id: 12, cid: 202, status: 'error', title: '同设置旧失败' }),
        baseTask({ id: 13, cid: 203, status: 'error', title: '重复失败旧记录' }),
        baseTask({ id: 14, cid: 203, status: 'error', title: '重复失败新记录' }),
        baseTask({ id: 15, cid: 204, status: 'error', title: '已存在子重试' }),
        baseTask({ id: 16, cid: 204, status: 'waiting', retryOf: 15, title: '子重试任务' }),
    ]
    const plan = planFailedTaskRetries(tasks, new Set([10]))
    expect(plan.candidates.map(t => t.id)).toEqual([14])
    expect(plan.skippedDuplicate.map(d => d.id)).toEqual([10, 12, 13, 15])
})

test('validateRetrySource 与 buildRetryTaskInit 对缺失数据与不可用流返回清晰原因', () => {
    const badMeta = baseTask({ id: 21, bvid: 'BAD', cid: 0, format: 0, cover: 'not-url', title: '坏数据任务' })
    const issues = validateRetrySource(badMeta)
    expect(issues).toContain('缺少或无效的视频 BV 号')
    expect(issues).toContain('缺少有效分集 CID')
    expect(issues).toContain('缺少有效画质参数')
    expect(issues).toContain('缺少有效封面地址')

    const playInfo: PlayInfo = {
        accept_quality: [80],
        dash: {
            duration: 120,
            video: [{ id: 80, codecid: 7, baseUrl: 'https://example.invalid/v80', backupUrl: [], bandwidth: 2000000, mimeType: 'video/mp4', codecs: 'avc1.640032', width: 1920, height: 1080, frameRate: '30' }],
            audio: [{ id: 30280, codecid: 0, baseUrl: 'https://example.invalid/a', backupUrl: [], bandwidth: 192000, mimeType: 'audio/mp4', codecs: 'mp4a.40.2', width: 0, height: 0, frameRate: '' }],
            dolby: { type: 2, audio: [{ id: 30250, codecid: 0, baseUrl: 'https://example.invalid/dolby', backupUrl: [], bandwidth: 768000, mimeType: 'audio/mp4', codecs: 'ec-3', width: 0, height: 0, frameRate: '' }] },
            flac: null,
        },
    }

    const missingQuality = buildRetryTaskInit(baseTask({ id: 22, format: 127 }), playInfo)
    expect(missingQuality.ok).toBe(false)
    if (!missingQuality.ok) expect(missingQuality.reason).toContain('8K')

    const preserved = buildRetryTaskInit(baseTask({
        id: 23,
        format: 80,
        downloadType: 'merge',
        outputExt: '.mkv',
        includeDanmaku: true,
        epid: 999,
        videoCodec: 'avc1.640032',
        audioCodec: 'ec-3',
    }), playInfo)
    expect(preserved.ok).toBe(true)
    if (preserved.ok) {
        expect(preserved.init.retryOf).toBe(23)
        expect(preserved.init.epid).toBe(999)
        expect(preserved.init.outputExt).toBe('.mkv')
        expect(preserved.init.includeDanmaku).toBe(true)
        expect(preserved.init.videoCodec).toBe('avc1.640032')
        expect(preserved.init.audioCodec).toBe('ec-3')
    }

    expect(inferPreferredCodec('av01.0.08M.08')).toBe(13)
    expect(inferAudioPreference('mp4a.40.2')).toBe('aac')
    expect(formatRetrySummary({
        retried: 2,
        skippedDuplicate: [{ id: 1, title: 'x', reason: 'dup' }],
        unretryable: [{ id: 2, title: 'y', reason: 'bad' }],
    })).toBe('已重试 2 项，1 项因缺少必要数据无法重试，1 项已跳过重复重试')
})
