// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import { now, nowHash } from './router'
import { GLOBAL_HAS_LOGIN } from './mixin'
import { BrandMark, Icon, IconName } from './icons'
import { WORKBENCH_CTX } from './lan/workbench'

const { a, div, header, nav, span } = van.tags

export const GLOBAL_ACTIVE_TASK_COUNT = van.state(0)

export default () => {
    const links: [string, string, IconName][] = [
        ['work', '新建下载', 'link'],
        ['task', '任务队列', 'download'],
        ['setting', '设置', 'settings'],
    ]
    const makeNavItem = ([route, title, icon]: [string, string, IconName], extraClass = '') => a({
        class: () => `nav-link${extraClass ? ` ${extraClass}` : ''} ${now.val.split('/')[0] === route ? 'is-current' : ''}`,
        href: `#/${route}`,
        ...(nowHash().split('/')[0] === route ? { 'aria-current': 'page' } : {}),
    },
        Icon(icon),
        span({ class: 'nav-label' }, () => route === 'setting' && WORKBENCH_CTX.val.mode === 'lan' ? '会话' : title),
        route === 'task'
            ? span({
                class: 'nav-count-badge',
                'aria-label': () => `进行中 ${GLOBAL_ACTIVE_TASK_COUNT.val} 项`,
                hidden: () => GLOBAL_ACTIVE_TASK_COUNT.val <= 0,
            }, () => String(GLOBAL_ACTIVE_TASK_COUNT.val))
            : '',
    )

    const topItems = links.map(item => makeNavItem(item))
    const bottomItems = links.map(item => makeNavItem(item, 'bottom-nav-link'))

    const syncAriaCurrent = () => {
        const cur = '#/' + nowHash().split('/')[0]
        ;[...topItems, ...bottomItems].forEach(link => {
            if (link.getAttribute('href') === cur) link.setAttribute('aria-current', 'page')
            else link.removeAttribute('aria-current')
        })
    }
    window.addEventListener('hashchange', syncAriaCurrent)

    return div({ class: 'nav-chrome' },
        header({ class: 'app-header' },
            div({ class: 'header-inner' },
                a({ class: 'brand', href: '#/work', 'aria-label': 'kamiyadown 首页' }, BrandMark(), span({ class: 'brand-name' }, 'kamiyadown')),
                nav({ class: 'primary-nav', 'aria-label': '主导航' },
                    topItems,
                    a({ class: 'nav-link nav-claim-link', href: '/claim', hidden: () => WORKBENCH_CTX.val.mode !== 'lan' }, Icon('download'), span({ class: 'nav-label' }, '领取码')),
                ),
                () => WORKBENCH_CTX.val.mode === 'lan'
                    ? span({ class: 'account-link lan-host-pill' },
                        Icon('account'),
                        span(() => WORKBENCH_CTX.val.hostLoggedIn ? '主机已就绪' : '主机未登录'),
                        span({ class: 'account-indicator', hidden: () => !WORKBENCH_CTX.val.hostLoggedIn, 'aria-hidden': 'true' }),
                    )
                    : a({
                        class: 'account-link',
                        'aria-label': () => GLOBAL_HAS_LOGIN.val ? '账号设置' : '登录哔哩哔哩',
                        href: () => GLOBAL_HAS_LOGIN.val ? '#/setting' : '#/login',
                    },
                        Icon('account'),
                        span(() => GLOBAL_HAS_LOGIN.val ? '已登录' : '登录哔哩哔哩'),
                        span({ class: 'account-indicator', hidden: () => !GLOBAL_HAS_LOGIN.val, 'aria-hidden': 'true' }),
                    ),
            ),
        ),
        nav({ class: 'bottom-nav', 'aria-label': '移动端主导航' },
            bottomItems,
            a({ class: 'nav-link bottom-nav-link nav-claim-link', href: '/claim', hidden: () => WORKBENCH_CTX.val.mode !== 'lan' }, Icon('download'), span({ class: 'nav-label' }, '领取码')),
        ),
    )
}
