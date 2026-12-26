// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van, { State } from 'vanjs-core'
import { VanComponent, formatSeconds } from '../../mixin'
import { PageInParseResult, PlayInfo } from '../type'
import { WorkRoute } from '..'
import { createTask, getPlayInfo } from '../data'
import { goto } from '../../router'
import { DestinationLine, notify } from '../../view'
import { destinationText } from '../../destination'
import { getFields } from '../../setting/data'
import PQueue from 'p-queue'
import { Icon } from '../../icons'
import {
    AudioPreference,
    ContainerMode,
    estimateSizeBytes,
    getAvailableBadges,
    getFormatLabel,
    resolveOutputExt,
    selectAudio,
    selectVideo,
} from '../media'
import { formatBytes } from '../../task/transfer'
import {
    buildMultiTrackSpec,
    extractMultiTrackCatalog,
    MultiTrackCatalog,
} from '../multitrack'
import {
    checkDirectModeEligibility,
    checkStagingSpace,
    DeliveryMode,
    DIRECT_BUFFER_CHUNK_KIB,
    DIRECT_BUFFER_GLOBAL_CAP_MIB,
    DIRECT_BUFFER_TIERS,
    DirectBufferTier,
    getLANStatus,
    StagingSpaceAssessment,
} from '../../lan/data'
import { isLANMode, WORKBENCH_CTX } from '../../lan/workbench'

const { button, details, div, fieldset, h2, h3, input, legend, select, option, label, p, span, summary, ul, li } = van.tags

type Option = {
    workRoute: WorkRoute
}

const codecMap: Record<12 | 7 | 13, string> = {
    12: 'HEVC (hev1)',
    7: 'AVC (avc1)',
    13: 'AV1 (av01)',
}

export class ParseModalComp implements VanComponent {
    element: HTMLElement

    totalCount: State<number>
    finishCount = van.state(0)

    abortControllers: AbortController[] = []

    previousFocus?: HTMLElement

    currentController?: AbortController

    allPlayInfo: State<{
        page: PageInParseResult
        info: PlayInfo | null
        selected: State<boolean>
        formatIndex: State<number>
        selection?: State<ReturnType<ParseModalComp['resolveItemSelection']>>
    }[]> = van.state([])

    /** 该属性用于在点击“开始下载”按钮后使按钮变为禁用状态，防止多次点击 */
    downloadBtnDisabled = van.state(false)

    /** 下载类型：audio 仅音频，video 仅视频，merge 音视频合并 */
    downloadType = van.state<'audio' | 'video' | 'merge'>('merge')

    /** 优先视频编码格式：12 hev1, 7 avc1, 13 av01 */
    preferredCodec = van.state<12 | 7 | 13>(12)
    /** 音频偏好：hires 优先 Hi-Res 无损，dolby 优先杜比全景声，aac 标准最高音质 */
    audioPreference = van.state<AudioPreference>('hires')
    /** 输出容器格式 */
    containerMode = van.state<ContainerMode>('auto')
    /** 是否包含弹幕（MKV 软封装 danmaku 轨 / MP4 外挂同名 .ass） */
    includeDanmaku = van.state<boolean>((() => {
        try { return localStorage.getItem('kamiyadown.includeDanmaku') === '1' } catch { return false }
    })())
    /** 仅 MKV 多轨封装模式（默认关闭，保持普通任务行为不变） */
    multiTrackEnabled = van.state(false)
    mtVideoKeys = van.state<Set<string>>(new Set())
    mtAudioKeys = van.state<Set<string>>(new Set())
    mtSubKeys = van.state<Set<string>>(new Set())
    mtDefaultVideo = van.state('')
    mtDefaultAudio = van.state('')
    mtDefaultSub = van.state('')
    mtCatalog = van.derive<MultiTrackCatalog | null>(() => {
        const first = this.allPlayInfo.val.find(item => item.selected.val && item.info)?.info
        if (!first) return null
        return extractMultiTrackCatalog(first)
    })
    /** 交付方式：local 本机保存 | staged 主机暂存（LAN 默认） | direct 直传 */
    deliveryMode = van.state<DeliveryMode>('local')
    /** 直传主机纯内存缓冲档位：small 4 MiB | medium 16 MiB（默认） | large 48 MiB */
    directBufferTier = van.state<DirectBufferTier>('medium')
    lanRunning = van.state(false)
    hostFolder = van.state('')
    stagingSpace = van.state<StagingSpaceAssessment | null>(null)
    stagingSpaceLoading = van.state(false)
    stagingSpaceError = van.state('')
    private deliveryModeTouched = false
    private spaceCheckGen = 0
    private spaceCheckTimer?: ReturnType<typeof setTimeout>
    private spaceCheckAbort?: AbortController
    directEligibility = van.derive(() => {
        if (this.multiTrackEnabled.val) {
            return { ok: false, reason: '直传模式暂不支持多轨 MKV 封装，请改选「主机暂存」或「本机保存」。', suggestMkv: false, notice: '' }
        }
        const wantDanmaku = this.downloadType.val !== 'audio' && this.includeDanmaku.val
        return checkDirectModeEligibility(this.downloadType.val, this.containerMode.val, wantDanmaku)
    })

    errorList: State<string[]> = van.state([])
    downloadError = van.state('')
    parseGeneration = 0

