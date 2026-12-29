// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van, { State } from 'vanjs-core'
import { Route, goto, nowHash } from '../router'
import VideoInfoCard from './view/videoInfoCard'
import { checkLogin, GLOBAL_HAS_LOGIN } from '../mixin'
import { VideoParseResult, VideoInfoCardMode, SectionItem } from './type'
import { IDType, start } from './mixin'
import { ParseModalComp } from './view/parseModal'
import InputBox from './view/inputBox'
import { Modal } from '../modal'
import { LoadingBox, PageHeading, EmptyState } from '../view'
import { registerDesktopGuard } from '../desktopNavigation'

const { div, li, ol, span } = van.tags

export class WorkRoute {
    element: HTMLDivElement
    /** 输入框内容是否标识为异常 */
    urlInvalid = van.state(false)
    /** 仅作为类名字符串 */
    urlInvalidClass = van.derive(() => this.urlInvalid.val ? 'is-invalid' : '')
    urlValue = van.state('')
    urlError = van.state('')
    videoInfoCardData = van.state<VideoParseResult>({
        title: '', description: '', cover: '', publishData: '', duration: 0,
        pages: [], owner: { face: '', mid: 0, name: '' },
        dimension: { width: 0, height: 0, rotate: 0 },
        staff: [], status: '', areas: [], styles: [], targetURL: '',
        section: []
    })
    /** 标识视频信息卡片应该显示普通视频还是剧集，值为 `hide` 时隐藏卡片 */
    videoInfoCardMode: VideoInfoCardMode = van.state('hide')
    ownerFaceHide = van.derive(() => this.videoInfoCardData.val.owner.face == '')

    /** 全部选项卡和列表数据 */
    allSection
    /** 当前选项卡的按钮列表 */
    sectionPages
    /** 当前选中的按钮列表 */
    selectedPages
    /** 视频列表批量解析模态框 */
    parseModal: Modal

    parseModalComp: ParseModalComp

    /** 按钮是否处于 `loading` 状态，如果是则按钮设置为 `disabled` */
    btnLoading = van.state(false)

    /** 页面初始加载的 loading 状态 */
    initLoading = van.state(true)

    /** 是否是初始的热门推荐结果 */
    isInitPopular = van.state(false)

    sectionTabsActiveIndex = van.state(0)

    constructor() {
        registerDesktopGuard('work', () => !this.btnLoading.val && !this.initLoading.val)
        const _that = this
        this.allSection = van.derive(() => {
            const list = (
                this.videoInfoCardMode.val == 'season'
                    || this.videoInfoCardMode.val == 'video' && this.videoInfoCardData.val.section.length == 0
                    ? [{ title: '正片', pages: this.videoInfoCardData.val.pages }] : []
            ).concat(this.videoInfoCardData.val.section)
            return list
        })
        this.sectionPages = van.derive(() => {
            return this.allSection.val[this.sectionTabsActiveIndex.val]?.pages || []
        })
        this.selectedPages = van.derive(() => this.sectionPages.val.filter(page => page.selected.val))
        this.parseModalComp = new ParseModalComp({ workRoute: this })
        van.add(document.body, this.parseModalComp.element)

        this.parseModal = new Modal(this.parseModalComp.element)
        window.addEventListener('hashchange', () => { if (nowHash().split('/')[0] !== 'work') this.parseModal.hide() })

        this.element = Route({
            rule: 'work',
            Loader() {
                return div(
                    PageHeading('新建下载', '粘贴链接并选择分集，在下一步选择画质、音轨、容器与弹幕，保存到本机下载目录。'),
                    ol({ class: 'step-indicator', 'aria-label': '下载步骤' },
                        li({
                            class: () => `step-item ${_that.videoInfoCardMode.val === 'hide' ? 'is-current' : 'is-done'}`,
                            'aria-current': () => _that.videoInfoCardMode.val === 'hide' ? 'step' : undefined,
                        }, span({ class: 'step-num' }, '1'), span('粘贴链接')),
                        li({ class: 'step-sep', 'aria-hidden': 'true' }, '›'),
                        li({
                            class: () => `step-item ${_that.videoInfoCardMode.val !== 'hide' ? 'is-current' : ''}`,
                            'aria-current': () => _that.videoInfoCardMode.val !== 'hide' ? 'step' : undefined,
                        }, span({ class: 'step-num' }, '2'), span('选择分集')),
                        li({ class: 'step-sep', 'aria-hidden': 'true' }, '›'),
                        li({ class: 'step-item' }, span({ class: 'step-num' }, '3'), span('下载设置与文件去向')),
                    ),
                    () => _that.initLoading.val ? LoadingBox() : '',
                    div({ class: 'page-content', hidden: _that.initLoading },
                        InputBox(_that),
                        div({ hidden: () => _that.videoInfoCardMode.val !== 'hide' || _that.btnLoading.val },
                            EmptyState('link', '从一个链接开始', '支持单个视频、番剧、合集与收藏夹，也可以直接输入 BV、EP 或 SS 号。'),
                        ),
                        div({ class: 'parse-result', hidden: () => _that.videoInfoCardMode.val == 'hide' || _that.btnLoading.val },
                            VideoInfoCard(_that),
                        ),
                    )
                )
            },
            async onFirst() {
                if (!await checkLogin()) return
                const idType = this.args[0] as IDType
                const value = this.args[1]
                if (!value) { _that.initLoading.val = false; return }
                if (!['bv', 'ep', 'ss', 'fav'].includes(idType)
                    || (idType === 'bv' ? !/^BV1[a-zA-Z0-9]+$/.test(value) : !/^\d+$/.test(value))) {
                    _that.urlError.val = '链接格式不正确，请检查后重试。'
                    _that.initLoading.val = false
                    return
                }
                _that.urlValue.val = idType === 'bv' ? value : `${idType}${value}`
                try {
                    await start(_that, { idType, value, from: 'onFirst' })
                } catch (error) {
                    _that.urlError.val = `获取视频信息失败：${error instanceof Error ? error.message : '请重试'}`
                    _that.videoInfoCardMode.val = 'hide'
                } finally {
                    _that.btnLoading.val = false
                    _that.initLoading.val = false
                }
            },
            async onLoad() {
                if (!GLOBAL_HAS_LOGIN.val) return goto('login')
            }
        })
    }
}

export default () => new WorkRoute().element
