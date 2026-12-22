import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('当前设备传输概览 (mobile 390×844 触控 + desktop 1360×900 会话隔离)', async ({ browser }) => {
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))
    const splitAt = Math.max(1024, Math.floor(videoBytes.length / 2))

    let releaseKnown: (() => void) | undefined
    const gateKnown = new Promise<void>(resolve => { releaseKnown = resolve })
    let releaseUnknown: (() => void) | undefined
    const gateUnknown = new Promise<void>(resolve => { releaseUnknown = resolve })

    const mediaSrv = http.createServer(async (req, res) => {
        const key = (req.url || '').replace(/^\//, '')
        if (key === 'known.mp4') {
            res.writeHead(200, {
                'Content-Type': 'video/mp4',
                'Content-Length': String(videoBytes.length),
            })
            res.write(videoBytes.subarray(0, splitAt))
            await gateKnown
            res.end(videoBytes.subarray(splitAt))
            return
        }
        if (key === 'unknown.mp4') {
            // Chunked streaming response WITHOUT Content-Length -> unknown remaining bytes
            res.writeHead(200, {
                'Content-Type': 'video/mp4',
                'Transfer-Encoding': 'chunked',
            })
            res.write(videoBytes.subarray(0, splitAt))
            await gateUnknown
            res.end(videoBytes.subarray(splitAt))
            return
        }
        if (key === 'queued.mp4') {
            res.writeHead(200, {
                'Content-Type': 'video/mp4',
                'Content-Length': String(videoBytes.length),
            })
            res.end(videoBytes)
            return
        }
        res.statusCode = 404
        res.end()
    })
    await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
    const mediaPort = (mediaSrv.address() as { port: number }).port
    const mediaBase = `http://127.0.0.1:${mediaPort}`
    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18649'

    const mobileCtx = await browser.newContext({
        hasTouch: true,
        viewport: { width: 390, height: 844 },
    })
    const desktopCtx = await browser.newContext({
        viewport: { width: 1360, height: 900 },
    })

    try {
        const page = await mobileCtx.newPage()
        await page.goto(`${lanBase}/`)
        await expect(page.locator('.lan-consent-gate')).toBeVisible()
        await page.locator('#lan-consent-label').fill('概览-手机验收')
        await page.locator('.lan-consent-submit').click()
        await expect(page.locator('#video-url')).toBeVisible()

        // Submit tasks 1 & 2 first so they deterministically occupy the 2 download slots.
        const created12 = await page.evaluate(async ({ mediaBase, cover }) => {
            const csrf = (await fetch('/api/workbench/context').then(r => r.json()))?.data?.csrfToken || ''
            const base = {
                bvid: 'BV1KX4y1V7sA', format: 80, owner: '合成UP', cover,
                duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
            }
            return await fetch('/api/createTask', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                body: JSON.stringify([
                    { ...base, cid: 4101, title: '概览验收-1-已知体积', video: `${mediaBase}/known.mp4` },
                    { ...base, cid: 4102, title: '概览验收-2-未知体积', video: `${mediaBase}/unknown.mp4` },
                ]),
            }).then(r => r.json())
        }, { mediaBase, cover })
        expect(created12.success).toBe(true)

        await page.goto(`${lanBase}/#/task`)
        const overview = page.locator('.transfer-overview')
        await expect(overview).toBeVisible()
        await expect(overview.locator('[data-overview-bucket="downloading"] .overview-stat-value')).toHaveText('2', { timeout: 8000 })

        // Now submit task 3 while both slots are occupied -> guaranteed waiting!
        const created3 = await page.evaluate(async ({ mediaBase, cover }) => {
            const csrf = (await fetch('/api/workbench/context').then(r => r.json()))?.data?.csrfToken || ''
            return await fetch('/api/createTask', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                body: JSON.stringify([{
                    bvid: 'BV1KX4y1V7sA', format: 80, owner: '合成UP', cover,
                    duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
                    cid: 4103, title: '概览验收-3-排队待暂缓', video: `${mediaBase}/queued.mp4`,
                }]),
            }).then(r => r.json())
        }, { mediaBase, cover })
        expect(created3.success).toBe(true)
        await page.reload()
        await expect(overview).toBeVisible()

        // 1. Two active downloads (one known, one unknown length) + one waiting task.
        await expect(overview.locator('[data-overview-bucket="downloading"] .overview-stat-value')).toHaveText('2', { timeout: 8000 })
        await expect(overview.locator('[data-overview-bucket="waiting"] .overview-stat-value')).toHaveText('1', { timeout: 8000 })
        await expect(overview.locator('[data-overview-bucket="held"] .overview-stat-value')).toHaveText('0')
        await expect(overview).toContainText('源站拉取速率')
        await expect(overview).toContainText('本设备当前会话已加载 3 项')
        await expect(overview.locator('.overview-remaining-value')).toHaveText(/至少 .+ \+ 1 项未知/, { timeout: 8000 })
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

        // 2. Hold task 3 -> held count becomes 1, waiting becomes 0.
        const card3 = page.locator('.task-item', { hasText: '概览验收-3-排队待暂缓' })
        await card3.locator('.task-hold-btn').click()
        await expect(overview.locator('[data-overview-bucket="held"] .overview-stat-value')).toHaveText('1', { timeout: 6000 })
        await expect(overview.locator('[data-overview-bucket="waiting"] .overview-stat-value')).toHaveText('0')

        // 3. Offline -> card switches to stale snapshot and stops pretending live speed.
        await mobileCtx.setOffline(true)
        await page.evaluate(() => window.dispatchEvent(new Event('offline')))
        await expect(overview).toHaveAttribute('data-stale', 'true', { timeout: 5000 })
        await expect(overview).toContainText('旧快照')
        await expect(overview.locator('.overview-metric-speed .speed-value')).toContainText('旧快照')
        await mobileCtx.setOffline(false)
        await page.evaluate(() => window.dispatchEvent(new Event('online')))
        await expect(overview).toHaveAttribute('data-stale', 'false', { timeout: 8000 })

        // 4. Finish tasks 1 & 2 while task 3 remains held -> overview clearly reports paused queue.
        releaseKnown?.()
        releaseUnknown?.()
        await expect(overview).toHaveAttribute('data-health', 'held_only', { timeout: 15000 })
        await expect(overview.locator('[data-overview-bucket="downloading"] .overview-stat-value')).toHaveText('0')
        await expect(overview.locator('[data-overview-bucket="held"] .overview-stat-value')).toHaveText('1')
        await expect(overview.locator('[data-overview-bucket="readyToSave"]')).toContainText('暂存可保存 2')
        await expect(overview).toContainText('队列已暂缓')

        // 5. Resume task 3 -> all 3 become ready to save.
        await card3.locator('.task-resume-btn').click()
        await expect(overview).toHaveAttribute('data-health', 'ready', { timeout: 15000 })
        await expect(overview.locator('[data-overview-bucket="held"] .overview-stat-value')).toHaveText('0')
        await expect(overview.locator('[data-overview-bucket="readyToSave"]')).toContainText('暂存可保存 3')
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

        // 6. Separate desktop session (1360×900): verifies session isolation & zero overflow.
        const dPage = await desktopCtx.newPage()
        await dPage.goto(`${lanBase}/`)
        await expect(dPage.locator('.lan-consent-gate')).toBeVisible()
        await dPage.locator('#lan-consent-label').fill('概览-桌面隔离验收')
        await dPage.locator('.lan-consent-submit').click()
        await dPage.goto(`${lanBase}/#/task`)
        const dOverview = dPage.locator('.transfer-overview')
        await expect(dOverview).toBeVisible()
        await expect(dOverview).toHaveAttribute('data-health', 'idle', { timeout: 6000 })
        await expect(dOverview).toContainText('本设备当前会话已加载 0 项')
        expect(await dPage.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
    } finally {
        releaseKnown?.()
        releaseUnknown?.()
        await mobileCtx.close()
        await desktopCtx.close()
        mediaSrv.close()
    }
})
