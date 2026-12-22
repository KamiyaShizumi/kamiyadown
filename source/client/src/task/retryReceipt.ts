import type { TaskStatus } from '../work/type'

export type CreateTaskRetryOutcome =
    | 'created'
    | 'existing_retry'
    | 'existing_active'
    | 'existing_done'
    | 'non_error'
    | 'not_found'
    | 'owner_mismatch'

export type CreateTaskRetryItemResult = {
    retryOf: number
    outcome: CreateTaskRetryOutcome
    targetTaskId?: number
    targetStatus?: TaskStatus | string
    targetStageStatus?: string
}

export type CreateTaskResponseData = {
    created?: number
    skippedDuplicate?: number
    skippedNonError?: number
    retryResults?: CreateTaskRetryItemResult[]
} | null | undefined

export type SingleRetryReceiptKind =
    | 'created'
    | 'existing_retry'
    | 'existing_done'
    | 'non_error'
    | 'uncertain'

export type SingleRetryReceipt = {
    kind: SingleRetryReceiptKind
    headline: string
    detail: string
    targetTaskId?: number
    targetStatus?: string
    targetStageStatus?: string
}

export type TrackedRetryTarget = {
    targetTaskId: number
    status?: string
    stageStatus?: string
    inLoadedList: boolean
}

export function formatRetryTargetStatus(status?: string, stageStatus?: string): string {
    switch (status) {
        case 'waiting':
            return '等待排队'
        case 'running':
            return '正在下载'
        case 'done':
            if (stageStatus === 'ready') return '已完成 · 主机暂存已就绪'
            if (stageStatus === 'expired' || stageStatus === 'cleaned') return '已完成 · 暂存已清理'
            return '已完成'
        case 'error':
            return '重试失败'
        case 'canceled':
            return '已取消'
        default:
            return '待同步'
    }
}

