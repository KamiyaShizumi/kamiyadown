// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import van from 'vanjs-core'
import VideoItemList from './videoItemList'
import { WorkRoute } from '..'
import { secondToTime } from '../mixin'
import { Icon } from '../../icons'

const { a, div, dl, dt, dd, h2, img, details, summary, p, span } = van.tags
export default (route: WorkRoute) => {
    const data = route.videoInfoCardData
    const info = (title: string, value: () => string, hidden = () => false) => div({ hidden }, dt(title), dd(value))
    return div({ class: 'video-detail-panel' },
        div({ class: 'video-overview' },
            a({ class: () => `video-cover ${route.videoInfoCardMode.val === 'season' ? 'season-cover' : ''}`,
                href: () => data.val.targetURL, target: '_blank', rel: 'noopener noreferrer', 'aria-label': '在哔哩哔哩打开视频' },
                img({ src: () => data.val.cover, alt: () => data.val.title + '封面', referrerPolicy: 'no-referrer' }),
                span({ class: 'cover-open' }, Icon('external'), '打开原视频'),
            ),
            div({ class: 'video-summary' },
                h2(a({ href: () => data.val.targetURL, target: '_blank', rel: 'noopener noreferrer' }, () => data.val.title)),
                dl({ class: 'video-metadata' },
                    info('发布者', () => data.val.owner.name || data.val.staff.join('、')),
                    info('发布时间', () => data.val.publishData),
                    info('时长', () => secondToTime(data.val.duration), () => !data.val.duration),
                    info('分辨率', () => `${data.val.dimension.width} × ${data.val.dimension.height}`, () => !data.val.dimension.width),
                    info('集数', () => String(data.val.pages.length)),
                    info('更新状态', () => data.val.status, () => !data.val.status),
                ),
            ),
        ),
        details({ class: 'video-description', hidden: () => !data.val.description.trim() },
            summary('查看简介'), p(() => data.val.description),
        ),
        div({ class: 'episode-section' }, VideoItemList(route)),
    )
}
