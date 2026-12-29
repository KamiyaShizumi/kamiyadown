// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

/// <reference types="vite/client" />
import './theme'
import van from 'vanjs-core'
import Header from './header'
import Work from './work'
import Task from './task'
import Login from './login'
import Setting from './setting'
import _Error from './error'
import { redirect, navigateAndFocus, nowHash } from './router'
import { GLOBAL_HIDE_PAGE, GLOBAL_HAS_LOGIN } from './mixin'
import './scss/index.scss'
import { ToastRegion, notify } from './view'
import { DesktopNavigator, installDesktopNavigation } from './desktopNavigation'
import { now } from './router'

const { a, div, main } = van.tags

redirect('home', 'work')

van.add(document.body,
    a({ class: 'skip-link', href: '#main-content', onclick: event => {
        event.preventDefault()
        document.getElementById('main-content')?.focus()
    } }, '跳到主要内容'),
    div({ class: 'app-shell' },
        Header(),
        main({ id: 'main-content', class: 'main-content', tabindex: -1 },
            div({ hidden: GLOBAL_HIDE_PAGE }, Work(), Task(), Login()),
            Setting(),
            _Error(),
            div({ class: "source-offer-footer" }, a({ href: "/source-offer.html" }, "源码与许可 AGPL v3")),
        ),
    ),
    ToastRegion(),
)

van.derive(() => {
    const title = ({ work: '新建下载', task: '任务队列', setting: '设置', login: '登录', error: '连接失败' } as Record<string, string>)[now.val.split('/')[0]] || '新建下载'
    document.title = `${title} - kamiyadown`
})

void installDesktopNavigation(new DesktopNavigator({
    current: () => nowHash().split('/')[0],
    loggedIn: () => GLOBAL_HAS_LOGIN.val,
    blocked: () => !!document.querySelector('dialog[open], .modal.show'),
    navigate: navigateAndFocus,
    notify,
}))
