// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import { VanComponent } from '../mixin'
import van from 'vanjs-core'
import { Modal } from '../modal'
import Plyr from 'plyr'
import 'plyr/dist/plyr.css'
import plyrSprite from '../assets/plyr.svg?url'
import { Icon } from '../icons'

const { a, button, div, h2, p, video, audio } = van.tags
const playerOptions: Plyr.Options = {
    iconUrl: plyrSprite,
    i18n: {
        restart: '重新播放', rewind: '后退 {seektime} 秒', play: '播放', pause: '暂停', fastForward: '快进 {seektime} 秒',
        seek: '进度', seekLabel: '{currentTime} / {duration}', played: '已播放', buffered: '已缓冲', currentTime: '当前时间', duration: '时长',
        volume: '音量', mute: '静音', unmute: '取消静音', enableCaptions: '开启字幕', disableCaptions: '关闭字幕', download: '下载文件',
        enterFullscreen: '全屏', exitFullscreen: '退出全屏', captions: '字幕', settings: '播放设置', pip: '画中画', menuBack: '返回',
        speed: '速度', normal: '正常', quality: '画质', loop: '循环', start: '开始', end: '结束', all: '全部', reset: '重置',
        disabled: '关闭', enabled: '开启', advertisement: '广告',
    },
}
export class PlayerComp implements VanComponent {
    element: HTMLElement
    player!: Plyr
    videoElement: HTMLVideoElement
    audioElement: HTMLAudioElement
    videoPlayer!: Plyr
    audioPlayer!: Plyr
    type = van.state<'video' | 'audio'>('video')
    src = van.state('')
    filename = van.state('')
    error = van.state('')
    constructor() {
        this.videoElement = video({ preload: 'metadata', playsInline: true })
        this.audioElement = audio({ preload: 'metadata' })
        for (const media of [this.videoElement, this.audioElement]) {
            media.addEventListener('error', () => {
                if (media.getAttribute('src')) this.error.val = '此文件暂时无法播放。可以下载文件后使用其他播放器打开。'
            })
        }
        this.element = div({ class: 'player-container' },
            div({ class: 'video-wrapper', hidden: () => this.type.val !== 'video' }, this.videoElement),
            div({ class: 'audio-wrapper', hidden: () => this.type.val !== 'audio' }, this.audioElement),
            p({ class: 'player-error', role: 'alert', hidden: () => !this.error.val }, this.error),
        )
    }
    initPlayer() {
        this.videoPlayer = new Plyr(this.videoElement, playerOptions)
        this.audioPlayer = new Plyr(this.audioElement, playerOptions)
        this.player = this.videoPlayer
    }
    private clear(media: HTMLMediaElement) {
        media.pause()
        media.removeAttribute('src')
        media.load()
    }
    setType(type: 'video' | 'audio') {
        this.stop()
        this.type.val = type
        this.player = type === 'video' ? this.videoPlayer : this.audioPlayer
    }
    setSrc(src: string) {
        this.src.val = src
        this.error.val = ''
        const media = this.type.val === 'video' ? this.videoElement : this.audioElement
        media.src = src
    }
    stop() {
        this.clear(this.videoElement)
        this.clear(this.audioElement)
        this.src.val = ''
        this.error.val = ''
    }
}
export class PlayerModalComp implements VanComponent {
    element: HTMLElement
    playerComp: PlayerComp
    modal: Modal
    type = van.state<'video' | 'audio'>('video')
    title = van.state('视频播放器')
    fileExtension = van.state('.mp4')
    hasDanmaku = van.state(false)
    danmakuUrl = van.state('')
    previousFocus?: HTMLElement
    constructor() {
        this.playerComp = new PlayerComp()
        this.element = this.Root()
        van.add(document.body, this.element)
        this.playerComp.initPlayer()
        this.modal = new Modal(this.element)
        this.element.addEventListener('shown.bs.modal', () => { this.playerComp.player.play()?.catch(() => {}) })
        this.element.addEventListener('hidden.bs.modal', () => {
            this.playerComp.stop()
            this.hasDanmaku.val = false
            this.danmakuUrl.val = ''
            if (this.previousFocus?.getClientRects().length) this.previousFocus.focus()
            this.previousFocus = undefined
        })
        window.addEventListener('hashchange', () => this.modal.hide())
    }
    open(src: string, filename: string, type: 'video' | 'audio', ext?: string, danmaku?: { hasDanmaku?: boolean; danmakuUrl?: string }) {
        this.previousFocus = document.activeElement as HTMLElement
        this.type.val = type
        this.title.val = type === 'video' ? '视频播放器' : '音频播放器'
        this.fileExtension.val = ext || (type === 'video' ? '.mp4' : '.m4a')
        this.hasDanmaku.val = Boolean(danmaku?.hasDanmaku && danmaku?.danmakuUrl)
        this.danmakuUrl.val = danmaku?.danmakuUrl || ''
        this.playerComp.setType(type)
        this.playerComp.setSrc(src)
        this.playerComp.filename.val = filename
        this.modal.show()
    }
    Root() {
        return div({ class: 'modal fade player-dialog', tabIndex: -1, 'aria-label': '媒体播放器' },
            div({ class: 'modal-dialog' }, div({ class: 'modal-content' },
                div({ class: 'modal-header' }, h2({ class: 'modal-title' }, this.title),
                    button({ class: 'btn-close', 'data-bs-dismiss': 'modal', 'aria-label': '关闭播放器' }, Icon('close'))),
                div({ class: 'modal-body player-body' }, this.playerComp.element,
                    p({ class: 'player-danmaku-hint', hidden: () => !this.hasDanmaku.val },
                        '内置网页播放器不渲染 ASS 特效弹幕，建议使用 PotPlayer、MPV、VLC 或 IINA 打开本地文件观看完整高级弹幕。'),
                    p({ class: 'player-filename' }, this.playerComp.filename)),
                div({ class: 'modal-footer' },
                    button({ class: 'btn btn-secondary', 'data-bs-dismiss': 'modal' }, '关闭'),
                    button({ class: 'btn btn-secondary', hidden: () => !this.hasDanmaku.val, onclick: () => {
                        const link = a({ download: this.playerComp.filename.val + '.ass', href: this.danmakuUrl.val })
                        link.click()
                    } }, Icon('download'), '下载弹幕 (.ass)'),
                    button({ class: 'btn btn-primary', onclick: () => {
                        const link = a({ download: this.playerComp.filename.val + this.fileExtension.val, href: this.playerComp.src.val })
                        link.click()
                    } }, Icon('download'), '下载文件'),
                ),
            )),
        )
    }
}
