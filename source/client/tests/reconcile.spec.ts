import { test, expect } from '@playwright/test'
import {
    captureTaskSnapshots,
    diffTaskSnapshots,
    formatReconcileHeadline,
    ResumeCoalescer,
    TaskSyncSnapshot,
} from '../src/task/reconcile'

test('diffTaskSnapshots classifies completed, failed, expired, cleaned, interrupted, canceled, added and silent no-change', () => {
    const before = captureTaskSnapshots([
        { id: 1, title: '任务A-暂存完成', status: 'running', stageStatus: 'staging', deliveryMode: 'staged', errorMessage: '' },
        { id: 2, title: '任务B-下载失败', status: 'running', stageStatus: 'staging', deliveryMode: 'staged', errorMessage: '' },
        { id: 3, title: '任务C-暂存过期', status: 'done', stageStatus: 'ready', deliveryMode: 'staged', errorMessage: '' },
        { id: 4, title: '任务D-暂存清理', status: 'done', stageStatus: 'ready', deliveryMode: 'staged', errorMessage: '' },
        { id: 5, title: '任务E-直传中断', status: 'running', stageStatus: 'streaming', deliveryMode: 'direct', errorMessage: '' },
        { id: 6, title: '任务F-已取消', status: 'waiting', stageStatus: 'staging', deliveryMode: 'staged', errorMessage: '' },
        { id: 7, title: '任务G-无变化', status: 'running', stageStatus: 'staging', deliveryMode: 'staged', errorMessage: '' },
    ])

    const afterUnchanged: TaskSyncSnapshot[] = Array.from(before.values())
    expect(diffTaskSnapshots(before, afterUnchanged)).toEqual([])
    expect(formatReconcileHeadline([])).toBe('')

    const after: TaskSyncSnapshot[] = [
        { id: 1, title: '任务A-暂存完成', status: 'done', stageStatus: 'ready', deliveryMode: 'staged', errorMessage: '' },
        { id: 2, title: '任务B-下载失败', status: 'error', stageStatus: 'error', deliveryMode: 'staged', errorMessage: '网络超时' },
        { id: 3, title: '任务C-暂存过期', status: 'done', stageStatus: 'expired', deliveryMode: 'staged', errorMessage: '' },
        { id: 4, title: '任务D-暂存清理', status: 'done', stageStatus: 'cleaned', deliveryMode: 'staged', errorMessage: '' },
        { id: 5, title: '任务E-直传中断', status: 'running', stageStatus: 'interrupted', deliveryMode: 'direct', errorMessage: '' },
        { id: 6, title: '任务F-已取消', status: 'canceled', stageStatus: 'canceled', deliveryMode: 'staged', errorMessage: '' },
        { id: 7, title: '任务G-无变化', status: 'running', stageStatus: 'staging', deliveryMode: 'staged', errorMessage: '' },
        { id: 8, title: '任务H-新增', status: 'waiting', stageStatus: 'staging', deliveryMode: 'staged', errorMessage: '' },
    ]

    const changes = diffTaskSnapshots(before, after)
    expect(changes.map(c => `${c.id}:${c.kind}`)).toEqual([
        '1:completed',
        '2:failed',
        '3:expired',
        '4:cleaned',
        '5:interrupted',
        '6:canceled',
        '8:added',
    ])
    const headline = formatReconcileHeadline(changes)
    expect(headline).toContain('离开期间有 7 项任务变化')
    expect(headline).toContain('1 项已完成')
    expect(headline).toContain('1 项失败')
    expect(headline).toContain('1 项已过期')
    expect(headline).toContain('1 项已清理')
    expect(headline).toContain('1 项中断')
    expect(headline).toContain('1 项已取消')
    expect(headline).toContain('1 项新增')
})

test('ResumeCoalescer merges burst triggers and prevents overlapping runs', async () => {
    let calls = 0
    let active = 0
    let maxActive = 0
    let releaseFirst: (() => void) | undefined

    const coalescer = new ResumeCoalescer(async () => {
        calls++
        active++
        maxActive = Math.max(maxActive, active)
        if (calls === 1) {
            await new Promise<void>(resolve => { releaseFirst = resolve })
        }
        active--
    }, 60)

    // Burst of 5 triggers collapses into 1 run.
    for (let i = 0; i < 5; i++) {
        coalescer.schedule()
    }
    await new Promise(resolve => setTimeout(resolve, 90))
    expect(calls).toBe(1)
    expect(maxActive).toBe(1)

    // Duplicate automatic triggers while in-flight do not queue another run.
    coalescer.schedule()
    coalescer.schedule()
    releaseFirst?.()
    await new Promise(resolve => setTimeout(resolve, 80))
    expect(calls).toBe(1)

    // Manual reconnect runs once cleanly after previous run completed.
    coalescer.schedule({ immediate: true })
    await new Promise(resolve => setTimeout(resolve, 50))
    expect(calls).toBe(2)
    expect(maxActive).toBe(1)
    coalescer.dispose()
})
