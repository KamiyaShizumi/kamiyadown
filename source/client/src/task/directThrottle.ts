export type DirectThrottleInput = {
    deliveryMode?: string
    status: string
    stageStatus?: string
    errorText?: string
    configuredConnections?: number
    effectiveConnections?: number
    throttleReason?: string
    cooldownUntil?: string
    directDualTrackAbort?: boolean
}

export type DirectCooldownState = 'cooling' | 'expired' | 'unknown'

export type DirectThrottleView = {
    isDirect429Abort: boolean
    whyStopped: string
    activeConnections: 0
    effectiveConnections: number
    configuredConnections: number
    cooldownState: DirectCooldownState
    remainingSeconds: number
    untilClock: string
    cooldownNotice: string
    nextStepNotice: string
    canManualDirectRetry: boolean
}

function formatClock(ms: number): string {
    const d = new Date(ms)
    const hh = String(d.getHours()).padStart(2, '0')
    const mm = String(d.getMinutes()).padStart(2, '0')
    const ss = String(d.getSeconds()).padStart(2, '0')
    return `${hh}:${mm}:${ss}`
}

function extractFallbackClock(errorText: string): string {
    const match = errorText.match(/请于\s*(\d{2}:\d{2}:\d{2})\s*后重试/)
    return match ? match[1] : ''
}

export function resolveDirectThrottleView(input: DirectThrottleInput, nowMs: number): DirectThrottleView {
    const isDirectInterrupted = input.deliveryMode === 'direct' && (input.status === 'error' || input.stageStatus === 'interrupted')
    const reason = (input.throttleReason || '').trim()
    const errText = (input.errorText || '').trim()
    const is429 = isDirectInterrupted && (
        Boolean(input.directDualTrackAbort) ||
        reason.includes('429') ||
        reason.includes('限流') ||
        errText.includes('源站限流已降为 1 路')
    )
    if (!is429) {
        return {
            isDirect429Abort: false,
            whyStopped: '',
            activeConnections: 0,
            effectiveConnections: 0,
            configuredConnections: 0,
            cooldownState: 'unknown',
            remainingSeconds: 0,
            untilClock: '',
            cooldownNotice: '',
            nextStepNotice: '',
            canManualDirectRetry: true,
        }
    }

    const effectiveConnections = input.effectiveConnections && input.effectiveConnections > 0 ? input.effectiveConnections : 1
    const configuredConnections = input.configuredConnections && input.configuredConnections > 0 ? input.configuredConnections : 0

    let cooldownState: DirectCooldownState = 'unknown'
    let remainingSeconds = 0
    let untilClock = ''
    const parsedUntil = input.cooldownUntil ? Date.parse(input.cooldownUntil) : NaN
    if (Number.isFinite(parsedUntil)) {
        untilClock = formatClock(parsedUntil)
        if (parsedUntil > nowMs) {
            cooldownState = 'cooling'
            remainingSeconds = Math.max(1, Math.ceil((parsedUntil - nowMs) / 1000))
        } else {
            cooldownState = 'expired'
        }
    } else {
        untilClock = extractFallbackClock(errText)
    }

    const cooldownNotice = cooldownState === 'cooling'
        ? `剩余冷却 ${remainingSeconds}s（预计至 ${untilClock}）；冷却期间不会自动重试或恢复，请勿反复发起直传。`
        : cooldownState === 'expired'
            ? `限流冷却已到期（${untilClock}），原任务不会自动恢复；请按下方选项手动处理。`
            : untilClock
                ? `已记录限流冷却截止时间为 ${untilClock}（当前无实时倒计时），原任务不会自动恢复；请按下方选项手动处理。`
                : '源站限流冷却时间已无实时记录，原任务不会自动恢复；请按下方选项手动处理。'

    return {
        isDirect429Abort: true,
        whyStopped: '同源双轨直传触发源站限流（HTTP 429），有效并发已降至 1 路，无法同时拉取音视频轨，已安全中断（主机未保留副本）。',
        activeConnections: 0,
        effectiveConnections,
        configuredConnections,
        cooldownState,
        remainingSeconds,
        untilClock,
        cooldownNotice,
        nextStepNotice: '下一步：可点击「改选主机暂存重新下载」（将新建一项主机暂存任务并可能重新拉取源站，不改动原任务模式、不自动重试、不重复入队）；或待冷却结束后手动重试直传。',
        canManualDirectRetry: cooldownState !== 'cooling',
    }
}