    constructor(public option: Option) {
        this.totalCount = van.derive(() => option.workRoute.selectedPages.val.length)
        const allFinish = van.derive(() => this.totalCount.val == this.finishCount.val)
        this.element = div({ class: 'modal fade download-dialog', tabIndex: -1, 'aria-label': '选择画质与下载方式' },
            div({ class: 'modal-dialog' }, div({ class: 'modal-content' },
                div({ class: 'modal-header' },
                    div(h2({ class: 'modal-title' }, '下载选项'), p({ class: 'modal-subtitle' }, () => allFinish.val ? '选择要保存的内容和格式。' : '正在获取可下载的媒体…')),
                    button({ class: 'btn-close', 'data-bs-dismiss': 'modal', 'aria-label': '关闭下载选项' }, Icon('close')),
                ),
                div({ class: 'modal-body' },
                    this.ParseProgress(),
                    div({ class: 'parse-errors', role: 'alert', hidden: () => !this.errorList.val.length || !allFinish.val },
                        p(() => `${this.errorList.val.length} 项解析失败`), () => ul(this.errorList.val.map(message => li(message))),
                    ),
                    this.StreamBadges(),
                    div({ class: 'download-layout', hidden: () => !allFinish.val }, this.ListGroup(), this.OptionsPanel()),
                    p({ class: 'field-message text-danger', role: 'alert', hidden: () => !this.downloadError.val }, this.downloadError),
                ),
                this.ModalFooter(),
            )),
        )

        this.element.addEventListener('hidden.bs.modal', () => {
            this.parseGeneration++
            this.spaceCheckGen++
            clearTimeout(this.spaceCheckTimer)
            this.spaceCheckAbort?.abort()
            this.stagingSpace.val = null
            this.stagingSpaceLoading.val = false
            this.stagingSpaceError.val = ''
            this.allPlayInfo.val = []
            this.finishCount.val = this.totalCount.val
            for (const controller of this.abortControllers) {
                controller.abort()
            }
            this.abortControllers = []
            if (this.previousFocus?.getClientRects().length) this.previousFocus.focus()
            this.previousFocus = undefined
        })

        this.element.addEventListener('show.bs.modal', () => {
            this.previousFocus = document.activeElement as HTMLElement
            this.start()
        })
    }

    /** 开始解析 */
    async start() {
        const version = ++this.parseGeneration
        this.finishCount.val = 0
        this.errorList.val = []
        this.downloadError.val = ''
        this.deliveryModeTouched = false
        if (isLANMode()) {
            this.lanRunning.val = true
            this.deliveryMode.val = 'staged'
            this.hostFolder.val = ''
        } else {
            getFields().then(f => {
                if (version === this.parseGeneration) this.hostFolder.val = f.download_folder || ''
            }).catch(() => {})
            getLANStatus().then(st => {
                if (version !== this.parseGeneration) return
                const running = Boolean(st?.running)
                this.lanRunning.val = running
                if (this.deliveryModeTouched) return
                if (running) {
                    this.deliveryMode.val = 'staged'
                } else {
                    this.deliveryMode.val = 'local'
                }
            })
        }
        const collected: {
            page: PageInParseResult
            info: PlayInfo | null
            selected: State<boolean>
            formatIndex: State<number>
            selection: State<ReturnType<ParseModalComp['resolveItemSelection']>>
        }[] = []
        const errors: string[] = []
        const queue = new PQueue({ concurrency: 10 })
        for (const page of this.option.workRoute.selectedPages.val) {
            queue.add(async () => {
                if (version !== this.parseGeneration) return
                const controller = new AbortController()
                this.abortControllers.push(controller)
                const playInfo = await getPlayInfo(page.bvid, page.cid, controller, page.epid || 0)
                if (version !== this.parseGeneration) return
                if (!playInfo.dash?.video?.length) throw new Error('当前视频没有可用的下载地址，请稍后重试。')
                playInfo.accept_quality = [...new Set(playInfo.dash.video.map(video => video.id))].sort((a, b) => b - a)
                const formatIndex = van.state(0)
                const selection = van.derive(() => this.resolveItemSelection({ info: playInfo, formatIndex }))
                collected.push({
                    page,
                    info: playInfo,
                    selected: van.state(true),
                    formatIndex,
                    selection,
                })
                this.finishCount.val++
            }).catch(error => {
                if (version !== this.parseGeneration) return
                this.finishCount.val++
                const badgeNotNum = !page.badge.match(/^\d+$/)
                errors.push(`${page.part}${badgeNotNum ? ` - ${page.badge}` : ''}：${error instanceof Error ? error.message : '请稍后重试'}`)
            })
        }
        await queue.onIdle()
        if (version !== this.parseGeneration) return
        collected.sort((a, b) => a.page.page - b.page.page)
        this.allPlayInfo.val = collected
        if (errors.length) this.errorList.val = errors
        this.multiTrackEnabled.val = false
        this.resetMultiTrackDefaults()
        this.scheduleStagingSpaceCheck()
    }

    private resetMultiTrackDefaults() {
        const cat = this.mtCatalog.val
        if (!cat) {
            this.mtVideoKeys.val = new Set()
            this.mtAudioKeys.val = new Set()
            this.mtSubKeys.val = new Set()
            this.mtDefaultVideo.val = ''
            this.mtDefaultAudio.val = ''
            this.mtDefaultSub.val = ''
            return
        }
        const vSel = cat.videos.length ? new Set([cat.videos[0].key]) : new Set<string>()
        const aSel = cat.audios.length ? new Set([cat.audios[0].key]) : new Set<string>()
        this.mtVideoKeys.val = vSel
        this.mtAudioKeys.val = aSel
        this.mtSubKeys.val = new Set()
        this.mtDefaultVideo.val = cat.videos[0]?.key || ''
        this.mtDefaultAudio.val = cat.audios[0]?.key || ''
        this.mtDefaultSub.val = ''
    }

    private scheduleStagingSpaceCheck(immediate = false) {
        clearTimeout(this.spaceCheckTimer)
        if (!this.lanRunning.val || this.deliveryMode.val !== 'staged') {
            this.spaceCheckGen++
            this.spaceCheckAbort?.abort()
            this.stagingSpace.val = null
            this.stagingSpaceLoading.val = false
            this.stagingSpaceError.val = ''
            return
        }
        const run = () => { void this.refreshStagingSpace() }
        if (immediate) {
            run()
            return
        }
        this.spaceCheckTimer = setTimeout(run, 120)
    }