export function parseSingleRetryReceipt(
    sourceTaskId: number,
    payload: CreateTaskResponseData,
    overrideDeliveryMode?: 'staged' | 'direct' | 'local',
): SingleRetryReceipt {
    const item = payload?.retryResults?.find(r => r.retryOf === sourceTaskId)
    if (item) {
        const targetStatusLabel = item.targetStatus
            ? `当前状态：${formatRetryTargetStatus(item.targetStatus, item.targetStageStatus)}`
            : ''
        switch (item.outcome) {
            case 'created':
                return {
                    kind: 'created',
                    headline: overrideDeliveryMode === 'staged'
                        ? '已改选主机暂存并新建重试任务'
                        : overrideDeliveryMode === 'direct'
                            ? '已新建直传重试任务'
                            : '已新建重试任务',
                    detail: item.targetTaskId ? `任务 #${item.targetTaskId} 已加入队列。` : '新任务已加入队列。',
                    targetTaskId: item.targetTaskId,
                    targetStatus: item.targetStatus,
                    targetStageStatus: item.targetStageStatus,
                }
            case 'existing_retry':
                return {
                    kind: 'existing_retry',
                    headline: '已有重试任务，未重复新建',
                    detail: item.targetTaskId
                        ? `沿用重试任务 #${item.targetTaskId}${targetStatusLabel ? `（${targetStatusLabel}）` : ''}，未重复拉取。`
                        : '服务端检测到已有重试记录，未重复创建。',
                    targetTaskId: item.targetTaskId,
                    targetStatus: item.targetStatus,
                    targetStageStatus: item.targetStageStatus,
                }
            case 'existing_active':
                return {
                    kind: 'existing_retry',
                    headline: '队列中已有同类进行中任务，未重复新建',
                    detail: item.targetTaskId
                        ? `关联任务 #${item.targetTaskId}${targetStatusLabel ? `（${targetStatusLabel}）` : ''}，未重复拉取。`
                        : '服务端检测到相同配置的活跃任务，未重复创建。',
                    targetTaskId: item.targetTaskId,
                    targetStatus: item.targetStatus,
                    targetStageStatus: item.targetStageStatus,
                }
            case 'existing_done':
                return {
                    kind: 'existing_done',
                    headline: '已有同类已完成任务，无需重复下载',
                    detail: item.targetTaskId
                        ? `关联已完成任务 #${item.targetTaskId}${targetStatusLabel ? `（${targetStatusLabel}）` : ''}，未重新拉取。`
                        : '服务端已有相同配置的完成记录，未重新拉取。',
                    targetTaskId: item.targetTaskId,
                    targetStatus: item.targetStatus,
                    targetStageStatus: item.targetStageStatus,
                }
            case 'non_error':
                return {
                    kind: 'non_error',
                    headline: '原任务当前非失败状态，未新建重试',
                    detail: targetStatusLabel ? `${targetStatusLabel}，请刷新列表后确认。` : '请刷新列表确认原任务最新状态。',
                    targetTaskId: item.targetTaskId,
                    targetStatus: item.targetStatus,
                    targetStageStatus: item.targetStageStatus,
                }
            case 'not_found':
            case 'owner_mismatch':
                return {
                    kind: 'non_error',
                    headline: '原任务不可用或不属于当前会话，未新建重试',
                    detail: '未泄露或操作其他会话的任务。',
                }
        }
    }

    const created = payload?.created ?? 0
    const skippedDuplicate = payload?.skippedDuplicate ?? 0
    const skippedNonError = payload?.skippedNonError ?? 0

    if (created > 0) {
        return {
            kind: 'created',
            headline: overrideDeliveryMode === 'staged'
                ? '已改选主机暂存并新建重试任务'
                : '已新建重试任务',
            detail: '已收到服务端创建回执，正在同步任务状态。',
        }
    }
    if (created === 0 && skippedDuplicate > 0) {
        return {
            kind: 'existing_retry',
            headline: '已有重试或同类任务，未重复新建',
            detail: '服务端已按去重规则跳过本次请求，请刷新列表查看。',
        }
    }
    if (created === 0 && skippedNonError > 0) {
        return {
            kind: 'non_error',
            headline: '原任务当前非失败状态，未新建重试',
            detail: '服务端未新建任务，请刷新列表确认最新状态。',
        }
    }
    return {
        kind: 'uncertain',
        headline: '无法确认重试是否已新建',
        detail: '服务端回执缺少明确结果，请核对列表后再决定是否重试（服务端会自动去重）。',
    }
}

export function resolveTrackedRetryChild(
    parent: {
        id: number
        retryChildId?: number
        retryChildStatus?: string
        retryChildStageStatus?: string
    },
    loadedTasks: Array<{
        id: number
        retryOf?: number
        status: string
        stageStatus?: string
    }>,
    receipt?: SingleRetryReceipt | null,
): TrackedRetryTarget | null {
    let bestLoaded: { id: number; status: string; stageStatus?: string } | undefined
    for (const t of loadedTasks) {
        if (t.retryOf === parent.id) {
            if (!bestLoaded || t.id > bestLoaded.id) {
                bestLoaded = t
            }
        }
    }
    if (bestLoaded) {
        return {
            targetTaskId: bestLoaded.id,
            status: bestLoaded.status,
            stageStatus: bestLoaded.stageStatus,
            inLoadedList: true,
        }
    }

    const knownId =
        parent.retryChildId && parent.retryChildId > 0
            ? parent.retryChildId
            : receipt && receipt.kind !== 'uncertain' && receipt.kind !== 'non_error' && receipt.targetTaskId && receipt.targetTaskId > 0
                ? receipt.targetTaskId
                : 0
    if (knownId > 0) {
        const match = loadedTasks.find(t => t.id === knownId)
        if (match) {
            return {
                targetTaskId: match.id,
                status: match.status,
                stageStatus: match.stageStatus,
                inLoadedList: true,
            }
        }
        return {
            targetTaskId: knownId,
            status: parent.retryChildStatus || receipt?.targetStatus,
            stageStatus: parent.retryChildStageStatus || receipt?.targetStageStatus,
            inLoadedList: false,
        }
    }
    return null
}
