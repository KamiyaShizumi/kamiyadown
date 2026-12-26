// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import { Route } from '../router'
import { checkLogin, GLOBAL_HAS_LOGIN } from '../mixin'
import { getFields, saveFields, getStartup, setStartup, StartupStatus } from './data'
import { appearance, setAppearance, Appearance } from '../theme'
import { Icon, IconName } from '../icons'
import { PageHeading, confirmAction } from '../view'
import { cleanLANStage, formatBinaryBytes, getLANStatus, LANInterface, LANStatus, revokeAllLANSessions, saveLANConfig } from '../lan/data'
import { isLANMode, logoutLANSession, WORKBENCH_CTX } from '../lan/workbench'
import {
    DEFAULT_DOWNLOAD_THREADS,
    describeLegacyThreads,
    DOWNLOAD_TIERS,
    findDownloadTier,
    GLOBAL_MEDIA_CONN_LIMIT,
    normalizeLoadedDownloadThreads,
} from './downloadTier'

const { a, button, dd, div, dl, dt, fieldset, h2, img, input, label, legend, p, span, form, select, option } = van.tags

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
    lanEnabled = van.state(false)
    lanBindIp = van.state('')
    lanPort = van.state('8099')
    lanUseTls = van.state(false)
    lanStageTtlHours = van.state('24')
    lanStageMaxMb = van.state('2048')
    lanClaimTtlMinutes = van.state('30')
    lanRunning = van.state(false)
    lanClaimBaseUrl = van.state('')
    lanTlsFingerprint = van.state('')
    lanInterfaces = van.state<LANInterface[]>([])
    lanStatus = van.state<LANStatus | null>(null)
    lanRefreshing = van.state(false)
    lanStagingBytes = van.state(0)
    lanStagingFiles = van.state(0)
    lanBusy = van.state(false)
    lanMessage = van.state('')
    lanError = van.state('')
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
                () => PageHeading(isLANMode() ? '会话与外观' : '设置', isLANMode() ? '当前设备会话状态与显示偏好；主机目录、网络、账号与自启仅限本机管理。' : '外观、保存位置、下载档位、局域网与启动偏好。'),
                div({ hidden: this.stopped },
                    () => isLANMode()
                        ? div({ class: 'settings-layout' },
                            van.tags.nav({ class: 'settings-nav', 'aria-label': '设置分组' },
                                a({ class: 'settings-nav-link', href: '#setting-appearance', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-appearance')?.scrollIntoView({ behavior: 'smooth' }) } }, '外观'),
                                a({ class: 'settings-nav-link', href: '#setting-session', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-session')?.scrollIntoView({ behavior: 'smooth' }) } }, '当前会话'),
                            ),
                            div({ class: 'settings-list' }, this.AppearanceSection(), this.LANSessionSection()),
                        )
                        : div({ class: 'settings-layout' },
                            van.tags.nav({ class: 'settings-nav', 'aria-label': '设置分组' },
                                a({ class: 'settings-nav-link', href: '#setting-appearance', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-appearance')?.scrollIntoView({ behavior: 'smooth' }) } }, '外观'),
                                a({ class: 'settings-nav-link', href: '#setting-download', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-download')?.scrollIntoView({ behavior: 'smooth' }) } }, '下载'),
                                a({ class: 'settings-nav-link', href: '#setting-danmaku', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-danmaku')?.scrollIntoView({ behavior: 'smooth' }) } }, '弹幕'),
                                a({ class: 'settings-nav-link', href: '#setting-lan', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-lan')?.scrollIntoView({ behavior: 'smooth' }) } }, '局域网托管'),
                                a({ class: 'settings-nav-link', href: '#setting-startup', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-startup')?.scrollIntoView({ behavior: 'smooth' }) } }, '启动'),
                                a({ class: 'settings-nav-link', href: '#setting-app', onclick: (e: Event) => { e.preventDefault(); document.getElementById('setting-app')?.scrollIntoView({ behavior: 'smooth' }) } }, '应用'),
                            ),
                            div({ class: 'settings-list' }, this.AppearanceSection(), this.DownloadSection(), this.DanmakuSection(), this.LANSection(), this.StartupSection(), this.AppSection()),
                        ),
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
        if (isLANMode()) {
            this.folderLoading.val = false
            this.startupLoading.val = false
            return
        }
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
                this.savedMaxConcurrent.val = this.maxConcurrent.val
                this.downloadThreads.val = normalizeLoadedDownloadThreads(fields.download_threads)
                this.savedDownloadThreads.val = this.downloadThreads.val
                this.danmakuOpacity.val = fields.danmaku_opacity || '0.8'
                this.danmakuArea.val = fields.danmaku_area || '0.5'
                this.danmakuFontScale.val = fields.danmaku_font_scale || '1'
                this.danmakuOverlap.val = fields.danmaku_overlap || 'smart'
            }).catch(error => { this.folderError.val = true; this.folderMessage.val = error.message })
                .finally(() => this.folderLoading.val = false),
            this.loadLAN(),
            this.loadStartup(),
        ])
    }

    private applyLANStatus(st: LANStatus, updateForm = true) {
        this.lanStatus.val = st
        this.lanInterfaces.val = st.interfaces || []
        this.lanRunning.val = st.running
        this.lanClaimBaseUrl.val = st.claimBaseUrl || ''
        this.lanTlsFingerprint.val = st.tlsFingerprint || ''
        this.lanStagingBytes.val = st.stagingBytes || 0
        this.lanStagingFiles.val = st.stagingFiles || 0
        if (updateForm) {
            this.lanEnabled.val = st.config.enabled
            this.lanBindIp.val = st.config.bindIp || this.lanBindIp.val || (st.interfaces?.[0]?.ip || '127.0.0.1')
            this.lanPort.val = String(st.config.port || 8099)
            this.lanUseTls.val = Boolean(st.config.useTls)
            this.lanStageTtlHours.val = String(st.config.stageTtlHours || 24)
            this.lanStageMaxMb.val = String(st.config.stageMaxMb || 2048)
            this.lanClaimTtlMinutes.val = String(st.config.claimTtlMinutes || 30)
        }
        if (st.lastError) this.lanError.val = st.lastError
    }

    async loadLAN(refresh = false) {
        if (refresh) this.lanRefreshing.val = true
        try {
            const st = await getLANStatus(refresh)
            if (st) this.applyLANStatus(st, !refresh)
        } finally {
            if (refresh) this.lanRefreshing.val = false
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

    DownloadSection() {
        return div({ id: 'setting-download', class: 'settings-section' }, h2('下载'),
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

    private formatUpdatedAt(iso?: string): string {
        if (!iso) return '未读取'
        const d = new Date(iso)
        if (Number.isNaN(d.getTime())) return iso
        return d.toLocaleTimeString('zh-CN', { hour12: false })
    }

    private formatInterfaceName(iface?: LANInterface): string {
        if (!iface) return '未知'
        if (iface.connectionType === 'loopback' || iface.loopback) return '本机回环'
        if (iface.connectionType === 'wifi') {
            return iface.networkName && iface.networkName !== '未知'
                ? `${iface.networkName}（${iface.name}）`
                : `未知（${iface.name}）`
        }
        const label = iface.networkName && iface.networkName !== '未知' ? iface.networkName : iface.name
        if (iface.description && iface.description !== label) {
            return `${label}（${iface.description}）`
        }
        return label || '未知'
    }

    private LANInfoPanel() {
        const infoRow = (key: string, value: () => string, mono = false) =>
            div({ class: 'lan-info-item' },
                dt({ class: 'lan-info-label' }, key),
                dd({ class: mono ? 'lan-info-value is-mono' : 'lan-info-value' }, value),
            )
        const activeIface = (): LANInterface | undefined => {
            const st = this.lanStatus.val
            if (!st) return undefined
            const targetIp = st.running && st.boundAddr ? st.boundAddr.split(':')[0] : this.lanBindIp.val
            return st.interfaces?.find(i => i.ip === targetIp) || st.activeInterface || st.interfaces?.[0]
        }
        return div({ class: 'lan-info-panel', 'aria-label': '本机局域网信息' },
            div({ class: 'lan-info-head' },
                div(
                    span({ class: 'setting-label' }, '本机局域网信息'),
                    p({ class: 'lan-info-meta' }, () => `仅本机管理页可见 · 最后更新：${this.formatUpdatedAt(this.lanStatus.val?.updatedAt)}`),
                ),
                button({
                    type: 'button',
                    class: 'btn btn-secondary btn-sm lan-refresh-btn',
                    disabled: this.lanRefreshing,
                    onclick: () => this.loadLAN(true),
                }, () => this.lanRefreshing.val ? '刷新中…' : '刷新状态'),
            ),
            dl({ class: 'lan-info-grid' },
                infoRow('监听状态', () => {
                    const st = this.lanStatus.val
                    if (!st) return '未读取'
                    if (st.running) return `已启用（运行中）`
                    return st.lastError ? `已关闭（${st.lastError}）` : '已关闭'
                }),
                infoRow('网卡 / 网络名称', () => this.formatInterfaceName(activeIface())),
                infoRow('MAC 地址', () => activeIface()?.macAddress || '未知', true),
                infoRow('本机 IPv4', () => activeIface()?.prefix || activeIface()?.ip || this.lanBindIp.val || '未知', true),
                infoRow('监听端口与连接地址', () => {
                    const st = this.lanStatus.val
                    if (st?.running && st.claimBaseUrl) {
                        return `端口 ${st.config.port} · ${st.claimBaseUrl}/claim`
                    }
                    return '未监听'
                }, true),
                infoRow('协商链路速率 (Link Speed)', () => activeIface()?.linkSpeedDisplay || '未知', true),
                infoRow('连接数与传输状态', () => {
                    const st = this.lanStatus.val
                    if (!st) return '未知'
                    return `连接 ${st.activeConnections ?? 0} · 传输 ${st.activeTransfers ?? 0}/${st.maxConcurrentTransfers ?? 6} · ${st.transferStatus || '未启用'}`
                }),
                infoRow('主机暂存空间', () => `${formatBinaryBytes(this.lanStagingBytes.val)}（${this.lanStagingFiles.val} 个文件）`),
                infoRow('直传主机内存缓冲', () => {
                    const st = this.lanStatus.val
                    const inUse = st?.directBufferInUseBytes ?? 0
                    const cap = st?.directBufferCapBytes || 96 * 1024 * 1024
                    return `${formatBinaryBytes(inUse)} / ${formatBinaryBytes(cap)}（纯内存硬上限 · 临时磁盘 0 B）`
                }, true),
            ),
        )
    }

    LANSessionSection() {
        return div({ id: 'setting-session', class: 'settings-section' }, h2('当前会话'),
            div({ class: 'setting-panel lan-session-panel' },
                p({ class: 'setting-description' }, () => `设备备注：${WORKBENCH_CTX.val.sessionLabel || '当前浏览器'} · 会话有效期至 ${WORKBENCH_CTX.val.expiresAt || '-'}`),
                p({ class: 'setting-description' }, '出于安全隔离，主机下载目录、局域网接口、登录凭据与开机自启仅限在主机本机操作。'),
                div({ class: 'lan-actions-row' },
                    a({ class: 'btn btn-secondary', href: '/claim' }, '打开跨设备领取页'),
                    button({
                        type: 'button',
                        class: 'btn btn-outline-danger lan-logout-btn',
                        onclick: async () => {
                            try {
                                await logoutLANSession()
                                location.hash = '#/work'
                                location.reload()
                            } catch (err) {
                                this.actionError.val = err instanceof Error ? err.message : '退出失败'
                            }
                        },
                    }, '退出当前会话'),
                ),
                p({ class: 'field-message text-danger', role: 'alert', hidden: () => !this.actionError.val }, this.actionError),
            ),
        )
    }

    private LANDiscoveryPanel() {
        const deviceTypeLabel: Record<string, string> = {
            mobile: '手机',
            tablet: '平板',
            desktop: '电脑',
            browser: '浏览器',
        }
        return div({ class: 'lan-discovery-panel', 'aria-label': '局域网设备发现与接收入口' },
            div({ class: 'lan-info-head' },
                div(
                    span({ class: 'setting-label' }, '局域网设备发现与接收入口'),
                    p({ class: 'lan-info-meta' }, '仅列出已主动打开本产品 /claim 接收页的同局域网浏览器会话，不会扫描网段或列出未运行本产品的普通硬件；发现仅表示在线可达，不代表固定配对、已授权或已保存。'),
                ),
                button({
                    type: 'button',
                    class: 'btn btn-secondary btn-sm lan-discovery-refresh-btn',
                    disabled: this.lanRefreshing,
                    onclick: () => this.loadLAN(true),
                }, () => this.lanRefreshing.val ? '刷新中…' : '刷新发现'),
            ),
            p({ class: 'lan-discovery-sd' }, () => {
                const sd = this.lanStatus.val?.serviceDiscovery
                if (!sd) return '可发现服务 (mDNS / DNS-SD)：未启用'
                const state = sd.active ? `已开启（${sd.serviceName || sd.serviceType}）` : '未开启'
                return `可发现服务 (mDNS / DNS-SD)：${state} · ${sd.reason}`
            }),
            () => {
                const st = this.lanStatus.val
                const wbUrl = st?.workbenchEntryUrl || (st?.claimBaseUrl ? `${st.claimBaseUrl}/` : '')
                const claimUrl = st?.claimEntryUrl || ''
                if (!this.lanRunning.val || !wbUrl) return ''
                const qrSrc = `/api/lan/qrcode?v=${encodeURIComponent(st?.updatedAt || wbUrl)}`
                return div({ class: 'lan-entry-box' },
                    img({ class: 'lan-entry-qr', src: qrSrc, alt: '局域网工作台二维码', width: 112, height: 112 }),
                    div({ class: 'lan-entry-copy' },
                        span({ class: 'setting-label' }, '完整工作台入口（直接打开即可解析下载，免安装、无固定配对）'),
                        p({ class: 'lan-entry-url is-mono' }, wbUrl),
                        claimUrl ? p({ class: 'lan-info-meta' }, `辅助跨设备领取码入口：${claimUrl}`) : '',
                        p({ class: 'lan-info-meta' }, `当前活动工作台会话：${st?.activeSessions ?? 0} 个 · 若 mDNS 不可用，请直接使用此二维码或地址打开。`),
                        div({ class: 'lan-actions-row' },
                            button({
                                type: 'button',
                                class: 'btn btn-outline-danger btn-sm lan-revoke-sessions-btn',
                                disabled: () => this.lanBusy.val || (st?.activeSessions ?? 0) === 0,
                                onclick: async () => {
                                    this.lanBusy.val = true
                                    try {
                                        const res = await revokeAllLANSessions()
                                        if (res.status) this.applyLANStatus(res.status, false)
                                        this.lanMessage.val = res.message
                                    } catch (err) {
                                        this.lanError.val = err instanceof Error ? err.message : '撤销会话失败'
                                    } finally {
                                        this.lanBusy.val = false
                                    }
                                },
                            }, '撤销全部局域网会话'),
                        ),
                    ),
                )
            },
            () => {
                const devices = this.lanStatus.val?.discoveredDevices || []
                if (!devices.length) {
                    return p({ class: 'lan-device-empty' }, '暂无在线接收页：请在同局域网设备浏览器扫描上方二维码或打开接收地址，开启「愿意接收」后将自动出现在此列表。')
                }
                return div({ class: 'lan-device-list' },
                    devices.map(dev => div({ class: 'lan-device-row', 'data-session-id': dev.sessionId },
                        div({ class: 'lan-device-main' },
                            span({ class: 'lan-device-name' }, dev.label),
                            span({ class: 'lan-device-tag' }, deviceTypeLabel[dev.deviceType] || '浏览器'),
                            span({ class: 'lan-device-ip is-mono' }, dev.remoteIp),
                        ),
                        div({ class: 'lan-device-meta' },
                            span({ class: `lan-device-badge ${dev.status === 'online' ? 'is-online' : 'is-stale'}` }, dev.status === 'online' ? '在线' : '失联'),
                            span({ class: 'lan-device-willing' }, dev.willing ? '愿意接收' : '暂不接收'),
                            span({ class: 'lan-device-time' }, `最近心跳 ${this.formatUpdatedAt(dev.lastSeen)}`),
                        ),
                    )),
                )
            },
        )
    }

    LANSection() {
        return div({ id: 'setting-lan', class: 'settings-section' }, h2('局域网托管'),
            form({ class: 'setting-panel', onsubmit: async event => {
                event.preventDefault()
                if (this.lanBusy.val) return
                this.lanBusy.val = true
                this.lanMessage.val = ''
                this.lanError.val = ''
                try {
                    const st = await saveLANConfig({
                        enabled: this.lanEnabled.val,
                        bindIp: this.lanBindIp.val,
                        port: Number(this.lanPort.val) || 8099,
                        useTls: this.lanUseTls.val,
                        stageTtlHours: Number(this.lanStageTtlHours.val) || 24,
                        stageMaxMb: Number(this.lanStageMaxMb.val) || 2048,
                        claimTtlMinutes: Number(this.lanClaimTtlMinutes.val) || 30,
                    })
                    this.applyLANStatus(st)
                    this.lanMessage.val = st.running
                        ? `局域网托管已开启：${st.claimBaseUrl}`
                        : '局域网托管已关闭，未监听任何局域网端口。'
                } catch (err) {
                    this.lanError.val = err instanceof Error ? err.message : '保存局域网设置失败'
                } finally {
                    this.lanBusy.val = false
                }
            } },
                div({ class: 'setting-row' },
                    div(
                        label({ for: 'lan-enabled-switch', class: 'setting-label' }, '启用局域网托管'),
                        p({ class: 'setting-description' }, '默认关闭。仅监听所选私网地址，仅暴露限时领取页面与文件传输接口，不开放公网或管理接口。'),
                    ),
                    input({
                        id: 'lan-enabled-switch',
                        type: 'checkbox',
                        role: 'switch',
                        class: 'form-check-input startup-switch',
                        checked: this.lanEnabled,
                        disabled: this.lanBusy,
                        onchange: event => { this.lanEnabled.val = (event.target as HTMLInputElement).checked },
                    }),
                ),
                div({ class: 'danmaku-settings-grid lan-settings-grid' },
                    div({ class: 'perf-field' },
                        label({ for: 'lan-bind-ip', class: 'setting-label' }, '绑定私网接口'),
                        () => select({
                            id: 'lan-bind-ip',
                            class: 'form-select',
                            value: this.lanBindIp,
                            disabled: this.lanBusy,
                            onchange: event => { this.lanBindIp.val = (event.target as HTMLSelectElement).value },
                        }, (this.lanInterfaces.val.length ? this.lanInterfaces.val : [{ name: 'Loopback', ip: '127.0.0.1', prefix: '127.0.0.1/8', loopback: true }]).map(it =>
                            option({ value: it.ip, selected: () => this.lanBindIp.val === it.ip }, it.loopback ? `${it.ip} (仅本机测试)` : `${it.ip} (${it.name})`),
                        )),
                    ),
                    div({ class: 'perf-field' },
                        label({ for: 'lan-port', class: 'setting-label' }, '局域网端口'),
                        input({
                            id: 'lan-port',
                            type: 'number',
                            min: 1024,
                            max: 65535,
                            class: 'form-control',
                            value: this.lanPort,
                            disabled: this.lanBusy,
                            oninput: event => { this.lanPort.val = (event.target as HTMLInputElement).value },
                        }),
                    ),
                    div({ class: 'perf-field' },
                        label({ for: 'lan-stage-ttl', class: 'setting-label' }, '暂存保留期限'),
                        select({
                            id: 'lan-stage-ttl',
                            class: 'form-select',
                            value: this.lanStageTtlHours,
                            disabled: this.lanBusy,
                            onchange: event => { this.lanStageTtlHours.val = (event.target as HTMLSelectElement).value },
                        }, option({ value: '1' }, '1 小时'), option({ value: '6' }, '6 小时'), option({ value: '24' }, '24 小时 (默认)'), option({ value: '72' }, '72 小时')),
                    ),
                    div({ class: 'perf-field' },
                        label({ for: 'lan-stage-max-mb', class: 'setting-label' }, '暂存磁盘上限 (MiB)'),
                        input({
                            id: 'lan-stage-max-mb',
                            type: 'number',
                            min: 1,
                            max: 102400,
                            class: 'form-control',
                            value: this.lanStageMaxMb,
                            disabled: this.lanBusy,
                            oninput: event => { this.lanStageMaxMb.val = (event.target as HTMLInputElement).value },
                        }),
                    ),
                ),
                div({ class: 'lan-tls-row' },
                    label({ class: 'danmaku-option-row', for: 'lan-use-tls' },
                        input({
                            id: 'lan-use-tls',
                            type: 'checkbox',
                            class: 'form-check-input',
                            checked: this.lanUseTls,
                            disabled: this.lanBusy,
                            onchange: event => { this.lanUseTls.val = (event.target as HTMLInputElement).checked },
                        }),
                        span('启用本地 HTTPS（自签名 TLS 证书）'),
                    ),
                ),
                div({ class: 'lan-actions-row' },
                    button({ class: 'btn btn-primary lan-save-btn', type: 'submit', disabled: this.lanBusy }, () => this.lanBusy.val ? '正在应用…' : '保存局域网设置'),
                    button({
                        class: 'btn btn-secondary lan-clean-expired-btn',
                        type: 'button',
                        disabled: this.lanBusy,
                        onclick: async () => {
                            this.lanBusy.val = true
                            this.lanError.val = ''
                            try {
                                const res = await cleanLANStage(0)
                                if (res.status) this.applyLANStatus(res.status)
                                this.lanMessage.val = res.message
                            } catch (err) {
                                this.lanError.val = err instanceof Error ? err.message : '清理失败'
                            } finally {
                                this.lanBusy.val = false
                            }
                        },
                    }, '清理过期暂存'),
                ),
                this.LANInfoPanel(),
                this.LANDiscoveryPanel(),
                p({ class: 'setting-description lan-status-summary', role: 'status' }, () => {
                    const base = this.lanRunning.val
                        ? `运行中：${this.lanClaimBaseUrl.val}${this.lanTlsFingerprint.val ? ` · TLS 指纹 ${this.lanTlsFingerprint.val.slice(0, 23)}…` : ''}`
                        : '当前状态：已关闭'
                    return `${base} · 暂存已用 ${formatBinaryBytes(this.lanStagingBytes.val)}（${this.lanStagingFiles.val} 个文件）`
                }),
                p({ class: () => `field-message ${this.lanError.val ? 'text-danger' : 'text-success'}`, role: 'status', hidden: () => !this.lanMessage.val && !this.lanError.val }, () => this.lanError.val || this.lanMessage.val),
            ),
        )
    }

    StartupSection() {
        return div({ id: 'setting-startup', class: 'settings-section' }, h2('启动'),
            div({ class: 'setting-panel' },
                div({ class: 'setting-row' },
                    div(label({ for: 'startup-switch', class: 'setting-label' }, '登录后后台自启（默认关闭）'),
                        p({ id: 'startup-help', class: 'setting-description' }, () => this.startup.val.scopeNote || '仅当前用户登录后在后台运行，严格按需开启，不等同于未登录开机即常驻。')),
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
        return div({ id: 'setting-app', class: 'settings-section' }, h2('应用'),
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
