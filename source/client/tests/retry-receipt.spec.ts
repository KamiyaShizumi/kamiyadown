import { test, expect } from '@playwright/test'
import { parseSingleRetryReceipt, resolveTrackedRetryChild } from '../src/task/retryReceipt'

test('parseSingleRetryReceipt never falsely claims created when created is 0 or missing', () => {
    const created = parseSingleRetryReceipt(10, {
        created: 1,
        skippedDuplicate: 0,
        skippedNonError: 0,
        retryResults: [{ retryOf: 10, outcome: 'created', targetTaskId: 25, targetStatus: 'waiting' }],
    })
    expect(created.kind).toBe('created')
    expect(created.targetTaskId).toBe(25)
    expect(created.headline).toBe('已新建重试任务')

    const dupChild = parseSingleRetryReceipt(10, {
        created: 0,
        skippedDuplicate: 1,
        skippedNonError: 0,
        retryResults: [{ retryOf: 10, outcome: 'existing_retry', targetTaskId: 26, targetStatus: 'running' }],
    })
    expect(dupChild.kind).toBe('existing_retry')
    expect(dupChild.headline).toBe('已有重试任务，未重复新建')
    expect(dupChild.detail).toContain('#26')
    expect(dupChild.detail).toContain('正在下载')

    const alreadyDone = parseSingleRetryReceipt(10, {
        created: 0,
        skippedDuplicate: 1,
        skippedNonError: 0,
        retryResults: [{ retryOf: 10, outcome: 'existing_done', targetTaskId: 30, targetStatus: 'done', targetStageStatus: 'ready' }],
    })
    expect(alreadyDone.kind).toBe('existing_done')
    expect(alreadyDone.headline).toContain('无需重复下载')
    expect(alreadyDone.detail).toContain('主机暂存已就绪')

    const nonErr = parseSingleRetryReceipt(10, {
        created: 0,
        skippedDuplicate: 0,
        skippedNonError: 1,
        retryResults: [{ retryOf: 10, outcome: 'non_error', targetStatus: 'done' }],
    })
    expect(nonErr.kind).toBe('non_error')
    expect(nonErr.headline).toContain('非失败状态')

    const ownerMismatch = parseSingleRetryReceipt(10, {
        created: 0,
        skippedDuplicate: 0,
        skippedNonError: 1,
        retryResults: [{ retryOf: 10, outcome: 'owner_mismatch' }],
    })
    expect(ownerMismatch.kind).toBe('non_error')
    expect(ownerMismatch.targetTaskId).toBeUndefined()

    const fallbackDup = parseSingleRetryReceipt(10, { created: 0, skippedDuplicate: 1, skippedNonError: 0 })
    expect(fallbackDup.kind).toBe('existing_retry')
    expect(fallbackDup.headline).not.toContain('已新建')

    const ambiguous = parseSingleRetryReceipt(10, null)
    expect(ambiguous.kind).toBe('uncertain')
    expect(ambiguous.headline).toContain('无法确认')
})

test('resolveTrackedRetryChild matches strictly by retryOf or retryChildId, never by title', () => {
    const loaded = [
        { id: 10, status: 'error' },
        { id: 11, status: 'done', stageStatus: 'ready' }, // unrelated task with no retryOf
        { id: 12, retryOf: 10, status: 'running' },
    ]
    const tracked = resolveTrackedRetryChild({ id: 10 }, loaded)
    expect(tracked).toEqual({ targetTaskId: 12, status: 'running', stageStatus: undefined, inLoadedList: true })

    // No retryOf match in loaded list -> do NOT guess task 11
    expect(resolveTrackedRetryChild({ id: 99 }, loaded)).toBeNull()

    // Server-annotated retryChildId outside loaded page -> honest inLoadedList: false
    const outside = resolveTrackedRetryChild(
        { id: 50, retryChildId: 88, retryChildStatus: 'done', retryChildStageStatus: 'ready' },
        loaded,
    )
    expect(outside).toEqual({ targetTaskId: 88, status: 'done', stageStatus: 'ready', inLoadedList: false })
})
