// SPDX-License-Identifier: AGPL-3.0-only
import { desktopChannel } from './desktopTransport'
// Command destinations live in the frontend. Native menus never construct URLs.
export const desktopDestinations = {
    newDownload: { route: 'work', focus: '#video-url' },
    tasks: { route: 'task', focus: '.task-search' },
    settings: { route: 'setting', focus: '#download-folder' },
} as const
type Command = keyof typeof desktopDestinations
type Result = 'done' | 'busy' | 'blocked' | 'unavailable'
type Environment = {
    current: () => string
    loggedIn: () => boolean
    blocked: () => boolean
    navigate: (route: string, focus: string) => Promise<boolean>
    notify: (text: string) => void
}
type IPC = { postMessage: (message: { action: 'ready' }) => Promise<unknown> }
type Host = { webkit?: { messageHandlers?: { desktopNavigation?: IPC } }; kamiyadownNavigate?: (command: unknown) => Promise<Result>; addEventListener?: (name: string, listener: (event: Event) => void) => void }
const guards = new Map<string, () => boolean>()
export function registerDesktopGuard(route: string, canLeave: () => boolean) { guards.set(route, canLeave) }
export function nativeNavigationIPC(host: unknown = globalThis): IPC | undefined {
    return desktopChannel('desktopNavigation', host)
}
export class DesktopNavigator {
    private pending = false
    constructor(private env: Environment) {}
    async perform(command: unknown): Promise<Result> {
        if (typeof command !== 'string' || !Object.hasOwn(desktopDestinations, command)) return 'unavailable'
        if (this.pending) return 'busy'
        if (this.env.blocked() || guards.get(this.env.current())?.() === false) {
            this.env.notify('请先完成当前操作。')
            return 'busy'
        }
        if (command !== 'settings' && !this.env.loggedIn()) {
            this.env.notify('登录后可新建下载和查看任务。')
            return 'blocked'
        }
        this.pending = true
        try {
            const target = desktopDestinations[command as Command]
            if (await this.env.navigate(target.route, target.focus)) return 'done'
            this.env.notify('页面尚未就绪，请稍后重试。')
            return 'blocked'
        } catch {
            this.env.notify('暂时无法切换页面，请重新加载后重试。')
            return 'blocked'
        } finally { this.pending = false }
    }
}
export async function installDesktopNavigation(navigator: Pick<DesktopNavigator, 'perform'>, host: unknown = globalThis): Promise<boolean> {
    const ipc = nativeNavigationIPC(host)
    if (!ipc) return false
    const target = host as Host
    const handler = (command: unknown) => navigator.perform(command)
    target.kamiyadownNavigate = handler
    try {
        const reply = await ipc.postMessage({ action: 'ready' })
        if (reply && typeof reply === 'object' && (reply as { status?: string }).status === 'ready') {
            target.addEventListener?.('pageshow', event => {
                if (!(event as PageTransitionEvent).persisted) return
                void ipc.postMessage({ action: 'ready' }).catch(() => {})
            })
            return true
        }
    } catch { /* The native menu remains disabled until a verified ready message. */ }
    if (target.kamiyadownNavigate === handler) delete target.kamiyadownNavigate
    return false
}
