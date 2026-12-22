/// <reference types="vite/client" />
import './theme'
import van from 'vanjs-core'
import Header from './header'
import Work from './work'
import Task from './task'
import Login from './login'
import Setting from './setting'
import _Error from './error'
import { redirect } from './router'
import { GLOBAL_HIDE_PAGE } from './mixin'
import './scss/index.scss'
import { ToastRegion } from './view'
import { now } from './router'
import {
    HOST_OFFLINE,
    HOST_OFFLINE_REASON,
    inferClientDevice,
    loadWorkbenchContext,
    requestHostReconnect,
    submitLANConsent,
    WORKBENCH_CTX,
    WORKBENCH_READY,
} from './lan/workbench'

const { a, button, div, form, h1, input, label, main, p, span } = van.tags

redirect('home', 'work')

const consentLabel = van.state(inferClientDevice().label)
const consentWilling = van.state(true)
const consentBusy = van.state(false)
const consentError = van.state('')

const OfflineBanner = () => div({ class: 'host-offline-banner', role: 'alert', hidden: () => !HOST_OFFLINE.val },
    span(() => HOST_OFFLINE_REASON.val || '主机暂时离线或已休眠。'),
    button({
        type: 'button',
        class: 'btn btn-secondary btn-sm',
        onclick: () => { void requestHostReconnect() },
    }, '立即重连'),
)

const LANConsentGate = () => div({ class: 'lan-consent-gate', hidden: () => !(WORKBENCH_READY.val && WORKBENCH_CTX.val.mode === 'lan' && !WORKBENCH_CTX.val.authorized) },
    form({
        class: 'lan-consent-card',
        onsubmit: async (e: Event) => {
            e.preventDefault()
            if (consentBusy.val) return
            consentBusy.val = true
            consentError.val = ''
            try {
                await submitLANConsent(consentLabel.val, consentWilling.val)
                location.hash = '#/work'
                location.reload()
            } catch (err) {
                consentError.val = err instanceof Error ? err.message : '接入失败，请重试'
            } finally {
                consentBusy.val = false
            }
        },
    },
        h1('接入 kamiyadown 局域网工作台'),
        p({ class: 'setting-description' }, '无需取件码即可在当前浏览器使用完整下载工作台。您的任务与主机及其他设备严格隔离；主机目录、账号凭据、网络与自启设置仅限主机本机管理。'),
        div({ class: 'lan-consent-field' },
            label({ for: 'lan-consent-label', class: 'setting-label' }, '设备备注名'),
            input({
                id: 'lan-consent-label',
                type: 'text',
                class: 'form-control',
                maxLength: 32,
                value: consentLabel,
                oninput: (e: Event) => { consentLabel.val = (e.target as HTMLInputElement).value },
            }),
        ),
        label({ class: 'danmaku-option-row', for: 'lan-consent-willing' },
            input({
                id: 'lan-consent-willing',
                type: 'checkbox',
                class: 'form-check-input',
                checked: consentWilling,
                onchange: (e: Event) => { consentWilling.val = (e.target as HTMLInputElement).checked },
            }),
            span('同时向主机显示本设备在线（方便跨设备转交，可选）'),
        ),
        p({ class: 'field-message text-danger', role: 'alert', hidden: () => !consentError.val }, consentError),
        div({ class: 'lan-consent-actions' },
            button({ type: 'submit', class: 'btn btn-primary lan-consent-submit', disabled: consentBusy }, () => consentBusy.val ? '正在接入…' : '同意并进入工作台'),
            a({ class: 'btn btn-secondary', href: '/claim' }, '跨设备领取（取件码）'),
        ),
    ),
)

void loadWorkbenchContext()

van.add(document.body,
    a({ class: 'skip-link', href: '#main-content', onclick: event => {
        event.preventDefault()
        document.getElementById('main-content')?.focus()
    } }, '跳到主要内容'),
    OfflineBanner(),
    div({ class: 'app-shell' },
        Header(),
        main({ id: 'main-content', class: 'main-content', tabindex: -1 },
            LANConsentGate(),
            div({ hidden: () => WORKBENCH_READY.val && WORKBENCH_CTX.val.mode === 'lan' && !WORKBENCH_CTX.val.authorized },
                div({ hidden: GLOBAL_HIDE_PAGE }, Work(), Task(), Login()),
                Setting(),
                _Error(),
            ),
        ),
    ),
    ToastRegion(),
)

van.derive(() => {
    const title = ({ work: '视频解析', task: '下载列表', setting: '设置', login: '登录', error: '连接失败' } as Record<string, string>)[now.val.split('/')[0]] || '视频解析'
    document.title = `${title} - kamiyadown`
})
