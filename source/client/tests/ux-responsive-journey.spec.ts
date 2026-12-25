import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

const VIEWPORTS = [
    { name: 'desktop', width: 1360, height: 900, hasTouch: false },
    { name: 'ipad-portrait', width: 820, height: 1180, hasTouch: true },
    { name: 'ipad-landscape', width: 1180, height: 820, hasTouch: true },
    { name: 'mobile-portrait', width: 390, height: 844, hasTouch: true },
    { name: 'mobile-landscape', width: 844, height: 390, hasTouch: true },
] as const

test('Stage 1 UI/UX 全视口响应式路径：无溢出、弹窗可达、防双击、键盘/焦点/减少动画、阶段区分与离线提示', async ({ browser }) => {
    const audioBytes = fs.readFileSync(path.resolve('../server/task/testdata/audio.m4a'))
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))
    let mediaHits = 0
    const mediaSrv = http.createServer((req, res) => {
        mediaHits++
        if (req.url === '/audio.m4a') {
            res.setHeader('Accept-Ranges', 'bytes')
            res.setHeader('Content-Type', 'audio/mp4')
            res.setHeader('Content-Length', String(audioBytes.length))
            res.end(audioBytes)
            return
        }
        if (req.url === '/video.mp4') {
            res.setHeader('Accept-Ranges', 'bytes')
            res.setHeader('Content-Type', 'video/mp4')
            res.setHeader('Content-Length', String(videoBytes.length))
            res.end(videoBytes)
            return
        }
        res.statusCode = 404
        res.end()
    })
    await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
    const mediaPort = (mediaSrv.address() as { port: number }).port
    const mediaBase = `http://127.0.0.1:${mediaPort}`
    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18631'

    const mockParse = async (p: import('@playwright/test').Page) => {
        await p.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: '响应式全视口验收视频', desc: '', pic: cover, pubdate: 1792530000, duration: 1,
                    owner: { mid: 1, name: '合成UP', face: '' }, dimension: { width: 160, height: 90, rotate: 0 }, staff: [],
                    pages: [{ cid: 701, page: 1, part: '多端视口验收分P', duration: 1, dimension: { width: 160, height: 90, rotate: 0 } }],
                    ugc_season: null,
                },
            }),
        }))
        await p.route('**/api/getPlayInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    accept_quality: [80],
                    dash: {
                        duration: 1,
                        video: [{ id: 80, codecid: 7, baseUrl: `${mediaBase}/video.mp4`, width: 160, height: 90, codecs: 'avc1.64001e', bandwidth: 100000 }],
                        audio: [{ id: 30280, baseUrl: `${mediaBase}/audio.m4a`, codecs: 'mp4a.40.2', bandwidth: 70000 }],
                        flac: null,
                    },
                },
            }),
        }))
    }

    try {
        for (const vp of VIEWPORTS) {
            const ctx = await browser.newContext({
                acceptDownloads: true,
                hasTouch: vp.hasTouch,
                viewport: { width: vp.width, height: vp.height },
                reducedMotion: vp.name === 'desktop' ? 'reduce' : 'no-preference',
            })
            try {
                const page = await ctx.newPage()
                await mockParse(page)

                await page.goto(`${lanBase}/`)
                await expect(page.locator('.lan-consent-gate')).toBeVisible()
                const overflowGate = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)
                expect(overflowGate, `${vp.name} consent overflow`).toBe(true)

                await page.locator('#lan-consent-label').fill(`验收-${vp.name}`)
                await page.locator('.lan-consent-submit').click()
                await expect(page.locator('#video-url')).toBeVisible()

                // Parse -> open download modal
                await page.locator('#video-url').fill('BV1KX4y1V7sA')
                if (vp.name === 'desktop') {
                    await page.locator('#video-url').press('Enter')
                } else {
                    await page.getByRole('button', { name: '解析视频', exact: true }).click()
                }
                const openModalBtn = page.getByRole('button', { name: '下一步：下载设置', exact: true })
                await expect(openModalBtn).toBeVisible()
                await openModalBtn.click()

                const dlDialog = page.getByRole('dialog', { name: '选择画质与下载方式' })
                await expect(dlDialog).toBeVisible()
                const startBtn = dlDialog.getByRole('button', { name: '开始下载', exact: true })
                await expect(startBtn).toBeVisible()

                // Footer & primary CTA MUST sit inside the viewport (even on 390px tall mobile landscape).
                const btnBox = await startBtn.boundingBox()
                expect(btnBox, `${vp.name} startBtn boundingBox`).toBeTruthy()
                expect(btnBox!.y, `${vp.name} startBtn top`).toBeGreaterThanOrEqual(0)
                expect(btnBox!.y + btnBox!.height, `${vp.name} startBtn bottom`).toBeLessThanOrEqual(vp.height + 1)
                expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), `${vp.name} modal overflow`).toBe(true)

                // Footer summary surfaces active delivery mode next to CTA.
                await expect(dlDialog.locator('.modal-footer .selection-count')).toContainText('主机暂存')

                // On desktop verify Escape closes modal cleanly and restores focus.
                if (vp.name === 'desktop') {
                    await page.keyboard.press('Escape')
                    await expect(dlDialog).toBeHidden()
                    await expect(openModalBtn).toBeFocused()
                    await openModalBtn.click()
                    await expect(dlDialog).toBeVisible()
                    await expect(startBtn).toBeVisible()
                }

                // Rapid double-click on 开始下载 must create ONLY 1 task.
                if (vp.name === 'mobile-portrait') {
                    const hitsBeforeCreate = mediaHits
                    await startBtn.dblclick({ force: false })
                    await expect(page).toHaveURL(/#\/task/)
                    await expect(page.locator('.task-item')).toHaveCount(1)
                    const card = page.locator('.task-item').first()
                    await expect(card).toContainText('主机暂存 · 已就绪', { timeout: 15000 })
                    await expect(card).toContainText('不重复拉取源站')

                    const hitsAfterReady = mediaHits
                    expect(hitsAfterReady).toBeGreaterThan(hitsBeforeCreate)

                    // Saving staged file to device must incur 0 additional upstream media requests!
                    const dlPromise = page.waitForEvent('download')
                    await card.locator('.lan-save-local-btn').click()
                    const dl = await dlPromise
                    expect(fs.statSync((await dl.path())!).size).toBeGreaterThan(0)
                    expect(mediaHits).toBe(hitsAfterReady)

                    // Offline banner appears clearly when browser fires offline event.
                    await page.evaluate(() => window.dispatchEvent(new Event('offline')))
                    await expect(page.locator('.host-offline-banner')).toBeVisible()
                } else {
                    await dlDialog.getByRole('button', { name: '关闭下载选项' }).click()
                    await expect(dlDialog).toBeHidden()
                }

                // Zero horizontal overflow on task/work screen.
                expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1), `${vp.name} final overflow`).toBe(true)
            } finally {
                await ctx.close()
            }
        }
    } finally {
        mediaSrv.close()
    }
})
