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
        ),
    ),
    ToastRegion(),
)

van.derive(() => {
    const title = ({ work: '视频解析', task: '下载列表', setting: '设置', login: '登录', error: '连接失败' } as Record<string, string>)[now.val.split('/')[0]] || '视频解析'
    document.title = `${title} - kamiyadown`
})
