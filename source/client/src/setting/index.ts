// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import { Route, nowHash } from '../router'
import { desktopDirectoryPicker } from '../desktopDirectory'
import { nativeNavigationIPC, registerDesktopGuard } from '../desktopNavigation'
import { checkLogin, GLOBAL_HAS_LOGIN } from '../mixin'
import { getFields, saveFields, getHealth, getStartup, setStartup, FFmpegStatus, StartupStatus } from './data'
import { appearance, setAppearance, Appearance } from '../theme'
import { Icon, IconName } from '../icons'
import { PageHeading, confirmAction } from '../view'
import {
    DEFAULT_DOWNLOAD_THREADS,
    describeLegacyThreads,
    DOWNLOAD_TIERS,
    findDownloadTier,
    GLOBAL_MEDIA_CONN_LIMIT,
    normalizeLoadedDownloadThreads,
} from './downloadTier'

const { a, button, div, fieldset, h2, input, label, legend, p, span, form, select, option } = van.tags

export type Fields = {
    download_folder: string
    ffmpeg_path?: string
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
    folderChoosing = van.state(false)
    folderLoading = van.state(true)
    folderMessage = van.state('')
    folderError = van.state(false)
    ffmpegPath = van.state('')
    savedFFmpegPath = van.state('')
    ffmpegStatus = van.state<FFmpegStatus | null>(null)
    ffmpegBusy = van.state(false)
    ffmpegLoading = van.state(true)
    ffmpegMessage = van.state('')
    ffmpegError = van.state(false)
    maxConcurrent = van.state('3')
    savedMaxConcurrent = van.state('3')
    downloadThreads = van.state(DEFAULT_DOWNLOAD_THREADS)
    savedDownloadThreads = van.state(DEFAULT_DOWNLOAD_THREADS)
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
        registerDesktopGuard('setting', () => !this.stopped.val && !this.folderChoosing.val && !this.folderLoading.val &&
            !this.folderBusy.val && !this.ffmpegBusy.val && !this.ffmpegLoading.val && !this.perfBusy.val &&
            !this.danmakuBusy.val && !this.startupBusy.val && !this.actionBusy.val)
        this.element = Route({
            rule: 'setting',
            Loader: () => div({ class: 'settings-page' },
                PageHeading('设置', '外观、保存位置、下载档位、弹幕、外部 FFmpeg 与启动偏好。'),
                div({ hidden: this.stopped },
                    div({ class: 'settings-layout' },
                        van.tags.nav({ class: 'settings-nav', 'aria-label': '设置分组' },
                            a({ class: 'settings-nav-link', href: '#setting-appearance', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-appearance')?.scrollIntoView({ behavior: 'smooth' }) } }, '外观'),
                            a({ class: 'settings-nav-link', href: '#setting-download', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-download')?.scrollIntoView({ behavior: 'smooth' }) } }, '下载'),
                            a({ class: 'settings-nav-link', href: '#setting-danmaku', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-danmaku')?.scrollIntoView({ behavior: 'smooth' }) } }, '弹幕'),
                            a({ class: 'settings-nav-link', href: '#setting-ffmpeg', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-ffmpeg')?.scrollIntoView({ behavior: 'smooth' }) } }, '外部 FFmpeg'),
                            a({ class: 'settings-nav-link', href: '#setting-startup', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-startup')?.scrollIntoView({ behavior: 'smooth' }) } }, '启动'),
                            a({ class: 'settings-nav-link', href: '#setting-app', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-app')?.scrollIntoView({ behavior: 'smooth' }) } }, '应用'),
                        ),
                        div({ class: 'settings-list' }, this.AppearanceSection(), this.DownloadSection(), this.DanmakuSection(), this.FFmpegSection(), this.StartupSection(), this.AppSection()),
                    ),
                    p({ class: 'version-note' }, 'kamiyadown 2.4.0  KamiyaShizumi'),
                ),
                div({ class: 'stopped-panel', hidden: () => !this.stopped.val, role: 'status' },
                    Icon('check'), h2('kamiyadown 已退出'), p('需要时，重新打开程序即可继续使用。'),
                ),
            ),
            onLoad: () => { checkLogin(false); if (!nativeNavigationIPC() || !this.hasPendingEdits()) return this.load() },
        })
    }

    hasPendingEdits() {
        return this.folder.val !== this.savedFolder.val || this.ffmpegPath.val !== this.savedFFmpegPath.val
    }

    async load() {
        this.folderLoading.val = true
        this.ffmpegLoading.val = true
        this.startupLoading.val = true
        this.folderMessage.val = ''
        this.ffmpegMessage.val = ''
        this.startupError.val = ''
        this.startupMessage.val = ''
        await Promise.allSettled([
            getFields().then(fields => {
                this.folder.val = fields.download_folder || ''
                this.savedFolder.val = this.folder.val
                this.ffmpegPath.val = fields.ffmpeg_path || ''
                this.savedFFmpegPath.val = this.ffmpegPath.val
                this.maxConcurrent.val = fields.max_concurrent_downloads || '3'
                this.savedMaxConcurrent.val = this.maxConcurrent.val
                this.downloadThreads.val = normalizeLoadedDownloadThreads(fields.download_threads)
                this.savedDownloadThreads.val = this.downloadThreads.val
                this.danmakuOpacity.val = fields.danmaku_opacity || '0.8'
                this.danmakuArea.val = fields.danmaku_area || '0.5'
                this.danmakuFontScale.val = fields.danmaku_font_scale || '1'
                this.danmakuOverlap.val = fields.danmaku_overlap || 'smart'
            }).catch(error => { this.folderError.val = true; this.folderMessage.val = error.message })
                .finally(() => this.folderLoading.val = false),
            this.loadFFmpegStatus(),
            this.loadStartup(),
        ])
    }

    async loadFFmpegStatus() {
        this.ffmpegLoading.val = true
        try {
            const health = await getHealth()
            if (health?.ffmpeg) {
                this.ffmpegStatus.val = health.ffmpeg
                if (!this.savedFFmpegPath.val && health.ffmpeg.configuredPath) {
                    this.ffmpegPath.val = health.ffmpeg.configuredPath
                    this.savedFFmpegPath.val = health.ffmpeg.configuredPath
                }
            }
        } catch {
            // Health probe failure leaves previous state intact.
        } finally {
            this.ffmpegLoading.val = false
        }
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
        return div({ id: 'setting-appearance', class: 'settings-section' },
            h2('外观'),
            fieldset({ class: 'appearance-panel' },
                legend({ class: 'visually-hidden' }, '选择界面外观'),
                div({ class: 'appearance-options' }, choice('system', '跟随系统', 'monitor'), choice('light', '浅色', 'sun'), choice('dark', '深色', 'moon')),
                p({ class: 'setting-description' }, '跟随系统时，外观会随系统的浅色和深色设置自动切换。'),
            ),
        )
    }

    async chooseDownloadFolder() {
        if (this.folderLoading.val || this.folderBusy.val || this.folderChoosing.val) return
        const previous = this.folder.val
        this.folderChoosing.val = true
        try {
            const result = await desktopDirectoryPicker.pick()
            if (nowHash().split('/')[0] !== 'setting' || this.folder.val !== previous) return
            if (result.status === 'selected') {
                this.folder.val = result.path
                this.folderError.val = false
                this.folderMessage.val = result.path === this.savedFolder.val ? '已选择当前保存位置。' : '已选择文件夹，点击“保存”后生效。'
            } else if (result.status === 'error' || result.status === 'unavailable') {
                this.folderError.val = true
                this.folderMessage.val = '未能选择文件夹，请重试或输入完整路径。'
            } else if (result.status === 'busy') {
                this.folderMessage.val = '请先完成当前目录选择。'
            }
        } finally { this.folderChoosing.val = false }
    }
    DownloadSection() {
        return div({ id: 'setting-download', class: 'settings-section' }, h2('下载'),
            form({ class: 'setting-panel', onsubmit: async event => {
                event.preventDefault()
                if (this.folderBusy.val || this.folderLoading.val || this.folderChoosing.val) return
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
                div({ class: `folder-control ${desktopDirectoryPicker.available ? 'directory-picker-control' : ''}` },
                    div({ class: 'folder-input-wrap' }, Icon('folder'), input({ id: 'download-folder', class: 'form-control',
                        value: this.folder, placeholder: () => this.folderLoading.val ? '正在读取…' : '输入下载文件夹的完整路径',
                        disabled: () => this.folderLoading.val || this.folderBusy.val || this.folderChoosing.val,
                        'aria-describedby': 'folder-help folder-message', 'aria-invalid': () => this.folderError.val ? 'true' : 'false',
                        oninput: event => { this.folder.val = event.target.value; this.folderMessage.val = ''; this.folderError.val = false },
                    })),
                    button({ class: 'btn btn-secondary native-directory-picker', type: 'button', hidden: !desktopDirectoryPicker.available,
                        disabled: () => this.folderLoading.val || this.folderBusy.val || this.folderChoosing.val,
                        onclick: () => this.chooseDownloadFolder() }, () => this.folderChoosing.val ? '正在选择…' : '选择文件夹…'),
                    button({ class: 'btn btn-primary', type: 'submit', disabled: () => this.folderLoading.val || this.folderBusy.val || this.folderChoosing.val || this.folder.val === this.savedFolder.val },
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
                                const prev = this.savedMaxConcurrent.val
                                const val = event.target.value
                                this.maxConcurrent.val = val
                                this.perfBusy.val = true; this.perfMessage.val = ''; this.perfError.val = false
                                try {
                                    await saveFields([['max_concurrent_downloads', val]])
                                    this.savedMaxConcurrent.val = val
                                    this.perfMessage.val = '同时下载任务数已保存并立即生效。'
                                } catch (error) {
                                    this.maxConcurrent.val = prev
                                    this.perfError.val = true
                                    this.perfMessage.val = error instanceof Error ? error.message : '保存失败，已恢复原设置'
                                } finally { this.perfBusy.val = false }
                            },
                        }, [1, 2, 3, 4, 5, 6, 8].map(n => option({ value: String(n) }, `${n} 个任务`))),
                        p({ class: 'setting-description' }, '控制同时运行的任务数，与单个任务的下载速度档位相互独立。'),
                    ),
                    div({ class: 'perf-field download-tier-field' },
                        span({ class: 'setting-label', id: 'download-tier-label' }, '下载速度档位'),
                        div({
                            class: 'download-tier-group',
                            role: 'radiogroup',
                            'aria-labelledby': 'download-tier-label',
                        }, DOWNLOAD_TIERS.map(tier => button({
                            type: 'button',
                            role: 'radio',
                            'data-tier-value': tier.value,
                            'aria-checked': () => this.downloadThreads.val === tier.value ? 'true' : 'false',
                            class: () => `btn download-tier-btn ${this.downloadThreads.val === tier.value ? 'is-selected' : ''}`,
                            disabled: this.perfBusy,
                            onclick: async () => {
                                if (this.perfBusy.val) return
                                const prev = this.savedDownloadThreads.val
                                this.downloadThreads.val = tier.value
                                this.perfBusy.val = true; this.perfMessage.val = ''; this.perfError.val = false
                                try {
                                    await saveFields([['download_threads', tier.value]])
                                    this.savedDownloadThreads.val = tier.value
                                    this.perfMessage.val = `已保存为「${tier.label}」（${tier.detail}），仅对未开始的新任务生效。`
                                } catch (error) {
                                    this.downloadThreads.val = prev
                                    this.perfError.val = true
                                    this.perfMessage.val = error instanceof Error ? `保存失败，已恢复原设置：${error.message}` : '保存失败，已恢复原设置'
                                } finally { this.perfBusy.val = false }
                            },
                        },
                            span({ class: 'download-tier-name' }, tier.label),
                            span({ class: 'download-tier-meta' }, tier.detail),
                        ))),
                        () => {
                            const legacyNote = describeLegacyThreads(this.downloadThreads.val)
                            return legacyNote ? p({ class: 'download-tier-legacy-note', role: 'status' }, legacyNote) : ''
                        },
                        p({ class: 'setting-description download-tier-help' },
                            () => {
                                const cur = findDownloadTier(this.downloadThreads.val)
                                const curText = cur ? `当前「${cur.label}」单任务合计上限 ${cur.connections} 连接。` : `当前旧值单任务合计上限 ${this.downloadThreads.val} 连接。`
                                return `${curText}多任务共享全局上限 ${GLOBAL_MEDIA_CONN_LIMIT} 连接；源站不支持分段或缺少强 ETag 时会自动回退单流，连接数越多不保证实际越快。仅调整网络连接并发，不改变画质、音质与编码。`
                            },
                        ),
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
        return div({ id: 'setting-danmaku', class: 'settings-section' }, h2('弹幕'),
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

    FFmpegSection() {
        const savePath = async (value: string) => {
            if (this.ffmpegBusy.val) return
            this.ffmpegBusy.val = true
            this.ffmpegMessage.val = ''
            this.ffmpegError.val = false
            try {
                await saveFields([['ffmpeg_path', value]])
                this.ffmpegPath.val = value
                this.savedFFmpegPath.val = value
                await this.loadFFmpegStatus()
                this.ffmpegMessage.val = value ? '外部 FFmpeg 路径已保存。' : '已清除自定义路径，改为自动检测外部 FFmpeg。'
            } catch (error) {
                this.ffmpegError.val = true
                this.ffmpegMessage.val = error instanceof Error ? error.message : '保存失败，请重试'
            } finally {
                this.ffmpegBusy.val = false
            }
        }
        return div({ id: 'setting-ffmpeg', class: 'settings-section' }, h2('外部 FFmpeg'),
            form({ class: 'setting-panel', onsubmit: async event => {
                event.preventDefault()
                await savePath(this.ffmpegPath.val.trim())
            } },
                p({ class: 'setting-description' }, '本应用不内置 FFmpeg。请安装外部 FFmpeg 用于无损音视频合并与弹幕封装；若未在系统 PATH 中找到，可在此手动指定可执行文件路径。'),
                p({ class: () => `field-message ${this.ffmpegStatus.val?.available ? 'text-success' : 'text-danger'}`, role: 'status' }, () => {
                    if (this.ffmpegLoading.val) return '正在检测外部 FFmpeg…'
                    const st = this.ffmpegStatus.val
                    if (!st) return '尚未读取外部 FFmpeg 状态'
                    if (st.available) return `已检测到外部 FFmpeg：${st.path || '可用'}`
                    return `未检测到外部 FFmpeg。${st.guidance || ''}`
                }),
                label({ for: 'ffmpeg-path-input', class: 'setting-label' }, '自定义 FFmpeg 路径（可选）'),
                div({ class: 'folder-control' },
                    div({ class: 'folder-input-wrap' }, Icon('settings'), input({
                        id: 'ffmpeg-path-input',
                        class: 'form-control',
                        value: this.ffmpegPath,
                        placeholder: '留空则自动从系统 PATH 或常见安装位置查找',
                        disabled: this.ffmpegBusy,
                        oninput: event => { this.ffmpegPath.val = event.target.value; this.ffmpegMessage.val = ''; this.ffmpegError.val = false },
                    })),
                    button({ class: 'btn btn-primary', type: 'submit', disabled: () => this.ffmpegBusy.val || this.ffmpegPath.val === this.savedFFmpegPath.val },
                        () => this.ffmpegBusy.val ? '正在保存…' : '保存',
                    ),
                ),
                div({ class: 'connection-actions' },
                    button({ type: 'button', class: 'btn btn-secondary btn-sm', disabled: this.ffmpegBusy, onclick: () => savePath('') }, '恢复自动检测'),
                    button({ type: 'button', class: 'btn btn-secondary btn-sm', disabled: this.ffmpegLoading, onclick: () => this.loadFFmpegStatus() }, '重新检测'),
                ),
                p({ id: 'ffmpeg-message', class: () => `field-message ${this.ffmpegError.val ? 'text-danger' : 'text-success'}`, role: 'status', hidden: () => !this.ffmpegMessage.val }, this.ffmpegMessage),
            ),
        )
    }

    StartupSection() {
        return div({ id: 'setting-startup', class: 'settings-section' }, h2('启动'),
            div({ class: 'setting-panel' },
                div({ class: 'setting-row' },
                    div(label({ for: 'startup-switch', class: 'setting-label' }, '登录后自动启动（默认关闭）'),
                        p({ id: 'startup-help', class: 'setting-description' }, () => nativeNavigationIPC() ? '登录此设备后自动启动应用，默认关闭。' : this.startup.val.scopeNote || '仅当前用户登录后在后台运行，默认关闭。')),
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
                                this.startupMessage.val = enabled ? '已开启，下次登录此设备时生效。' : '已关闭开机自启。'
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
        return div({ id: 'setting-app', class: 'settings-section' }, h2('应用'),
            div({ class: 'setting-panel' },
                div({ class: 'setting-row' }, div(span({ class: 'setting-label' }, '哔哩哔哩账号'),
                    p({ class: 'setting-description' }, () => GLOBAL_HAS_LOGIN.val ? '已登录，可解析和下载账号有权访问的内容。' : '扫码登录后即可开始下载。')),
                    () => GLOBAL_HAS_LOGIN.val
                        ? button({ class: 'btn btn-secondary', disabled: this.actionBusy, onclick: () => action(true) }, '退出登录')
                        : a({ class: 'btn btn-secondary', href: '#/login' }, '去登录'),
                ),
                div({ class: 'setting-row app-exit-row' }, div(span({ class: 'setting-label' }, '退出应用'),
                    p({ class: 'setting-description' }, '退出应用会停止当前任务。')),
                    button({ class: 'btn btn-outline-danger', disabled: this.actionBusy, onclick: () => action(false) }, '退出应用'),
                ),
                p({ class: 'field-message text-danger', role: 'alert', hidden: () => !this.actionError.val }, this.actionError),
            ),
        )
    }
}
export default () => new SettingRoute().element
