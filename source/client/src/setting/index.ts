import van from 'vanjs-core'
import { Route } from '../router'
import { checkLogin, GLOBAL_HAS_LOGIN } from '../mixin'
import { getFields, saveFields, getStartup, setStartup, StartupStatus } from './data'
import { appearance, setAppearance, Appearance } from '../theme'
import { Icon, IconName } from '../icons'
import { PageHeading, confirmAction } from '../view'

const { a, button, div, fieldset, h2, input, label, legend, p, span, form, select, option } = van.tags

export type Fields = {
    download_folder: string
    max_concurrent_downloads?: string
    download_threads?: string
    danmaku_opacity?: string
    danmaku_area?: string
    danmaku_font_scale?: string
    danmaku_overlap?: string
}
export class SettingRoute {
    folder = van.state('')
    savedFolder = van.state('')
    folderBusy = van.state(false)
    folderLoading = van.state(true)
    folderMessage = van.state('')
    folderError = van.state(false)
    maxConcurrent = van.state('3')
    downloadThreads = van.state('6')
    perfBusy = van.state(false)
    perfMessage = van.state('')
    perfError = van.state(false)
    danmakuOpacity = van.state('0.8')
    danmakuArea = van.state('0.5')
    danmakuFontScale = van.state('1')
    danmakuOverlap = van.state('smart')
    danmakuBusy = van.state(false)
    danmakuMessage = van.state('')
    danmakuError = van.state(false)
    startup = van.state<StartupStatus>({ supported: false, enabled: false, otherCopy: false })
    startupBusy = van.state(false)
    startupChecked = van.state(false)
    startupLoading = van.state(true)
    startupError = van.state('')
    startupMessage = van.state('')
    actionBusy = van.state(false)
    actionError = van.state('')
    stopped = van.state(false)
    element: HTMLElement

    constructor() {
        this.element = Route({
            rule: 'setting',
            Loader: () => div({ class: 'settings-page' },
                PageHeading('设置', '外观、保存位置与应用偏好。'),
                div({ hidden: this.stopped },
                    div({ class: 'settings-list' }, this.AppearanceSection(), this.DownloadSection(), this.DanmakuSection(), this.StartupSection(), this.AppSection()),
                    p({ class: 'version-note' }, 'kamiyadown 2.3.0 · KamiyaShizumi'),
                ),
                div({ class: 'stopped-panel', hidden: () => !this.stopped.val, role: 'status' },
                    Icon('check'), h2('kamiyadown 已退出'), p('需要时，重新打开程序即可继续使用。'),
                ),
            ),
            onLoad: () => { checkLogin(false); this.load() },
        })
    }

    async load() {
        this.folderLoading.val = true
        this.startupLoading.val = true
        this.folderMessage.val = ''
        this.startupError.val = ''
        this.startupMessage.val = ''
        await Promise.allSettled([
            getFields().then(fields => {
                this.folder.val = fields.download_folder || ''
                this.savedFolder.val = this.folder.val
                this.maxConcurrent.val = fields.max_concurrent_downloads || '3'
                this.downloadThreads.val = fields.download_threads || '6'
                this.danmakuOpacity.val = fields.danmaku_opacity || '0.8'
                this.danmakuArea.val = fields.danmaku_area || '0.5'
                this.danmakuFontScale.val = fields.danmaku_font_scale || '1'
                this.danmakuOverlap.val = fields.danmaku_overlap || 'smart'
            }).catch(error => { this.folderError.val = true; this.folderMessage.val = error.message })
                .finally(() => this.folderLoading.val = false),
            this.loadStartup(),
        ])
    }

    async loadStartup() {
        this.startupLoading.val = true
        this.startupError.val = ''
        try { this.startup.val = await getStartup(); this.startupChecked.val = this.startup.val.enabled }
        catch (error) { this.startupError.val = error instanceof Error ? error.message : '无法读取自启设置' }
        finally { this.startupLoading.val = false }
    }

