import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('手机端主机暂存空间预检：足够/不足/未知、显式切换直传、无路径泄露、失败后可重试', async ({ browser }) => {
    const audioBytes = fs.readFileSync(path.resolve('../server/task/testdata/audio.m4a'))
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))
    const mediaSrv = http.createServer((req, res) => {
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
    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18641'

    const ctx = await browser.newContext({
        acceptDownloads: true,
        hasTouch: true,
        viewport: { width: 390, height: 844 },
    })

    try {
        const page = await ctx.newPage()

        await page.route('**/api/checkLogin*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ success: true, message: '主机账号已就绪' }),
        }))

        await page.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: '空间预检手机验收', desc: '', pic: cover, pubdate: 1792530000, duration: 10,
                    owner: { mid: 1, name: '合成UP', face: '' }, dimension: { width: 160, height: 90, rotate: 0 }, staff: [],
                    pages: [{ cid: 801, page: 1, part: '多码率合成流', duration: 10, dimension: { width: 160, height: 90, rotate: 0 } }],
                    ugc_season: null,
                },
            }),
        }))

        await page.route('**/api/getPlayInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    accept_quality: [120, 80, 32],
                    dash: {
                        duration: 10,
                        video: [
                            // 120: huge bitrate -> clearly exceeds simulated 180,000 B free space
                            { id: 120, codecid: 7, baseUrl: `${mediaBase}/video.mp4`, width: 3840, height: 2160, codecs: 'avc1.640033', bandwidth: 800000 },
                            // 80: unknown bitrate (bandwidth=0) -> degrades to unknown
                            { id: 80, codecid: 7, baseUrl: `${mediaBase}/video.mp4`, width: 1920, height: 1080, codecs: 'avc1.64001e', bandwidth: 0 },
                            // 32: tiny bitrate -> fits comfortably in simulated 180,000 B free space
                            { id: 32, codecid: 7, baseUrl: `${mediaBase}/video.mp4`, width: 640, height: 360, codecs: 'avc1.64001e', bandwidth: 12000 },
                        ],
                        audio: [
                            { id: 30280, baseUrl: `${mediaBase}/audio.m4a`, codecs: 'mp4a.40.2', bandwidth: 8000 },
                        ],
                        flac: null,
                    },
                },
            }),
        }))

        // Consent & open download options modal
        await page.goto(`${lanBase}/`)
        await expect(page.locator('.lan-consent-gate')).toBeVisible()
        await page.locator('#lan-consent-label').fill('手机空间预检')
        await page.locator('.lan-consent-submit').click()
        await expect(page.locator('#video-url')).toBeVisible()

        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()

        const dlDialog = page.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog).toBeVisible()

        // 1. Default 120 (huge bitrate) -> insufficient + estimated + submit disabled + no path leak
        const spaceCard = dlDialog.locator('.staging-space-card')
        await expect(spaceCard).toHaveAttribute('data-space-status', 'insufficient', { timeout: 6000 })
        await expect(spaceCard).toContainText('不足')
        await expect(spaceCard).toContainText('估算')
        const cardText = (await spaceCard.innerText()) || ''
        expect(cardText).not.toMatch(/[A-Za-z]:\\/)
        expect(cardText).not.toContain('.kamiyadown-staging')

        const startBtn = dlDialog.getByRole('button', { name: '开始下载', exact: true })
        await expect(startBtn).toBeDisabled()

        // No horizontal overflow on 390px phone viewport
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

        // 2. Explicit switch to direct mode enables submit (never silently switched)
        await spaceCard.locator('.staging-switch-direct-btn').click()
        await expect(dlDialog.locator('#delivery-mode')).toHaveValue('direct')
        await expect(startBtn).toBeEnabled()

        // 3. Switch back to staged & choose 80 (unknown video bitrate -> audio-only fallback unless video-only)
        await dlDialog.locator('#delivery-mode').selectOption('staged')
        await dlDialog.locator('#download-mode').selectOption('video')
        await dlDialog.locator('.quality-select').first().selectOption('1') // index 1 -> id 80 (bandwidth 0)
        await expect(spaceCard).toHaveAttribute('data-space-status', 'unknown', { timeout: 6000 })
        await expect(spaceCard).toContainText('暂时无法估算')
        await expect(spaceCard).toContainText('未知')
        await expect(startBtn).toBeEnabled()

        // 4. Choose 32 (tiny bitrate) -> sufficient + estimated -> submit succeeds -> task card shows ready & space badge
        await dlDialog.locator('.quality-select').first().selectOption('2') // index 2 -> id 32 (12 kbps, ~15 KiB output, ~94 KiB peak <= 180 KiB)
        await expect(spaceCard).toHaveAttribute('data-space-status', 'sufficient', { timeout: 6000 })
        await expect(spaceCard).toContainText('空间足够')
        await expect(spaceCard).toContainText('估算')
        await expect(startBtn).toBeEnabled()

        await startBtn.click()
        await expect(page).toHaveURL(/#\/task/)
        const card = page.locator('.task-item').first()
        await expect(card).toContainText('主机暂存 · 已就绪', { timeout: 15000 })
        await expect(card.locator('.space-badge')).toContainText('空间足够（已知）')
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

        // 5. Verify out-of-space failed task card guidance & manual retry actions (mocked response only for this view)
        await page.route('**/api/getTaskList*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: [{
                    id: 901,
                    bvid: 'BV1KX4y1V7sA',
                    cid: 801,
                    format: 32,
                    title: '模拟空间不足失败任务',
                    owner: '合成UP',
                    cover,
                    status: 'error',
                    folder: '主机暂存区',
                    duration: 10,
                    downloadType: 'video',
                    outputExt: '.mp4',
                    deliveryMode: 'staged',
                    stageStatus: 'error',
                    stageSpaceStatus: 'insufficient',
                    stageSizeBasis: 'estimated',
                    errorMessage: '主机空间不足，暂存写入已中止并释放本任务临时占用（未删除已有文件）。请清理主机空间后重试，或主动改选「直传」。',
                    createAt: new Date().toISOString(),
                }],
            }),
        }))
        await page.reload()
        await expect(page).toHaveURL(/#\/task/)
        const errCard = page.locator('.task-item').first()
        await expect(errCard.locator('.space-badge')).toContainText('不足（估算）')
        await expect(errCard.locator('.task-next-step.is-space-error')).toContainText('主机空间不足')
        await expect(errCard.getByRole('button', { name: '重新尝试暂存' })).toBeVisible()
        await expect(errCard.getByRole('button', { name: '改选直传下载' })).toBeVisible()
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
    } finally {
        await ctx.close()
        mediaSrv.close()
    }
})
