// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import { Route } from '../router'
import { GLOBAL_ERROR_MESSAGE } from '../mixin'
import { ErrorState, PageHeading } from '../view'

const { a, button, div } = van.tags

export default () => Route({
    rule: 'error',
    Loader: () => div(
        PageHeading('暂时无法连接', '检查 kamiyadown 是否仍在运行，然后重试。'),
        ErrorState(
            () => GLOBAL_ERROR_MESSAGE.val || '连接失败，请重新打开应用。',
            [
                button({ class: 'btn btn-primary', onclick: () => { location.hash = '/work'; location.reload() } }, '重新连接'),
                a({ class: 'btn btn-secondary', href: '#/setting' }, '打开设置'),
            ],
        ),
    ),
})