    private async refreshStagingSpace() {
        if (!this.lanRunning.val || this.deliveryMode.val !== 'staged') return
        const selectedItems = this.allPlayInfo.val.filter(item => item.selected.val && item.info)
        if (!selectedItems.length) {
            this.stagingSpace.val = null
            this.stagingSpaceLoading.val = false
            this.stagingSpaceError.val = ''
            return
        }
        const gen = ++this.spaceCheckGen
        this.spaceCheckAbort?.abort()
        const controller = new AbortController()
        this.spaceCheckAbort = controller
        this.stagingSpaceLoading.val = true
        this.stagingSpaceError.val = ''
        const payload = selectedItems.map(item => {
            const sel = item.selection ? item.selection.val : this.resolveItemSelection({ info: item.info!, formatIndex: item.formatIndex })
            return {
                estimatedBytes: sel.estimatedBytes > 0 ? sel.estimatedBytes : 0,
                downloadType: this.downloadType.val,
                outputExt: sel.outputExt,
                includeDanmaku: sel.wantDanmaku,
            }
        })
        try {
            const res = await checkStagingSpace(payload, controller.signal)
            if (gen !== this.spaceCheckGen) return
            this.stagingSpace.val = res
        } catch (err) {
            if (gen !== this.spaceCheckGen) return
            if (err instanceof Error && err.name === 'AbortError') return
            this.stagingSpace.val = {
                status: 'unknown',
                statusLabel: '暂时无法估算',
                sizeBasis: 'unknown',
                sizeBasisLabel: '未知',
                estimatedOutputBytes: payload.reduce((acc, p) => acc + (p.estimatedBytes || 0), 0),
                requiredPeakBytes: 0,
                canSubmit: true,
                directEligible: this.directEligibility.val.ok,
                summary: '暂时无法检查主机空间，将允许降级提交。',
                nextStep: '写入途中若空间不足，任务会中止并仅释放本任务临时占用，不会删除已有文件。',
            }
            this.stagingSpaceError.val = err instanceof Error ? err.message : ''
        } finally {
            if (gen === this.spaceCheckGen) this.stagingSpaceLoading.val = false
        }
    }

    async download() {
        if (this.downloadBtnDisabled.val) return
        const selectedPlayInfos = this.allPlayInfo.val.filter(info => info.selected.val)
        if (!selectedPlayInfos.length) return
        const workRoute = this.option.workRoute
        this.downloadBtnDisabled.val = true
        this.downloadError.val = ''
        try {
            await createTask(selectedPlayInfos.map(info => {
                const badgeNotNum = !info.page.badge.match(/^\d+$/)
                const isVideoMode = workRoute.videoInfoCardMode.val == 'video'
                const cardTitle = workRoute.videoInfoCardData.val.title
                const owner = workRoute.videoInfoCardData.val.staff.length > 0
                    ? workRoute.videoInfoCardData.val.staff[0].split('[')[0].trim()
                    : workRoute.videoInfoCardData.val.owner.name.trim()
                const formatId = info.info!.accept_quality[info.formatIndex.val]
                const formatLabel = getFormatLabel(info.info!, formatId)

                const activeVideoInfo = this.downloadType.val === 'audio'
                    ? { video: '', backupUrls: [] as string[], width: 0, height: 0, codecs: '', frameRate: '', bandwidth: 0, label: '' }
                    : selectVideo(info.info!, formatId, this.preferredCodec.val)

                const activeAudioInfo = this.downloadType.val === 'video'
                    ? { audio: '', backupUrls: [] as string[], id: 0, codecs: '', bandwidth: 0, label: '' }
                    : selectAudio(info.info!, this.audioPreference.val)

                const wantDanmaku = this.downloadType.val !== 'audio' && this.includeDanmaku.val
                const outputExt = resolveOutputExt(this.downloadType.val, this.containerMode.val, activeAudioInfo.codecs, wantDanmaku)
                const streamParts: string[] = []
                if (activeVideoInfo.label) streamParts.push(activeVideoInfo.label)
                if (activeAudioInfo.label) streamParts.push(activeAudioInfo.label)
                streamParts.push(outputExt.slice(1).toUpperCase())
                if (wantDanmaku) streamParts.push(outputExt === '.mkv' ? '含弹幕' : '外挂 ASS')

                const pagesLength = workRoute.videoInfoCardData.val.pages.length
                if (this.multiTrackEnabled.val && info.info) {
                    const cat = extractMultiTrackCatalog(info.info)
                    const mtSpec = buildMultiTrackSpec(
                        cat,
                        this.mtVideoKeys.val,
                        this.mtAudioKeys.val,
                        this.mtSubKeys.val,
                        this.mtDefaultVideo.val,
                        this.mtDefaultAudio.val,
                        this.mtDefaultSub.val,
                    )
                    if (!mtSpec.tracks.some(tr => tr.kind === 'video' || tr.kind === 'audio')) {
                        throw new Error('多轨 MKV 至少需要选择 1 条视频或音频轨')
                    }
                    const defV = mtSpec.tracks.find(tr => tr.kind === 'video' && tr.default) || mtSpec.tracks.find(tr => tr.kind === 'video')
                    const defA = mtSpec.tracks.find(tr => tr.kind === 'audio' && tr.default) || mtSpec.tracks.find(tr => tr.kind === 'audio')
                    const vCount = mtSpec.tracks.filter(tr => tr.kind === 'video').length
                    const aCount = mtSpec.tracks.filter(tr => tr.kind === 'audio').length
                    const sCount = mtSpec.tracks.filter(tr => tr.kind === 'subtitle').length
                    const wantDm = vCount > 0 && this.includeDanmaku.val
                    const mtParts: string[] = [`多轨 MKV`]
                    if (vCount) mtParts.push(`${vCount}视频`)
                    if (aCount) mtParts.push(`${aCount}音频`)
                    if (sCount) mtParts.push(`${sCount}字幕`)
                    if (wantDm) mtParts.push('含弹幕')
                    return {
                        bvid: info.page.bvid,
                        cid: info.page.cid,
                        cover: workRoute.videoInfoCardData.val.cover,
                        title: [
                            pagesLength == 1 ? workRoute.allSection.val[workRoute.sectionTabsActiveIndex.val].title : `[${cardTitle.trim()}]`,
                            workRoute.sectionPages.val.length == 1 ? '' : `[${info.page.badge.trim()}]`,
                            info.page.part.trim(),
                            '[多轨MKV]',
                        ].filter(p => p).join(' '),
                        format: defV?.format || formatId,
                        owner,
                        audio: defA?.url || '',
                        video: defV?.url || '',
                        audioBackupUrls: defA?.backupUrls || [],
                        videoBackupUrls: defV?.backupUrls || [],
                        audioCodec: defA?.codec || '',
                        audioLabel: defA?.label || '',
                        audioBitrate: defA?.bandwidth || 0,
                        videoCodec: defV?.codec || '',
                        videoLabel: defV?.label || '',
                        videoBitrate: defV?.bandwidth || 0,
                        outputExt: '.mkv',
                        streamInfo: mtParts.join(' · '),
                        includeDanmaku: wantDm,
                        videoWidth: defV?.width || 0,
                        videoHeight: defV?.height || 0,
                        epid: info.page.epid || 0,
                        multiTrack: mtSpec,
                        ...(this.deliveryMode.val !== 'local' ? { deliveryMode: this.deliveryMode.val } : {}),
                        duration: info.info!.dash.duration,
                        downloadType: defV && defA ? 'merge' : defV ? 'video' : 'audio',
                    }
                }
                return {
                    bvid: info.page.bvid,
                    cid: info.page.cid,
                    cover: workRoute.videoInfoCardData.val.cover,
                    title: (badgeNotNum
                        ? [
                            info.page.part.trim(),
                            `[${info.page.badge.trim()}]`,
                            `[${cardTitle.trim()}]`,
                            `[${formatLabel}]`,
                            `[${formatSeconds(info.info!.dash.duration)}]`,
                        ]
                        : [
                            pagesLength == 1 ? workRoute.allSection.val[workRoute.sectionTabsActiveIndex.val].title : `[${cardTitle.trim()}]`,
                            workRoute.sectionPages.val.length == 1 ? '' : `[${info.page.badge.trim()}]`,
                            info.page.part.trim(),
                            isVideoMode ? `[${owner}]` : '',
                            `[${formatLabel}]`,
                            `[${formatSeconds(info.info!.dash.duration)}]`,
                        ]).filter(p => p).join(' '),
                    format: formatId,
                    owner,
                    audio: activeAudioInfo.audio,
                    video: activeVideoInfo.video,
                    audioBackupUrls: activeAudioInfo.backupUrls,
                    videoBackupUrls: activeVideoInfo.backupUrls,
                    audioCodec: activeAudioInfo.codecs,
                    audioLabel: activeAudioInfo.label,
                    audioBitrate: activeAudioInfo.bandwidth,
                    videoCodec: activeVideoInfo.codecs,
                    videoLabel: activeVideoInfo.label,
                    videoBitrate: activeVideoInfo.bandwidth,
                    outputExt,
                    streamInfo: streamParts.join(' · '),
                    includeDanmaku: wantDanmaku,
                    videoWidth: activeVideoInfo.width,
                    videoHeight: activeVideoInfo.height,
                    epid: info.page.epid || 0,
                    ...(this.deliveryMode.val !== 'local' ? { deliveryMode: this.deliveryMode.val } : {}),
                    ...(this.deliveryMode.val === 'direct' ? { directBufferTier: this.directBufferTier.val } : {}),
                    ...(estimateSizeBytes(info.info!.dash.duration || 0, activeVideoInfo.bandwidth, activeAudioInfo.bandwidth, outputExt) > 0
                        ? { estimatedBytes: estimateSizeBytes(info.info!.dash.duration || 0, activeVideoInfo.bandwidth, activeAudioInfo.bandwidth, outputExt) }
                        : {}),
                    duration: info.info!.dash.duration,
                    downloadType: this.downloadType.val,
                }
            }))
            workRoute.parseModal.hide()
            notify(`已添加 ${selectedPlayInfos.length} 项，可在任务队列查看`)
            goto('task')
        } catch (error) {
            this.downloadError.val = error instanceof Error ? error.message : '无法添加下载，请重试。'
        } finally {
            this.downloadBtnDisabled.val = false
        }
    }

