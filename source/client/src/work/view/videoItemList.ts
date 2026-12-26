// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van, { State } from 'vanjs-core'
import { PageInParseResult } from '../type'
import { WorkRoute } from '..'
import { Icon } from '../../icons'

const { button, div, span } = van.tags
export default (route: WorkRoute) => {
    const selected = van.derive(() => route.sectionPages.val.filter(page => page.selected.val).length)
    return div({ class: 'episode-content' },
        () => div({ class: 'episode-tabs', role: 'group', 'aria-label': '选择视频分组', hidden: route.allSection.val.length <= 1 },
            route.allSection.val.map((section, index) => button({
                class: () => `btn btn-secondary ${route.sectionTabsActiveIndex.val === index ? 'active' : ''}`,
                'aria-pressed': () => String(route.sectionTabsActiveIndex.val === index),
                onclick: () => route.sectionTabsActiveIndex.val = index,
            }, section.title)),
        ),
        div({ class: 'selection-toolbar' },
            span({ class: 'selection-count', role: 'status' }, () => `已选择 ${selected.val} / ${route.sectionPages.val.length} 项`),
            button({ class: 'btn btn-secondary', onclick: () => {
                const selectAll = selected.val < route.sectionPages.val.length
                route.sectionPages.val.forEach(page => page.selected.val = selectAll)
            } }, () => selected.val < route.sectionPages.val.length ? '全选' : '取消全选'),
            button({ class: 'btn btn-primary', disabled: () => selected.val === 0, onclick: () => route.parseModal.show() }, '下一步：下载设置'),
        ),
        ListBox(route.sectionPages),
    )
}
function ListBox(pages: State<PageInParseResult[]>) {
    return () => div({ class: 'episode-grid', role: 'group', 'aria-label': '选择下载项目' },
        pages.val.map(page => div(
            button({ class: () => `video-item-btn ${page.selected.val ? 'active' : ''}`, type: 'button',
                'aria-pressed': () => String(page.selected.val), onclick: () => page.selected.val = !page.selected.val },
                span({ class: 'episode-number' }, page.badge), span({ class: 'episode-title' }, page.part || page.badge),
                span({ hidden: () => !page.selected.val }, Icon('check')),
            ),
        )),
    )
}
