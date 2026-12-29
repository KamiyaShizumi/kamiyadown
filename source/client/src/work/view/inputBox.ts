// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import { checkURL, handleB23, handleSeasonsArchivesList, start } from '../mixin'
import { WorkRoute } from '..'
import { Icon } from '../../icons'
import { nativeNavigationIPC, desktopDestinations } from '../../desktopNavigation'
import { desktopLinkDropHandlers } from '../../desktopLinkDrop'
import { navigateAndFocus, nowHash } from '../../router'
import { confirmAction, notify } from '../../view'

const { button, div, form, input, label, p, span } = van.tags
export default (route: WorkRoute) => {
    const nativeDrop = !!nativeNavigationIPC()
    const destination = desktopDestinations.newDownload
    const dropHandlers = desktopLinkDropHandlers({
        available: () => nativeDrop,
        active: () => nowHash().split('/')[0] === destination.route && !!document.getElementById('video-url')?.getClientRects().length,
        busy: () => route.btnLoading.val || route.initLoading.val,
        value: () => route.urlValue.val,
        commit: link => { route.urlValue.val = link; route.urlError.val = ''; route.urlInvalid.val = false },
        confirm: () => confirmAction('替换视频链接？', '输入框已有内容，是否替换为拖入的链接？', '替换链接'),
        focus: () => navigateAndFocus(destination.route, destination.focus),
        notify,
    })
    const parse = async (event: SubmitEvent) => {
        event.preventDefault()
        if (route.btnLoading.val) return
        route.urlError.val = ''
        route.urlInvalid.val = false
        const raw = route.urlValue.val.trim()
        if (!raw) {
            route.urlInvalid.val = true
            route.urlError.val = '请先输入视频链接或 BV、EP、SS 号。'
            document.getElementById('video-url')?.focus()
            return
        }
        route.btnLoading.val = true
        try {
            route.urlValue.val = raw
            const redirected = await handleB23(raw)
            if (redirected) route.urlValue.val = redirected
            const collection = await handleSeasonsArchivesList(route.urlValue.val)
            if (collection) route.urlValue.val = collection
            let parsed: ReturnType<typeof checkURL>
            try { parsed = checkURL(route.urlValue.val) }
            catch {
                route.urlInvalid.val = true
                throw new Error('链接格式不正确，请输入哔哩哔哩链接或有效的视频编号。')
            }
            await start(route, { idType: parsed.type, value: parsed.value, from: 'click' })
        } catch (error) {
            route.urlError.val = error instanceof Error ? error.message : '解析失败，请稍后重试。'
        } finally { route.btnLoading.val = false }
    }
    return form({ class: 'parse-panel', onsubmit: parse, 'aria-busy': () => String(route.btnLoading.val) },
        label({ for: 'video-url', class: 'setting-label' }, '视频链接'),
        div({ class: 'parse-input-row' },
            div({ class: 'parse-input-wrap' }, Icon('link'),
                input({ id: 'video-url', type: 'text', class: () => `form-control ${route.urlInvalid.val ? 'is-invalid' : ''}`,
                    placeholder: nativeDrop ? '粘贴或拖入视频链接，或输入 BV / EP / SS 号' : '粘贴视频链接、分享文本，或输入 BV / EP / SS 号', value: route.urlValue, autocomplete: 'off', spellcheck: false,
                    disabled: route.btnLoading, 'aria-describedby': 'url-help url-error', 'aria-invalid': () => String(route.urlInvalid.val),
                    ...dropHandlers,
                    oninput: event => { route.urlValue.val = event.target.value; route.urlError.val = ''; route.urlInvalid.val = false },
                }),
                button({ type: 'button', class: 'input-clear-btn', 'aria-label': '清空链接输入', title: '清空',
                    hidden: () => !route.urlValue.val || route.btnLoading.val,
                    onclick: () => { route.urlValue.val = ''; route.urlError.val = ''; route.urlInvalid.val = false; document.getElementById('video-url')?.focus() },
                }, Icon('clear')),
            ),
            button({ class: 'btn btn-primary parse-button', type: 'submit', disabled: route.btnLoading },
                span({ class: 'spinner', hidden: () => !route.btnLoading.val, 'aria-hidden': 'true' }),
                () => route.btnLoading.val ? '正在解析…' : '解析视频',
            ),
        ),
        p({ id: 'url-help', class: 'input-hint' }, '支持 bilibili.com、b23.tv 链接、App 分享文本及收藏夹，按 Enter 开始解析。'),
        p({ id: 'url-error', class: 'field-message text-danger', role: 'alert', hidden: () => !route.urlError.val }, route.urlError),
    )
}