    AppearanceSection() {
        const choice = (value: Appearance, title: string, icon: IconName) => label({ class: 'appearance-option' },
            input({ type: 'radio', name: 'appearance', value, checked: () => appearance.val === value,
                oninput: () => setAppearance(value) }),
            span({ class: () => `appearance-preview preview-${value}` }, Icon(icon), span({ class: 'preview-window' }, span(), span(), span())),
            span({ class: 'appearance-label' }, title, span({ class: 'selected-check', hidden: () => appearance.val !== value }, Icon('check'))),
        )
        return div({ class: 'settings-section' },
            h2('外观'),
            fieldset({ class: 'appearance-panel' },
                legend({ class: 'visually-hidden' }, '选择界面外观'),
                div({ class: 'appearance-options' }, choice('system', '跟随系统', 'monitor'), choice('light', '浅色', 'sun'), choice('dark', '深色', 'moon')),
                p({ class: 'setting-description' }, '跟随系统时，外观会随系统的浅色和深色设置自动切换。'),
            ),
        )
    }

    DownloadSection() {
        return div({ class: 'settings-section' }, h2('下载'),
            form({ class: 'setting-panel', onsubmit: async event => {
                event.preventDefault()
                if (this.folderBusy.val || this.folderLoading.val) return
                const value = this.folder.val.trim()
                if (!value) { this.folderError.val = true; this.folderMessage.val = '请输入下载目录'; return }
                this.folderBusy.val = true
                this.folderMessage.val = ''
                try {
                    await saveFields([['download_folder', value]])
                    this.folder.val = value
                    this.savedFolder.val = value
                    this.folderError.val = false
                    this.folderMessage.val = '下载目录已保存，新任务将使用此目录。'
                } catch (error) {
                    this.folderError.val = true
                    this.folderMessage.val = error instanceof Error ? error.message : '保存失败，请重试'
                } finally { this.folderBusy.val = false }
            } },
                label({ for: 'download-folder', class: 'setting-label' }, '保存位置'),
                p({ id: 'folder-help', class: 'setting-description' }, '设置这台电脑上的文件夹路径，不存在的文件夹会自动创建。'),
                div({ class: 'folder-control' },
                    div({ class: 'folder-input-wrap' }, Icon('folder'), input({ id: 'download-folder', class: 'form-control',
                        value: this.folder, placeholder: () => this.folderLoading.val ? '正在读取…' : '输入下载文件夹的完整路径',
                        disabled: () => this.folderLoading.val || this.folderBusy.val,
                        'aria-describedby': 'folder-help folder-message', 'aria-invalid': () => this.folderError.val ? 'true' : 'false',
                        oninput: event => { this.folder.val = event.target.value; this.folderMessage.val = ''; this.folderError.val = false },
                    })),
                    button({ class: 'btn btn-primary', type: 'submit', disabled: () => this.folderLoading.val || this.folderBusy.val || this.folder.val === this.savedFolder.val },
                        () => this.folderBusy.val ? '正在保存…' : '保存',
                    ),
                ),
                p({ id: 'folder-message', class: () => `field-message ${this.folderError.val ? 'text-danger' : 'text-success'}`, role: 'status', hidden: () => !this.folderMessage.val }, this.folderMessage),
                button({ type: 'button', class: 'btn btn-link', hidden: () => !this.folderError.val, onclick: () => this.load() }, '重新读取设置'),
                div({ class: 'perf-settings' },
                    div({ class: 'perf-field' },
                        label({ for: 'max-concurrent', class: 'setting-label' }, '同时下载任务数'),
                        select({
                            id: 'max-concurrent', class: 'form-select', value: this.maxConcurrent, disabled: this.perfBusy,
                            onchange: async event => {
                                const val = event.target.value
                                this.maxConcurrent.val = val
                                this.perfBusy.val = true; this.perfMessage.val = ''; this.perfError.val = false
                                try {
                                    await saveFields([['max_concurrent_downloads', val]])
                                    this.perfMessage.val = '并发设置已保存并立即生效。'
                                } catch (error) {
                                    this.perfError.val = true
                                    this.perfMessage.val = error instanceof Error ? error.message : '保存失败'
                                } finally { this.perfBusy.val = false }
                            },
                        }, [1, 2, 3, 4, 5, 6, 8].map(n => option({ value: String(n) }, `${n} 个任务`))),
                    ),
                    div({ class: 'perf-field' },
                        label({ for: 'download-threads', class: 'setting-label' }, '单流并发连接数'),
                        select({
                            id: 'download-threads', class: 'form-select', value: this.downloadThreads, disabled: this.perfBusy,
                            onchange: async event => {
                                const val = event.target.value
                                this.downloadThreads.val = val
                                this.perfBusy.val = true; this.perfMessage.val = ''; this.perfError.val = false
                                try {
                                    await saveFields([['download_threads', val]])
                                    this.perfMessage.val = '线程设置已保存并立即生效。'
                                } catch (error) {
                                    this.perfError.val = true
                                    this.perfMessage.val = error instanceof Error ? error.message : '保存失败'
                                } finally { this.perfBusy.val = false }
                            },
                        }, [1, 2, 4, 6, 8, 12, 16].map(n => option({ value: String(n) }, n === 1 ? '1 线程 (单连接)' : `${n} 线程 (分段加速)`))),
                    ),
                ),
                p({ class: () => `field-message ${this.perfError.val ? 'text-danger' : 'text-success'}`, role: 'status', hidden: () => !this.perfMessage.val }, this.perfMessage),
            ),
        )
    }