    StreamBadges() {
        return () => {
            if (this.totalCount.val !== this.finishCount.val) return ''
            const badges = new Set<string>()
            for (const item of this.allPlayInfo.val) {
                for (const b of getAvailableBadges(item.info)) badges.add(b)
            }
            if (!badges.size) return ''
            return div({ class: 'stream-badges', 'aria-label': '探测到的高规格流' },
                span({ class: 'stream-badges-label' }, '可用高规格流：'),
                [...badges].map(label => span({ class: 'stream-badge' }, label)),
            )
        }
    }

    ParseProgress() {
        const percent = () => this.totalCount.val ? Math.round(this.finishCount.val / this.totalCount.val * 100) : 0
        return div({ class: 'parse-progress', hidden: () => this.totalCount.val === this.finishCount.val },
            p(() => `正在解析，剩余 ${this.totalCount.val - this.finishCount.val} 项`),
            div({ class: 'parse-progress-track', role: 'progressbar', 'aria-label': '获取下载选项进度', 'aria-valuemin': 0, 'aria-valuemax': 100, 'aria-valuenow': percent },
                div({ style: () => `transform: scaleX(${percent() / 100})` })),
        )
    }

    private resolveItemSelection(item: { info: PlayInfo; formatIndex: State<number> }) {
        const mode = this.downloadType.val
        const codec = this.preferredCodec.val
        const audioPref = this.audioPreference.val
        const container = this.containerMode.val
        const fmtIdx = item.formatIndex.val

        let vWidth = 0
        let vHeight = 0
        let vFrameRate = ''
        let vCodecs = ''
        let vBw = 0
        if (mode !== 'audio') {
            try {
                const v = selectVideo(item.info, item.info.accept_quality[fmtIdx], codec)
                vWidth = v.width
                vHeight = v.height
                vFrameRate = v.frameRate
                vCodecs = v.codecs
                vBw = v.bandwidth
            } catch {}
        }

        let aLabel = ''
        let aCodecs = ''
        let aBw = 0
        if (mode !== 'video') {
            try {
                const a = selectAudio(item.info, audioPref)
                aLabel = a.label
                aCodecs = a.codecs
                aBw = a.bandwidth
            } catch {}
        }

        const wantDanmaku = mode !== 'audio' && this.includeDanmaku.val
        const outputExt = resolveOutputExt(mode, container, aCodecs, wantDanmaku)
        const estimatedBytes = estimateSizeBytes(item.info.dash.duration || 0, vBw, aBw, outputExt)
        return { vWidth, vHeight, vFrameRate, vCodecs, aLabel, outputExt, wantDanmaku, estimatedBytes }
    }

