import van from 'vanjs-core'
import { Route } from '../router'
import { GLOBAL_ERROR_MESSAGE } from '../mixin'
import { PageHeading } from '../view'
import { Icon } from '../icons'
const { a, button, div, p } = van.tags
export default () => Route({
    rule: 'error',
    Loader: () => div(
        PageHeading('暂时无法连接', '检查 kamiyadown 是否仍在运行，然后重试。'),
        div({ class: 'connection-error', role: 'alert' }, Icon('alert'),
            p(() => GLOBAL_ERROR_MESSAGE.val || '连接失败，请重新打开应用。'),
            div({ class: 'connection-actions' },
                button({ class: 'btn btn-primary', onclick: () => { location.hash = '/work'; location.reload() } }, '重新连接'),
                a({ class: 'btn btn-secondary', href: '#/setting' }, '打开设置'),
            ),
        ),
    ),
})
