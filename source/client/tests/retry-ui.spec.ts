import { test, expect } from '@playwright/test'
import { resolve } from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('仅重试失败项：保留原设置、不重跑非失败项、去重并展示缺失原因', async ({ page }) => {
    const creations: any[] = []
    const cancelCalls: string[] = []
    let nextId = 100

    const tasks: any[] = [
        { id: 1, bvid: 'BV1KX4y1V7sA', cid: 101, format: 80, title: '已完成任务', owner: 'UP', cover, folder: 'D:/Downloads', duration: 60, downloadType: 'merge', outputExt: '.mp4', status: 'done', createAt: '2026-12-15T00:00:00Z' },
        { id: 2, bvid: 'BV1KX4y1V7sA', cid: 102, format: 80, title: '已取消任务', owner: 'UP', cover, folder: 'D:/Downloads', duration: 60, downloadType: 'merge', outputExt: '.mp4', status: 'canceled', createAt: '2026-12-15T00:00:00Z' },
        { id: 3, bvid: 'BV1KX4y1V7sA', cid: 103, format: 80, title: '进行中任务', owner: 'UP', cover, folder: 'D:/Downloads', duration: 60, downloadType: 'merge', outputExt: '.mp4', status: 'running', createAt: '2026-12-15T00:00:00Z' },
        { id: 4, bvid: 'BV1KX4y1V7sA', cid: 104, format: 80, title: '等待中任务', owner: 'UP', cover, folder: 'D:/Downloads', duration: 60, downloadType: 'merge', outputExt: '.mp4', status: 'waiting', createAt: '2026-12-15T00:00:00Z' },
        { id: 5, bvid: 'BV1KX4y1V7sA', cid: 105, format: 120, title: '可重试MKV弹幕', owner: 'UP', cover, folder: 'D:/Downloads', duration: 90, downloadType: 'merge', outputExt: '.mkv', includeDanmaku: true, epid: 888, videoCodec: 'avc1.640032', audioCodec: 'ec-3', status: 'error', errorMessage: 'HTTP 503', createAt: '2026-12-15T00:00:00Z' },
        { id: 6, bvid: 'BV1KX4y1V7sA', cid: 106, format: 80, title: '可重试MP4外挂', owner: 'UP', cover, folder: 'D:/Downloads', duration: 75, downloadType: 'merge', outputExt: '.mp4', includeDanmaku: true, status: 'error', errorMessage: '网络超时', createAt: '2026-12-15T00:00:00Z' },
        { id: 7, bvid: 'INVALID', cid: 0, format: 80, title: '缺BV与CID', owner: 'UP', cover, folder: 'D:/Downloads', duration: 60, downloadType: 'merge', status: 'error', createAt: '2026-12-15T00:00:00Z' },
        { id: 8, bvid: 'BV1KX4y1V7sA', cid: 108, format: 127, title: '画质不可用失败项', owner: 'UP', cover, folder: 'D:/Downloads', duration: 60, downloadType: 'merge', status: 'error', createAt: '2026-12-15T00:00:00Z' },
    ]

    await page.route('**/api/**', async route => {
        const url = new URL(route.request().url())
        const name = url.pathname.split('/').pop()!
        const reply = (data: unknown = null, success = true, message = '') =>
            route.fulfill({ contentType: 'application/json', body: JSON.stringify({ success, data, message }) })
        switch (name) {
            case 'checkLogin': return reply(null, true)
            case 'getFields': return reply({ download_folder: 'D:/Downloads/kamiyadown' })
            case 'getTaskList': return reply(Number(url.searchParams.get('page')) > 0 ? [] : tasks)
            case 'getActiveTask': return reply([
                { ...tasks[2], phase: 'video', videoProgress: 0.5, audioProgress: 1, mergeProgress: 0 },
            ])
            case 'getPlayInfo': {
                const cid = Number(url.searchParams.get('cid'))
                const epid = Number(url.searchParams.get('epid') || '0')
                if (cid === 105) {
                    expect(epid).toBe(888)
                    return reply({
                        accept_quality: [120],
                        dash: {
                            duration: 90,
                            video: [
                                { id: 120, codecid: 12, baseUrl: 'https://example.invalid/4k-hevc', width: 3840, height: 2160, codecs: 'hev1.1.6', bandwidth: 12000000 },
                                { id: 120, codecid: 7, baseUrl: 'https://example.invalid/4k-avc', width: 3840, height: 2160, codecs: 'avc1.640032', bandwidth: 14000000 },
                            ],
                            audio: [{ id: 30280, baseUrl: 'https://example.invalid/aac', codecs: 'mp4a.40.2', bandwidth: 192000 }],
                            dolby: { type: 2, audio: [{ id: 30250, baseUrl: 'https://example.invalid/ec3', codecs: 'ec-3', bandwidth: 768000 }] },
                            flac: null,
                        },
                    })
                }
                return reply({
                    accept_quality: [80],
                    dash: {
                        duration: cid === 106 ? 75 : 60,
                        video: [{ id: 80, codecid: 12, baseUrl: `https://example.invalid/v-${cid}`, width: 1920, height: 1080, codecs: 'hev1', bandwidth: 4000000 }],
                        audio: [{ id: 30280, baseUrl: `https://example.invalid/a-${cid}`, codecs: 'mp4a.40.2', bandwidth: 192000 }],
                        flac: null,
                    },
                })
            }
            case 'createTask': {
                const batch = route.request().postDataJSON() as any[]
                creations.push(batch)
                for (const item of batch) {
                    tasks.unshift({ ...item, id: ++nextId, folder: 'D:/Downloads/kamiyadown', status: 'waiting', createAt: '2026-12-15T00:01:00Z' })
                }
                return reply({ created: batch.length, skippedDuplicate: 0, skippedNonError: 0 }, true, `已重试 ${batch.length} 项任务`)
            }
            case 'cancelTask':
                cancelCalls.push(url.searchParams.get('id') || '')
                tasks[2].status = 'canceled'
                return reply(null, true, '已请求取消任务')
            case 'downloadVideo':
                return route.fulfill({ contentType: 'video/mp4', path: resolve('../server/task/testdata/video.mp4') })
            default:
                return reply()
        }
    })

    await page.goto('/#/task')
    await expect(page.getByText('可重试MKV弹幕', { exact: true })).toBeVisible()

    // 1. 仅重试失败项按钮可用并触发一次
    const retryBtn = page.getByRole('button', { name: '仅重试失败项', exact: true })
    await expect(retryBtn).toBeEnabled()
    await retryBtn.click()

    const report = page.locator('.retry-report')
    await expect(report).toContainText('已重试 2 项')
    expect(creations.length).toBe(1)
    expect(creations[0].length).toBe(2)
    const mkvRetry = creations[0].find((x: any) => x.retryOf === 5)
    const mp4Retry = creations[0].find((x: any) => x.retryOf === 6)
    expect(mkvRetry).toBeTruthy()
    expect(mkvRetry.format).toBe(120)
    expect(mkvRetry.outputExt).toBe('.mkv')
    expect(mkvRetry.includeDanmaku).toBe(true)
    expect(mkvRetry.epid).toBe(888)
    expect(mkvRetry.videoCodec).toBe('avc1.640032')
    expect(mkvRetry.audioCodec).toBe('ec-3')

    expect(mp4Retry).toBeTruthy()
    expect(mp4Retry.format).toBe(80)
    expect(mp4Retry.outputExt).toBe('.mp4')
    expect(mp4Retry.includeDanmaku).toBe(true)

    // 确认未包含 done/canceled/running/waiting 任务
    const retriedSources = creations[0].map((x: any) => x.retryOf)
    expect(retriedSources).not.toContain(1)
    expect(retriedSources).not.toContain(2)
    expect(retriedSources).not.toContain(3)
    expect(retriedSources).not.toContain(4)

    await expect(report).toContainText('2 项因缺少必要数据无法重试')
    await expect(report).toContainText('缺BV与CID')
    await expect(report).toContainText('画质不可用失败项')

    // 2. 再次点击仅重试失败项 -> 不可重复创建
    await retryBtn.click()
    await expect(report).toContainText('已重试 0 项')
    await expect(report).toContainText('2 项已跳过重复重试')
    expect(creations.length).toBe(1)

    // 3. 取消进行中任务 -> 变为已取消并出现在「已取消」筛选，且不会被重试
    await page.getByRole('button', { name: '展开详细进度：进行中任务', exact: true }).click()
    await page.locator('#task-detail-3').getByRole('button', { name: '取消任务' }).click()
    await expect.poll(() => cancelCalls).toEqual(['3'])
    await page.getByRole('button', { name: '已取消', exact: true }).click()
    await expect(page.getByText('进行中任务', { exact: true })).toBeVisible()
    await expect(page.getByText('已取消任务', { exact: true })).toBeVisible()
    await retryBtn.click()
    await expect(report).toContainText('已重试 0 项')
    expect(creations.length).toBe(1)

    // 4. 320px + 200% 字号下无横向溢出
    await page.setViewportSize({ width: 320, height: 740 })
    await page.addStyleTag({ content: 'html { font-size: 200% }' })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})
