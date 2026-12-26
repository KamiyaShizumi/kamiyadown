// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import { Route, goto, nowHash } from '../router'
import { checkLogin, GLOBAL_HAS_LOGIN } from '../mixin'
import { getQRInfo, getQRStatus } from './data'
import { BrandMark, Icon } from '../icons'

const { a, button, div, h1, img, li, ol, p, span } = van.tags
export default () => {
    const qrSrc = van.state('')
    const error = van.state('')
    const status = van.state('等待扫码')
    const loading = van.state(false)
    let key = ''
    let pollTimer: ReturnType<typeof setTimeout> | undefined
    let refreshTimer: ReturnType<typeof setTimeout> | undefined
    let generation = 0
    const active = () => nowHash().split('/')[0] === 'login'
    const stop = () => { clearTimeout(pollTimer); clearTimeout(refreshTimer); generation++ }
    window.addEventListener('hashchange', () => { if (!active()) stop() })
    const poll = async (version: number) => {
        if (!active() || version !== generation || !key) return
        try {
            const result = await getQRStatus(key)
            if (version !== generation || !active()) return
            if (result.success) {
                stop()
                GLOBAL_HAS_LOGIN.val = true
                goto('work')
                location.reload()
                return
            }
            status.val = result.message.includes('未扫码') ? '等待扫码' : result.message.replace('二维码已扫码未确认', '已扫码，请在哔哩哔哩 App 中确认')
            pollTimer = setTimeout(() => poll(version), 1500)
        } catch {
            if (version !== generation || !active()) return
            error.val = '无法获取登录状态，请检查网络后重试。'
        }
    }
    const refresh = async () => {
        stop()
        const version = generation
        loading.val = true
        qrSrc.val = ''
        error.val = ''
        status.val = '等待扫码'
        key = ''
        try {
            const qr = await getQRInfo()
            if (version !== generation || !active()) return
            qrSrc.val = qr.image
            key = qr.key
            pollTimer = setTimeout(() => poll(version), 1500)
            refreshTimer = setTimeout(refresh, 120000)
        } catch {
            if (version === generation) error.val = '二维码加载失败，请检查网络后重试。'
        } finally { if (version === generation) loading.val = false }
    }
    return Route({
        rule: 'login',
        Loader: () => div({ class: 'page-login' },
            div({ class: 'login-layout' },
                div({ class: 'login-copy' },
                    div({ class: 'login-symbol' }, BrandMark()),
                    h1('登录哔哩哔哩'),
                    p('打开哔哩哔哩 App 扫描二维码，并在手机上确认登录。'),
                    ol({ class: 'login-steps' },
                        li('打开手机哔哩哔哩 App，点击右上角扫一扫'),
                        li('扫描右侧二维码，在手机端确认授权'),
                        li('登录成功后将自动进入「新建下载」'),
                    ),
                    p({ class: 'setting-description' }, '登录凭据仅保存在本机，可随时在「设置」中退出登录。'),
                    a({ class: 'subtle-link', href: '#/setting' }, Icon('settings'), '打开设置'),
                ),
                div({ class: 'qr-section' },
                    div({ class: 'qr-frame', 'aria-busy': () => String(loading.val) },
                        img({ src: qrSrc, alt: '使用哔哩哔哩 App 扫描此二维码登录', hidden: () => !qrSrc.val || !!error.val,
                            onerror: () => { error.val = '二维码无法显示，请刷新重试。' } }),
                        span({ class: 'spinner', hidden: () => !loading.val, 'aria-label': '正在加载二维码' }),
                        div({ class: 'qr-error', hidden: () => !error.val }, Icon('alert'), span('加载失败')),
                    ),
                    p({ class: 'qr-status', role: 'status' }, () => error.val || (loading.val ? '正在加载二维码…' : status.val)),
                    button({ class: 'btn btn-secondary', disabled: loading, onclick: refresh }, Icon('refresh'), '刷新二维码'),
                ),
            ),
        ),
        async onFirst() { if (await checkLogin()) return goto('work') },
        onLoad() { if (GLOBAL_HAS_LOGIN.val) return goto('work'); refresh() },
    })
}