    DanmakuSection() {
        const saveDanmakuField = async (key: string, val: string) => {
            this.danmakuBusy.val = true
            this.danmakuMessage.val = ''
            this.danmakuError.val = false
            try {
                await saveFields([[key, val]])
                this.danmakuMessage.val = '弹幕样式设置已保存，将应用于新下载任务。'
            } catch (error) {
                this.danmakuError.val = true
                this.danmakuMessage.val = error instanceof Error ? error.message : '保存失败'
            } finally {
                this.danmakuBusy.val = false
            }
        }
        return div({ class: 'settings-section' }, h2('弹幕'),
            div({ class: 'setting-panel' },
                p({ class: 'setting-description' }, '配置 ASS 弹幕封装的默认样式；Mode 7 与 BAS 高级弹幕始终按全屏坐标精准渲染。'),
                div({ class: 'danmaku-settings-grid' },
                    div({ class: 'perf-field' },
                        label({ for: 'danmaku-opacity', class: 'setting-label' }, '不透明度'),
                        select({
                            id: 'danmaku-opacity', class: 'form-select', value: this.danmakuOpacity, disabled: this.danmakuBusy,
                            onchange: event => {
                                const val = (event.target as HTMLSelectElement).value
                                this.danmakuOpacity.val = val
                                saveDanmakuField('danmaku_opacity', val)
                            },
                        }, option({ value: '1' }, '100% (不透明)'), option({ value: '0.8' }, '80% (默认)'), option({ value: '0.65' }, '65% (柔和)'), option({ value: '0.5' }, '50% (半透明)')),
                    ),
                    div({ class: 'perf-field' },
                        label({ for: 'danmaku-area', class: 'setting-label' }, '普通弹幕显示区域'),
                        select({
                            id: 'danmaku-area', class: 'form-select', value: this.danmakuArea, disabled: this.danmakuBusy,
                            onchange: event => {
                                const val = (event.target as HTMLSelectElement).value
                                this.danmakuArea.val = val
                                saveDanmakuField('danmaku_area', val)
                            },
                        }, option({ value: '1' }, '全屏 (100%)'), option({ value: '0.75' }, '3/4 屏 (75%)'), option({ value: '0.5' }, '半屏 (50%, 默认)'), option({ value: '0.25' }, '1/4 屏 (25%)')),
                    ),
                    div({ class: 'perf-field' },
                        label({ for: 'danmaku-font-scale', class: 'setting-label' }, '字号缩放'),
                        select({
                            id: 'danmaku-font-scale', class: 'form-select', value: this.danmakuFontScale, disabled: this.danmakuBusy,
                            onchange: event => {
                                const val = (event.target as HTMLSelectElement).value
                                this.danmakuFontScale.val = val
                                saveDanmakuField('danmaku_font_scale', val)
                            },
                        }, option({ value: '0.75' }, '0.75x (紧凑)'), option({ value: '1' }, '1.0x (标准)'), option({ value: '1.25' }, '1.25x (较大)'), option({ value: '1.5' }, '1.5x (大号)')),
                    ),
                    div({ class: 'perf-field' },
                        label({ for: 'danmaku-overlap', class: 'setting-label' }, '防重叠策略'),
                        select({
                            id: 'danmaku-overlap', class: 'form-select', value: this.danmakuOverlap, disabled: this.danmakuBusy,
                            onchange: event => {
                                const val = (event.target as HTMLSelectElement).value
                                this.danmakuOverlap.val = val
                                saveDanmakuField('danmaku_overlap', val)
                            },
                        }, option({ value: 'smart' }, '智能避让 (推荐)'), option({ value: 'overlap' }, '允许重叠 (保留全部)')),
                    ),
                ),
                p({ class: () => `field-message ${this.danmakuError.val ? 'text-danger' : 'text-success'}`, role: 'status', hidden: () => !this.danmakuMessage.val }, this.danmakuMessage),
            ),
        )
    }