    private formatPreviewMeta(item: { info: PlayInfo | null; formatIndex: State<number>; selection?: State<ReturnType<ParseModalComp['resolveItemSelection']>> }): string {
        if (!item.info) return ''
        const sel = item.selection ? item.selection.val : this.resolveItemSelection({ info: item.info, formatIndex: item.formatIndex })
        const parts: string[] = []
        if (sel.vWidth && sel.vHeight) {
            parts.push(`${sel.vWidth}×${sel.vHeight}${sel.vFrameRate ? ` ${Math.round(Number.parseFloat(sel.vFrameRate))}fps` : ''}`)
        }
        if (sel.vCodecs) parts.push(sel.vCodecs.split('.')[0])
        if (sel.aLabel) parts.push(sel.aLabel)
        parts.push(sel.outputExt.slice(1).toUpperCase())
        if (sel.wantDanmaku) parts.push(sel.outputExt === '.mkv' ? '含弹幕' : '外挂 ASS 弹幕')
        if (sel.estimatedBytes > 0) parts.push(`约 ${formatBytes(sel.estimatedBytes)}`)
        return parts.join(' · ')
    }

    ListGroup() {
        return () => div({ class: 'download-item-list' },
            h3({ class: 'modal-section-heading' }, '1. 选择内容与清晰度'),
            this.allPlayInfo.val.filter(item => item.info).map(item =>
                div({ class: 'download-option-row' },
                    div({ class: 'download-item-main' },
                        label({ class: 'download-item-label' },
                            input({ class: 'form-check-input', type: 'checkbox', checked: item.selected, oninput: event => { item.selected.val = event.target.checked; this.scheduleStagingSpaceCheck() } }),
                            span((item.page.badge.match(/^\d+$/) ? `${item.page.badge}. ` : '') + (item.page.part || item.page.badge)),
                        ),
                        p({ class: 'download-item-spec' }, () => this.formatPreviewMeta(item)),
                    ),
                    select({
                        class: 'form-select quality-select',
                        'aria-label': `画质：${item.page.part || item.page.badge}`,
                        hidden: () => this.downloadType.val === 'audio',
                        value: item.formatIndex,
                        oninput: event => { item.formatIndex.val = Number(event.target.value); this.scheduleStagingSpaceCheck() },
                        onchange: event => { item.formatIndex.val = Number(event.target.value); this.scheduleStagingSpaceCheck() },
                    }, item.info!.accept_quality.map((id, index) => option({ value: index, selected: () => item.formatIndex.val === index }, getFormatLabel(item.info!, id)))),
                )),
        )
    }

