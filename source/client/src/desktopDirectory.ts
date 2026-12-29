// SPDX-License-Identifier: AGPL-3.0-only
import { desktopChannel } from './desktopTransport'
export type DirectoryChoice = { status: 'selected'; path: string } | { status: 'cancelled' | 'busy' | 'unavailable' | 'error' }
export type DirectoryIPC = { postMessage: (message: { action: 'chooseDirectory' }) => Promise<unknown> }
export function nativeDirectoryIPC(host: unknown = globalThis): DirectoryIPC | undefined {
    return desktopChannel('directoryPicker', host)
}
export function absoluteDirectory(path: string): boolean {
    if (path.includes('\0')) return false
    if (path.startsWith('/') || /^[a-z]:[\\/]/i.test(path)) return true
    if (!path.startsWith('\\\\')) return false
    const parts = path.slice(2).split('\\')
    return parts.length >= 2 && !!parts[0] && !!parts[1] && !['?', '.'].includes(parts[0])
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
                if (typeof result.path !== 'string' || !absoluteDirectory(result.path)) return { status: 'error' }
                return { status: 'selected', path: result.path }
            }
            if (result.status === 'cancelled' || result.status === 'busy' || result.status === 'unavailable') return { status: result.status }
            return { status: 'error' }
        } catch { return { status: 'error' } }
        finally { this.pending = false }
    }
}
export const desktopDirectoryPicker = new DirectoryPicker()
