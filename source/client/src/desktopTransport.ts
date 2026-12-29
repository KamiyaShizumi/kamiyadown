// SPDX-License-Identifier: AGPL-3.0-only
type Channel = 'directoryPicker' | 'desktopNavigation' | 'appearance'
type IPC = { postMessage: (message: unknown) => Promise<unknown> }
type Host = {
    webkit?: { messageHandlers?: Partial<Record<Channel, IPC>> }
    kamiyadownDesktopBridge?: { platform: string; version: number; request: (channel: Channel, body: unknown) => Promise<unknown> }
}
export function desktopChannel(channel: Channel, host: unknown = globalThis): IPC | undefined {
    if (!host || !['directoryPicker', 'desktopNavigation', 'appearance'].includes(channel)) return undefined
    try {
        const native = host as Host
        const wk = native.webkit?.messageHandlers?.[channel]
        if (typeof wk?.postMessage === 'function') return wk
        const bridge = native.kamiyadownDesktopBridge
        if (bridge?.platform === 'windows' && bridge.version === 1 && typeof bridge.request === 'function') {
            return { postMessage: body => bridge.request(channel, body) }
        }
    } catch { return undefined }
    return undefined
}
