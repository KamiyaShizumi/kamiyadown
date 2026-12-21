import van from 'vanjs-core'
import { now, nowHash } from './router'
import { GLOBAL_HAS_LOGIN } from './mixin'
import { BrandMark, Icon, IconName } from './icons'
import { WORKBENCH_CTX } from './lan/workbench'

const { a, div, header, nav, span } = van.tags
export default () => {
    const links: [string, string, IconName][] = [['work', '视频解析', 'link'], ['task', '下载列表', 'download'], ['setting', '设置', 'settings']]
    const items = links.map(([route, title, icon]) => a({
        class: () => `nav-link ${now.val.split('/')[0] === route ? 'is-current' : ''}`, href: `#/${route}`,
        ...(nowHash().split('/')[0] === route ? { 'aria-current': 'page' } : {}),
    }, Icon(icon), span(() => route === 'setting' && WORKBENCH_CTX.val.mode === 'lan' ? '会话' : title)))
    window.addEventListener('hashchange', () => {
        items.forEach(link => {
            if (link.getAttribute('href') === '#/' + nowHash().split('/')[0]) link.setAttribute('aria-current', 'page')
            else link.removeAttribute('aria-current')
        })
    })
    return header({ class: 'app-header' },
        div({ class: 'header-inner' },
            a({ class: 'brand', href: '#/work', 'aria-label': 'kamiyadown 首页' }, BrandMark(), span({ class: 'brand-name' }, 'kamiyadown')),
            nav({ class: 'primary-nav', 'aria-label': '主导航' },
                items,
                a({ class: 'nav-link nav-claim-link', href: '/claim', hidden: () => WORKBENCH_CTX.val.mode !== 'lan' }, Icon('download'), span('领取码')),
            ),
            () => WORKBENCH_CTX.val.mode === 'lan'
                ? span({ class: 'account-link lan-host-pill' },
                    Icon('account'), span(() => WORKBENCH_CTX.val.hostLoggedIn ? '主机已就绪' : '主机未登录'),
                    span({ class: 'account-indicator', hidden: () => !WORKBENCH_CTX.val.hostLoggedIn, 'aria-hidden': 'true' }),
                )
                : a({ class: 'account-link', 'aria-label': () => GLOBAL_HAS_LOGIN.val ? '账号设置' : '登录哔哩哔哩', href: () => GLOBAL_HAS_LOGIN.val ? '#/setting' : '#/login' },
                    Icon('account'), span(() => GLOBAL_HAS_LOGIN.val ? '已登录' : '登录哔哩哔哩'),
                    span({ class: 'account-indicator', hidden: () => !GLOBAL_HAS_LOGIN.val, 'aria-hidden': 'true' }),
                ),
        ),
    )
}