    OptionsPanel() {
        const applyBatchQuality = (targetId: number) => {
            if (!targetId) return
            for (const item of this.allPlayInfo.val) {
                if (!item.info) continue
                const exact = item.info.accept_quality.indexOf(targetId)
                if (exact >= 0) {
                    item.formatIndex.val = exact
                } else {
                    const fallback = item.info.accept_quality.findIndex(q => q <= targetId)
                    item.formatIndex.val = fallback >= 0 ? fallback : 0
                }
            }
            this.scheduleStagingSpaceCheck()
        }
        const syncDownloadType = (event: Event) => {
            const next = (event.target as HTMLSelectElement).value as 'audio' | 'video' | 'merge'
            if (this.downloadType.val !== next) {
                this.downloadType.val = next
                this.scheduleStagingSpaceCheck()
            }
        }
        const syncCodec = (event: Event) => {
            const next = Number((event.target as HTMLSelectElement).value) as 12 | 7 | 13
            if (this.preferredCodec.val !== next) {
                this.preferredCodec.val = next
                this.scheduleStagingSpaceCheck()
            }
        }
        const syncAudio = (event: Event) => {
            const next = (event.target as HTMLSelectElement).value as AudioPreference
            if (this.audioPreference.val !== next) {
                this.audioPreference.val = next
                this.scheduleStagingSpaceCheck()
            }
        }
        const syncContainer = (event: Event) => {
            const next = (event.target as HTMLSelectElement).value as ContainerMode
            if (this.containerMode.val !== next) {
                this.containerMode.val = next
                this.scheduleStagingSpaceCheck()
            }
        }
        const makeDestCard = (value: DeliveryMode, title: string, desc: string) => label({
            class: () => `choice-card ${this.deliveryMode.val === value ? 'is-selected' : ''}`,
            for: `delivery-mode-${value}`,
        },
            input({
                id: `delivery-mode-${value}`,
                type: 'radio',
                name: 'delivery-mode',
                value,
                checked: () => this.deliveryMode.val === value,
                onchange: () => {
                    this.deliveryModeTouched = true
                    this.deliveryMode.val = value
                    this.scheduleStagingSpaceCheck(value === 'staged')
                },
            }),
            div({ class: 'choice-card-body' },
                span({ class: 'choice-card-title' }, title),
                span({ class: 'choice-card-desc' }, desc),
            ),
        )
        return div({ class: 'download-options' },
            div({ class: 'danmaku-option-block delivery-mode-block' },
                h3({ class: 'modal-section-heading' }, '2. 文件去向'),
                () => !this.lanRunning.val
                    ? DestinationLine('local', () => destinationText('local', { isLAN: false, folder: this.hostFolder.val }))
                    : div({ class: 'stack' },
                        fieldset({ class: 'choice-card-group', role: 'radiogroup', 'aria-label': '选择文件去向' },
                            legend({ class: 'visually-hidden' }, '选择文件去向'),
                            makeDestCard('staged', '主机暂存后保存（默认 · 可续传）', '先下载到主机暂存区 → 就绪后点「保存到当前设备」，多设备可领取。'),
                            makeDestCard('direct', '直传到当前设备（不留副本）', '确认后由主机直接传到当前设备，纯内存缓冲（4/16/48 MiB），不支持断点续传。'),
                            makeDestCard('local', isLANMode() ? '仅保留在主机预设目录' : '仅本机保存（不开局域网领取）', isLANMode() ? '文件只保存在主机上，当前设备不会收到文件。' : '直接写入本机下载目录，不生成局域网领取码。'),
                        ),
                    ),
            ),
            div({ class: 'stack' },
                h3({ class: 'modal-section-heading' }, '3. 格式与弹幕'),
                div({ hidden: () => this.allPlayInfo.val.length <= 1 || this.downloadType.val === 'audio' },
                    label({ for: 'batch-quality' }, '批量统一画质'),
                    select({ id: 'batch-quality', class: 'form-select', oninput: event => applyBatchQuality(Number(event.target.value)), onchange: event => applyBatchQuality(Number(event.target.value)) },
                        option({ value: 0 }, '按单集当前选择'),
                        option({ value: 127 }, '最高画质 (8K/杜比/HDR)'),
                        option({ value: 120 }, '4K 及以下'),
                        option({ value: 116 }, '1080P60 及以下'),
                        option({ value: 80 }, '1080P 及以下'),
                        option({ value: 64 }, '720P 及以下'),
                    ),
                ),
                div(label({ for: 'download-mode' }, '下载方式'), select({
                    id: 'download-mode', class: 'form-select', value: this.downloadType,
                    oninput: syncDownloadType, onchange: syncDownloadType,
                }, option({ value: 'merge' }, '音视频合并'), option({ value: 'audio' }, '仅音频'), option({ value: 'video' }, '仅视频'))),
                details({ class: 'advanced-options' },
                    summary('高级格式（编码、音轨、容器）'),
                    div({ class: 'advanced-options-body' },
                        div(label({ for: 'video-codec' }, '视频编码'), select({
                            id: 'video-codec', class: 'form-select', value: this.preferredCodec,
                            disabled: () => this.downloadType.val === 'audio',
                            oninput: syncCodec, onchange: syncCodec,
                        }, option({ value: 12 }, codecMap[12]), option({ value: 7 }, codecMap[7]), option({ value: 13 }, codecMap[13]))),
                        div(label({ for: 'audio-pref' }, '音频轨偏好'), select({
                            id: 'audio-pref', class: 'form-select', value: this.audioPreference,
                            disabled: () => this.downloadType.val === 'video',
                            oninput: syncAudio, onchange: syncAudio,
                        }, option({ value: 'hires' }, 'Hi-Res 无损 (FLAC)'), option({ value: 'dolby' }, '杜比全景声 (Atmos)'), option({ value: 'aac' }, '标准高音质 (AAC)')),
                        p({ class: 'field-help' }, '若所选特殊音轨不可用，将自动回退至最高可用音质。')),
                        div(label({ for: 'container-mode' }, '封装容器'), select({
                            id: 'container-mode', class: 'form-select', value: this.containerMode,
                            disabled: () => this.multiTrackEnabled.val,
                            oninput: syncContainer, onchange: syncContainer,
                        }, option({ value: 'auto' }, '自动适配 (推荐)'), option({ value: 'mp4' }, 'MP4 容器'), option({ value: 'mkv' }, 'MKV 无损容器'))),
                    ),
                ),
            ),
            this.MultiTrackPickerBlock(),
            div({ class: 'danmaku-option-block' },
                label({ class: 'danmaku-option-row', for: 'include-danmaku' },
                    input({
                        id: 'include-danmaku',
                        class: 'form-check-input',
                        type: 'checkbox',
                        checked: this.includeDanmaku,
                        disabled: () => this.downloadType.val === 'audio',
                        onchange: event => {
                            const checked = (event.target as HTMLInputElement).checked
                            this.includeDanmaku.val = checked
                            try { localStorage.setItem('kamiyadown.includeDanmaku', checked ? '1' : '0') } catch {}
                            this.scheduleStagingSpaceCheck()
                        },
                    }),
                    span({ class: 'danmaku-option-label' }, '包含弹幕'),
                ),
                p({ class: 'field-help' }, () => {
                    if (this.downloadType.val === 'audio') return '仅音频模式不支持内嵌弹幕。'
                    if (!this.includeDanmaku.val) return '同时获取普通与高级弹幕并生成 ASS 字幕（默认关闭）。'
                    if (this.containerMode.val === 'mp4') return 'MP4 容器将输出同名外挂 .ass 字幕，本地播放器可自动加载。'
                    return '将自动使用 MKV 容器，无损内嵌默认 danmaku 高级字幕轨。'
                }),
            ),
            div({ class: 'danmaku-option-block delivery-detail-block', hidden: () => !this.lanRunning.val },
                () => {
                    if (this.deliveryMode.val === 'direct') {
                        const chk = this.directEligibility.val
                        if (!chk.ok) {
                            return div({ class: 'direct-mode-blocker', role: 'alert' },
                                p(chk.reason),
                                div({ class: 'direct-mode-actions' },
                                    chk.suggestMkv ? button({
                                        type: 'button',
                                        class: 'btn btn-secondary btn-sm switch-to-mkv-btn',
                                        onclick: () => { this.containerMode.val = 'mkv' },
                                    }, '改选「MKV 容器」') : '',
                                    button({
                                        type: 'button',
                                        class: 'btn btn-secondary btn-sm switch-to-staged-btn',
                                        onclick: () => {
                                            this.deliveryModeTouched = true
                                            this.deliveryMode.val = 'staged'
                                            this.scheduleStagingSpaceCheck(true)
                                        },
                                    }, '改选「主机暂存」'),
                                ),
                            )
                        }
                        const tierSpec = DIRECT_BUFFER_TIERS.find(t => t.tier === this.directBufferTier.val) || DIRECT_BUFFER_TIERS[1]
                        return div({ class: 'direct-buffer-block' },
                            p({ class: 'field-help direct-mode-notice' }, chk.notice || ''),
                            label({ for: 'direct-buffer-tier', class: 'direct-buffer-label' }, '直传主机缓冲（纯内存 · 单流与 FFmpeg 合并均生效）'),
                            select({
                                id: 'direct-buffer-tier',
                                class: 'form-select',
                                value: this.directBufferTier,
                                onchange: event => { this.directBufferTier.val = (event.target as HTMLSelectElement).value as DirectBufferTier },
                            }, DIRECT_BUFFER_TIERS.map(t => option({ value: t.tier, selected: () => this.directBufferTier.val === t.tier }, `${t.label} · ${t.capacityMiB} MiB（纯内存）`))),
                            div({ class: 'direct-buffer-spec', role: 'status' },
                                p(() => `队列总容量：${tierSpec.capacityMiB} MiB（单次 I/O 块 ${DIRECT_BUFFER_CHUNK_KIB} KiB；收到首字节即发送，无需等缓冲填满）`),
                                p(() => `主机内存占用：单任务峰值 ≤ ${tierSpec.capacityMiB} MiB（并发直传共享硬上限 ${DIRECT_BUFFER_GLOBAL_CAP_MIB} MiB）`),
                                p('临时磁盘占用：0 B（纯内存，不在主机留完整副本，不静默转暂存）'),
                                p({ class: 'direct-buffer-note' }, () => tierSpec.note),
                            ),
                        )
                    }
                    if (this.deliveryMode.val === 'staged') {
                        const sp = this.stagingSpace.val
                        const loading = this.stagingSpaceLoading.val
                        const chk = this.directEligibility.val
                        return div({ class: 'staging-space-wrap' },
                            p({ class: 'field-help' }, '队列后台下载并合并一次，保存在主机暂存区，本机保存与局域网领取共享同一成品并支持断点续传。'),
                            loading && !sp ? div({ class: 'staging-space-card is-unknown', role: 'status' },
                                div({ class: 'staging-space-head' },
                                    span({ class: 'space-badge is-unknown' }, '正在检查主机空间…'),
                                ),
                            ) : sp ? div({
                                class: `staging-space-card is-${sp.status}`,
                                'data-space-status': sp.status,
                                role: sp.status === 'insufficient' ? 'alert' : 'status',
                            },
                                div({ class: 'staging-space-head' },
                                    span({ class: `space-badge is-${sp.status}` }, sp.statusLabel),
                                    span({ class: 'space-basis-tag' }, `体积：${sp.sizeBasisLabel}`),
                                    loading ? span({ class: 'space-checking-note' }, '更新中…') : '',
                                ),
                                p({ class: 'staging-space-summary' }, sp.summary),
                                sp.nextStep ? p({ class: 'staging-space-next' }, sp.nextStep) : '',
                                (sp.status === 'insufficient' || sp.status === 'tight' || sp.status === 'unknown') ? div({ class: 'staging-space-actions' },
                                    (sp.status === 'insufficient' || sp.status === 'tight') && sp.directEligible && chk.ok ? button({
                                        type: 'button',
                                        class: 'btn btn-secondary btn-sm staging-switch-direct-btn',
                                        onclick: () => {
                                            this.deliveryModeTouched = true
                                            this.deliveryMode.val = 'direct'
                                            this.scheduleStagingSpaceCheck()
                                        },
                                    }, '改选「直传」') : '',
                                    (sp.status === 'insufficient' || sp.status === 'tight') && !chk.ok && chk.suggestMkv ? button({
                                        type: 'button',
                                        class: 'btn btn-secondary btn-sm staging-switch-mkv-direct-btn',
                                        onclick: () => {
                                            this.containerMode.val = 'mkv'
                                            this.deliveryModeTouched = true
                                            this.deliveryMode.val = 'direct'
                                            this.scheduleStagingSpaceCheck()
                                        },
                                    }, '改选 MKV 并直传') : '',
                                    button({
                                        type: 'button',
                                        class: 'btn btn-link btn-sm staging-recheck-btn',
                                        disabled: () => this.stagingSpaceLoading.val,
                                        onclick: () => this.scheduleStagingSpaceCheck(true),
                                    }, '重新检查'),
                                ) : '',
                            ) : '',
                        )
                    }
                    return ''
                },
            ),
        )
    }

