// SPDX-License-Identifier: AGPL-3.0-only
export type DirectoryChoice = { status: 'selected'; path: string } | { status: 'cancelled' | 'busy' | 'unavailable' | 'error' }
export type DirectoryIPC = { postMessage: (message: { action: 'chooseDirectory' }) => Promise<unknown> }
type Host = { webkit?: { messageHandlers?: { directoryPicker?: DirectoryIPC } } }
export function nativeDirectoryIPC(host: Host = globalThis as Host): DirectoryIPC | undefined {
    const ipc = host.webkit?.messageHandlers?.directoryPicker
    return typeof ipc?.postMessage === 'function' ? ipc : undefined
}
export class DirectoryPicker {
    private pending = false
    constructor(private provider: () => DirectoryIPC | undefined = nativeDirectoryIPC) {}
    get available() { return !!this.provider() }
    async pick(): Promise<DirectoryChoice> {
        if (this.pending) return { status: 'busy' }
        const ipc = this.provider()
        if (!ipc) return { status: 'unavailable' }
        this.pending = true
        try {
            const raw = await ipc.postMessage({ action: 'chooseDirectory' })
            if (!raw || typeof raw !== 'object') return { status: 'error' }
            const result = raw as Record<string, unknown>
            if (result.status === 'selected') {
                if (typeof result.path !== 'string' || !result.path.startsWith('/') || result.path.includes('\0')) return { status: 'error' }
                return { status: 'selected', path: result.path }
            }
            if (result.status === 'cancelled' || result.status === 'busy' || result.status === 'unavailable') return { status: result.status }
            return { status: 'error' }
        } catch { return { status: 'error' } }
        finally { this.pending = false }
    }
}
export const desktopDirectoryPicker = new DirectoryPicker()