    StartupSection() {
        return div({ class: 'settings-section' }, h2('启动'),
            div({ class: 'setting-panel' },
                div({ class: 'setting-row' },
                    div(label({ for: 'startup-switch', class: 'setting-label' }, '开机自启'),
                        p({ id: 'startup-help', class: 'setting-description' }, '登录 Windows 后在托盘中运行，不自动打开浏览器。')),
                    input({ id: 'startup-switch', type: 'checkbox', role: 'switch', class: 'form-check-input startup-switch',
                        checked: this.startupChecked,
                        disabled: () => this.startupLoading.val || this.startupBusy.val || !!this.startupError.val || !this.startup.val.supported,
                        'aria-describedby': 'startup-help startup-message',
                        'aria-busy': () => String(this.startupBusy.val),
                        onchange: async event => {
                            const enabled = event.target.checked
                            this.startupChecked.val = enabled
                            this.startupBusy.val = true
                            this.startupError.val = ''
                            this.startupMessage.val = '正在更新…'
                            try {
                                this.startup.val = await setStartup(enabled)
                                this.startupChecked.val = this.startup.val.enabled
                                this.startupMessage.val = enabled ? '已开启，下次登录 Windows 时生效。' : '已关闭开机自启。'
                            } catch (error) {
                                this.startupChecked.val = this.startup.val.enabled
                                this.startupError.val = error instanceof Error ? error.message : '更新失败，请重试'
                                this.startupMessage.val = ''
                            } finally { this.startupBusy.val = false }
                        },
                    }),
                ),
                p({ id: 'startup-message', class: () => `field-message ${this.startupError.val ? 'text-danger' : 'setting-description'}`, role: 'status' },
                    () => this.startupLoading.val ? '正在读取自启状态…' : this.startupError.val || this.startupMessage.val || this.startup.val.message || (this.startup.val.enabled ? '已开启' : '已关闭'),
                ),
                button({ class: 'btn btn-link', hidden: () => !this.startupError.val, onclick: () => this.loadStartup() }, '重试'),
            ),
        )
    }

    AppSection() {
        const action = async (logout: boolean) => {
            if (!await confirmAction(logout ? '退出哔哩哔哩登录？' : '退出 kamiyadown？', logout ? '下次下载前需要重新扫码登录。' : '正在下载的任务将中断。下次打开后可查看下载记录。', logout ? '退出登录' : '退出应用', true)) return
            this.actionBusy.val = true
            this.actionError.val = ''
            try {
                const response = await fetch(logout ? '/api/logout' : '/api/quit').then(r => r.json())
                if (!response.success) throw new Error(response.message)
                if (logout) { GLOBAL_HAS_LOGIN.val = false; location.href = '#/login'; location.reload() }
                else this.stopped.val = true
            } catch (error) { this.actionError.val = error instanceof Error ? error.message : '操作失败，请重试' }
            finally { this.actionBusy.val = false }
        }
        return div({ class: 'settings-section' }, h2('应用'),
            div({ class: 'setting-panel' },
                div({ class: 'setting-row' }, div(span({ class: 'setting-label' }, '哔哩哔哩账号'),
                    p({ class: 'setting-description' }, () => GLOBAL_HAS_LOGIN.val ? '已登录，可解析和下载账号有权访问的内容。' : '扫码登录后即可开始下载。')),
                    () => GLOBAL_HAS_LOGIN.val
                        ? button({ class: 'btn btn-secondary', disabled: this.actionBusy, onclick: () => action(true) }, '退出登录')
                        : a({ class: 'btn btn-secondary', href: '#/login' }, '去登录'),
                ),
                div({ class: 'setting-row app-exit-row' }, div(span({ class: 'setting-label' }, '退出应用'),
                    p({ class: 'setting-description' }, '关闭网页后，kamiyadown 仍会在托盘中继续运行。')),
                    button({ class: 'btn btn-outline-danger', disabled: this.actionBusy, onclick: () => action(false) }, '退出应用'),
                ),
                p({ class: 'field-message text-danger', role: 'alert', hidden: () => !this.actionError.val }, this.actionError),
            ),
        )
    }
}
export default () => new SettingRoute().element
