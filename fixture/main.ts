// SPDX-License-Identifier: AGPL-3.0-only
// Opt-in local component fixture. No login state or backend authorization is changed.
import van from '../source/client/node_modules/vanjs-core'
import '../source/client/src/scss/index.scss'
import InputBox from '../source/client/src/work/view/inputBox'
import { WorkRoute } from '../source/client/src/work'
import { SettingRoute } from '../source/client/src/setting'
import { DEFAULT_DOWNLOAD_THREADS } from '../source/client/src/setting/downloadTier'
import { goto, nowHash, Route, navigateAndFocus } from '../source/client/src/router'
import { desktopDestinations, installDesktopNavigation } from '../source/client/src/desktopNavigation'
import { ToastRegion } from '../source/client/src/view'

window.fetch = async () => { throw new Error('本地合成夹具已关闭接口请求') }
const { a, div, h1, input, main, nav, p } = van.tags
const state = (values: Record<string, unknown>) => Object.fromEntries(Object.entries(values).map(([key, value]) => [key, van.state(value)]))
const work = {
    ...state({ urlValue: '', urlError: '', urlInvalid: false, urlInvalidClass: '', btnLoading: false, initLoading: false,
        isInitPopular: false, sectionTabsActiveIndex: 0, videoInfoCardMode: 'hide', videoInfoCardData: {} }),
} as unknown as WorkRoute
const settings = Object.assign(Object.create(SettingRoute.prototype), state({
    folder: '', savedFolder: '', folderBusy: false, folderChoosing: false, folderLoading: false, folderMessage: '', folderError: false,
    maxConcurrent: '3', savedMaxConcurrent: '3', downloadThreads: DEFAULT_DOWNLOAD_THREADS, savedDownloadThreads: DEFAULT_DOWNLOAD_THREADS,
    perfBusy: false, perfMessage: '', perfError: false,
})) as SettingRoute
settings.load = async () => { settings.folderMessage.val = '本地合成夹具不连接设置接口。' }
if (!location.hash) goto('work')
van.add(document.body,
    main({ id: 'main-content', class: 'main-content' },
        h1('KamiyaDown 本地合成验收'),
        p('使用真实输入框与目录选择组件，账户状态保持不变。接口请求已关闭，仅加载本地资源。'),
        nav(a({ href: '#/work' }, '新建下载'), ' / ', a({ href: '#/task' }, '合成任务'), ' / ', a({ href: '#/setting' }, '设置')),
        Route({ rule: 'work', Loader: () => div(InputBox(work), p('仅拖入 .invalid 链接。解析和保存请求会显示夹具错误。')) }),
        Route({ rule: 'task', Loader: () => div(h1({ tabindex: -1 }, '合成任务列表'), input({ class: 'form-control task-search', 'aria-label': '搜索合成任务', placeholder: '合成空列表' })) }),
        Route({ rule: 'setting', Loader: () => div(settings.AppearanceSection(), settings.DownloadSection()) }),
        p(a({ href: './fixture.ass', download: 'fixture.ass' }, '导出本地 ASS 样本'), '，取消保存后检查原生导航仍可用。'),
    ), ToastRegion(),
)
void installDesktopNavigation({ async perform(command) {
    if (typeof command !== 'string' || !Object.hasOwn(desktopDestinations, command)) return 'unavailable'
    if (document.querySelector('dialog[open], .modal.show')) return 'busy'
    const target = desktopDestinations[command as keyof typeof desktopDestinations]
    return await navigateAndFocus(target.route, target.focus) ? 'done' : 'blocked'
} })