    MultiTrackPickerBlock() {
        const toggleKey = (state: State<Set<string>>, key: string, checked: boolean, defState: State<string>, allowEmptyDefault: boolean) => {
            const next = new Set(state.val)
            if (checked) next.add(key)
            else next.delete(key)
            state.val = next
            if (checked && !allowEmptyDefault && !defState.val) {
                defState.val = key
            } else if (!checked && defState.val === key) {
                defState.val = allowEmptyDefault ? '' : ([...next][0] || '')
            }
        }
        return div({ class: 'danmaku-option-block multitrack-option-block' },
            label({ class: 'danmaku-option-row', for: 'multi-track-mkv' },
                input({
                    id: 'multi-track-mkv',
                    class: 'form-check-input',
                    type: 'checkbox',
                    checked: this.multiTrackEnabled,
                    onchange: event => {
                        const checked = (event.target as HTMLInputElement).checked
                        this.multiTrackEnabled.val = checked
                        if (checked) {
                            this.containerMode.val = 'mkv'
                            this.resetMultiTrackDefaults()
                        }
                        this.scheduleStagingSpaceCheck()
                    },
                }),
                span({ class: 'danmaku-option-label' }, '多轨 MKV 封装（独立可切换轨）'),
            ),
            p({ class: 'field-help' }, () => this.multiTrackEnabled.val
                ? '仅支持 MKV 容器（MP4/FLAC 不可用）；音视频一律 stream copy 无损封装，各视频轨为独立可切换轨而非拼接。直传模式暂不支持。'
                : '默认关闭。开启后可在一个 MKV 内同时保留多分辨率视频、多音频轨与多语言字幕。'),
            () => {
                if (!this.multiTrackEnabled.val) return ''
                const cat = this.mtCatalog.val
                if (!cat) return p({ class: 'field-help' }, '请先勾选至少一项视频条目。')
                return div({ class: 'multitrack-picker', role: 'group', 'aria-label': '多轨 MKV 轨道选择' },
                    cat.videos.length ? div({ class: 'mt-group' },
                        p({ class: 'mt-group-title' }, `视频轨（已选 ${this.mtVideoKeys.val.size}/${cat.videos.length}）`),
                        cat.videos.map(v => div({ class: 'mt-track-row' },
                            label({ class: 'mt-track-check' },
                                input({
                                    type: 'checkbox',
                                    class: 'form-check-input',
                                    checked: () => this.mtVideoKeys.val.has(v.key),
                                    onchange: e => toggleKey(this.mtVideoKeys, v.key, (e.target as HTMLInputElement).checked, this.mtDefaultVideo, false),
                                }),
                                span({ class: 'mt-track-copy' },
                                    span({ class: 'mt-track-name' }, v.displayTitle),
                                    v.displayMeta ? span({ class: 'mt-track-meta' }, v.displayMeta) : '',
                                ),
                            ),
                            button({
                                type: 'button',
                                class: () => `btn btn-sm mt-default-btn ${this.mtDefaultVideo.val === v.key ? 'is-default' : ''}`,
                                disabled: () => !this.mtVideoKeys.val.has(v.key),
                                onclick: () => { this.mtDefaultVideo.val = v.key },
                            }, () => this.mtDefaultVideo.val === v.key ? '默认' : '设为默认'),
                        )),
                    ) : '',
                    cat.audios.length ? div({ class: 'mt-group' },
                        p({ class: 'mt-group-title' }, `音频轨（已选 ${this.mtAudioKeys.val.size}/${cat.audios.length}）`),
                        cat.audios.map(a => div({ class: 'mt-track-row' },
                            label({ class: 'mt-track-check' },
                                input({
                                    type: 'checkbox',
                                    class: 'form-check-input',
                                    checked: () => this.mtAudioKeys.val.has(a.key),
                                    onchange: e => toggleKey(this.mtAudioKeys, a.key, (e.target as HTMLInputElement).checked, this.mtDefaultAudio, false),
                                }),
                                span({ class: 'mt-track-copy' },
                                    span({ class: 'mt-track-name' }, a.displayTitle),
                                    a.displayMeta ? span({ class: 'mt-track-meta' }, a.displayMeta) : '',
                                ),
                            ),
                            button({
                                type: 'button',
                                class: () => `btn btn-sm mt-default-btn ${this.mtDefaultAudio.val === a.key ? 'is-default' : ''}`,
                                disabled: () => !this.mtAudioKeys.val.has(a.key),
                                onclick: () => { this.mtDefaultAudio.val = a.key },
                            }, () => this.mtDefaultAudio.val === a.key ? '默认' : '设为默认'),
                        )),
                    ) : '',
                    div({ class: 'mt-group' },
                        div({ class: 'mt-group-head' },
                            p({ class: 'mt-group-title' }, `语言字幕（已选 ${this.mtSubKeys.val.size}/${cat.subtitles.length}）`),
                            cat.subtitles.length ? button({
                                type: 'button',
                                class: 'btn btn-link btn-sm mt-sub-off-btn',
                                onclick: () => { this.mtDefaultSub.val = '' },
                            }, () => this.mtDefaultSub.val === '' ? '默认已关闭' : '默认关闭字幕') : '',
                        ),
                        p({ class: 'field-help mt-sub-note' }, cat.subtitleNote),
                        cat.subtitles.map(s => div({ class: 'mt-track-row' },
                            label({ class: 'mt-track-check' },
                                input({
                                    type: 'checkbox',
                                    class: 'form-check-input',
                                    checked: () => this.mtSubKeys.val.has(s.key),
                                    onchange: e => toggleKey(this.mtSubKeys, s.key, (e.target as HTMLInputElement).checked, this.mtDefaultSub, true),
                                }),
                                span({ class: 'mt-track-copy' },
                                    span({ class: 'mt-track-name' }, s.displayTitle),
                                    s.displayMeta ? span({ class: 'mt-track-meta' }, s.displayMeta) : '',
                                ),
                            ),
                            button({
                                type: 'button',
                                class: () => `btn btn-sm mt-default-btn ${this.mtDefaultSub.val === s.key ? 'is-default' : ''}`,
                                disabled: () => !this.mtSubKeys.val.has(s.key),
                                onclick: () => { this.mtDefaultSub.val = this.mtDefaultSub.val === s.key ? '' : s.key },
                            }, () => this.mtDefaultSub.val === s.key ? '默认' : '设为默认'),
                        )),
                    ),
                )
            },
        )
    }

