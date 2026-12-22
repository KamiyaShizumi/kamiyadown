import { test, expect } from '@playwright/test'
import { computeTransferOverview, OverviewTaskInput } from '../src/task/overview'

const baseTask = (overrides: Partial<OverviewTaskInput> & { id: number }): OverviewTaskInput => ({
    status: 'waiting',
    phase: '',
    speed: 0,
    received: 0,
    total: 0,
    known: false,
    deliveryMode: 'staged',
    stageStatus: '',
    queueHeld: false,
    ...overrides,
})

test('overview counts are mutually exclusive across staged, direct, held, waiting, ready, and failed', () => {
    const tasks: OverviewTaskInput[] = [
        baseTask({ id: 1, status: 'running', phase: 'video', speed: 2048, received: 1024, total: 5120, known: true }),
        baseTask({ id: 2, status: 'running', phase: 'merging', deliveryMode: 'staged' }),
        baseTask({ id: 3, status: 'waiting', deliveryMode: 'direct', stageStatus: 'awaiting_claim' }),
        baseTask({ id: 4, status: 'waiting', deliveryMode: 'staged', queueHeld: false }),
        baseTask({ id: 5, status: 'waiting', deliveryMode: 'staged', queueHeld: true }),
        baseTask({ id: 6, status: 'done', deliveryMode: 'staged', stageStatus: 'ready' }),
        baseTask({ id: 7, status: 'error' }),
        baseTask({ id: 8, status: 'canceled' }),
    ]

    const ov = computeTransferOverview(tasks, { syncState: 'synced', hasMore: false, isLAN: true })
    expect(ov.counts).toEqual({
        downloading: 1,
        processing: 2, // task 2 merging + task 3 direct awaiting_claim
        waiting: 1,
        held: 1,
        readyToSave: 1,
        failed: 1,
    })
    expect(ov.healthKind).toBe('active')
    expect(ov.sourceSpeedBps).toBe(2048)
    expect(ov.remainingText).toBe('4.0 KB')
    expect(ov.scopeText).toBe('仅统计本设备当前会话已加载 8 项')
})

test('overview handles known, partial-unknown, all-unknown, and idle remaining bytes honestly', () => {
    const partial = computeTransferOverview([
        baseTask({ id: 1, status: 'running', phase: 'video', speed: 1000, received: 512, total: 1536, known: true }),
        baseTask({ id: 2, status: 'running', phase: 'audio', speed: 500, received: 200, total: 0, known: false }),
    ], { syncState: 'synced', hasMore: false, isLAN: true })
    expect(partial.knownRemainingTasks).toBe(1)
    expect(partial.unknownRemainingTasks).toBe(1)
    expect(partial.remainingText).toBe('至少 1.0 KB + 1 项未知')

    const allUnknown = computeTransferOverview([
        baseTask({ id: 1, status: 'running', phase: 'video', speed: 100, received: 400, total: -1, known: false }),
        baseTask({ id: 2, status: 'running', phase: 'video', speed: 200, received: 100, total: 0, known: true }),
    ], { syncState: 'synced', hasMore: false, isLAN: true })
    expect(allUnknown.remainingText).toBe('体积未知（2 项）')
    expect(allUnknown.remainingText).not.toContain('0 B')

    const idle = computeTransferOverview([
        baseTask({ id: 1, status: 'done', deliveryMode: 'staged', stageStatus: 'ready' }),
    ], { syncState: 'synced', hasMore: false, isLAN: true })
    expect(idle.remainingText).toBe('—')
    expect(idle.healthKind).toBe('ready')
})

test('overview distinguishes stalled zero speed, held-only queue, attention, and idle', () => {
    const stalled = computeTransferOverview([
        baseTask({ id: 1, status: 'running', phase: 'video', speed: 0, received: 100, total: 1000, known: true }),
    ], { syncState: 'synced', hasMore: false, isLAN: true })
    expect(stalled.healthKind).toBe('stalled_zero')
    expect(stalled.healthBadge).toContain('未见速率')

    const heldOnly = computeTransferOverview([
        baseTask({ id: 1, status: 'waiting', queueHeld: true }),
    ], { syncState: 'synced', hasMore: false, isLAN: true })
    expect(heldOnly.healthKind).toBe('held_only')
    expect(heldOnly.healthBadge).toBe('队列已暂缓')
    expect(heldOnly.healthDetail).toContain('恢复排队')

    const attention = computeTransferOverview([
        baseTask({ id: 1, status: 'error' }),
    ], { syncState: 'synced', hasMore: false, isLAN: true })
    expect(attention.healthKind).toBe('attention')

    const empty = computeTransferOverview([], { syncState: 'synced', hasMore: false, isLAN: false })
    expect(empty.healthKind).toBe('idle')
    expect(empty.scopeText).toBe('已加载 0 项')
})

test('overview marks stale snapshots honestly and freezes live speed across offline/stale/syncing/unauthorized', () => {
    for (const syncState of ['offline', 'stale', 'syncing', 'unauthorized'] as const) {
        const ov = computeTransferOverview([
            baseTask({ id: 1, status: 'running', phase: 'video', speed: 999999, received: 100, total: 1000, known: true }),
        ], { syncState, hasMore: true, isLAN: true })
        expect(ov.isStale).toBe(true)
        expect(ov.healthKind).toBe('stale')
        expect(ov.sourceSpeedBps).toBe(0)
        expect(ov.sourceSpeedText).toContain('旧快照')
        expect(ov.remainingText).toContain('旧快照')
        expect(ov.scopeText).toContain('未含未加载历史页')
    }
})