    ModalFooter() {
        const selected = van.derive(() => this.allPlayInfo.val.filter(item => item.selected.val).length)
        const totalEstimatedBytes = van.derive(() => {
            let total = 0
            for (const item of this.allPlayInfo.val) {
                if (!item.selected.val || !item.info) continue
                total += item.selection ? item.selection.val.estimatedBytes : this.resolveItemSelection({ info: item.info, formatIndex: item.formatIndex }).estimatedBytes
            }
            return total
        })
        const allFinish = van.derive(() => this.totalCount.val === this.finishCount.val)
        return div({ class: 'modal-footer' },
            div({ class: 'modal-footer-summary stack' },
                span({ class: 'selection-count', role: 'status' }, () => {
                    const est = totalEstimatedBytes.val
                    return `已选择 ${selected.val} / ${this.allPlayInfo.val.length} 项${est > 0 ? ` · 预计共 ${formatBytes(est)}` : ''}`
                }),
                () => DestinationLine(
                    this.lanRunning.val ? this.deliveryMode.val : 'local',
                    destinationText(this.lanRunning.val ? this.deliveryMode.val : 'local', {
                        isLAN: isLANMode(),
                        folder: isLANMode() ? '' : this.hostFolder.val,
                    }),
                    'modal-destination-line',
                ),
            ),
            div({ class: 'modal-footer-actions' },
                button({
                    class: 'btn btn-secondary', hidden: () => !allFinish.val || !this.allPlayInfo.val.length,
                    onclick: () => {
                        const choose = selected.val < this.allPlayInfo.val.length
                        this.allPlayInfo.val.forEach(item => item.selected.val = choose)
                        this.scheduleStagingSpaceCheck()
                    },
                }, () => selected.val < this.allPlayInfo.val.length ? '全选' : '取消全选'),
                button({ class: 'btn btn-secondary', 'data-bs-dismiss': 'modal', hidden: allFinish }, '取消解析'),
                button({
                    class: 'btn btn-primary', hidden: () => !allFinish.val,
                    disabled: () => !selected.val || this.downloadBtnDisabled.val || (this.deliveryMode.val === 'direct' && !this.directEligibility.val.ok) || (this.deliveryMode.val === 'staged' && Boolean(this.stagingSpace.val && this.stagingSpace.val.status === 'insufficient' && !this.stagingSpace.val.canSubmit)),
                    onclick: () => this.download(),
                }, Icon('download'), () => this.downloadBtnDisabled.val ? '正在添加…' : '开始下载'),
            ),
        )
    }
}
