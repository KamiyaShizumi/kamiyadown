import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

const VIEWPORTS = [
    { name: 'mobile-portrait', width: 390, height: 844, hasTouch: true },
    { name: 'ipad-portrait', width: 820, height: 1180, hasTouch: true },
] as const

for (const vp of VIEWPORTS) {
    test(`待办队列「下一项优先」(${vp.name})：实际执行顺序、不抢占运行项、刷新保持、重复点击无重复单`, async ({ browser }) => {
        const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))

        let releaseT1: (() => void) | undefined
        const gateT1 = new Promise<void>(resolve => { releaseT1 = resolve })
        const hitOrder: string[] = []
        const hitCounts: Record<string, number> = {}

        const mediaSrv = http.createServer(async (req, res) => {
            const p = req.url || ''
            if (!p.startsWith(`/${vp.name}/`)) {
                res.statusCode = 404
                res.end()
                return
            }
            const key = p.slice(`/${vp.name}/`.length)
            hitCounts[key] = (hitCounts[key] || 0) + 1
            hitOrder.push(key)
            if (key === 't1.mp4') {
                await gateT1
            }
            res.setHeader('Content-Type', 'video/mp4')
            res.setHeader('Content-Length', String(videoBytes.length))
            res.end(videoBytes)
        })
        await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
        const mediaPort = (mediaSrv.address() as { port: number }).port
        const mediaBase = `http://127.0.0.1:${mediaPort}`
        const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18645'

        const ctx = await browser.newContext({
            hasTouch: vp.hasTouch,
            viewport: { width: vp.width, height: vp.height },
        })

        try {
            const page = await ctx.newPage()
            await page.goto(`${lanBase}/`)
            await expect(page.locator('.lan-consent-gate')).toBeVisible()
            await page.locator('#lan-consent-label').fill(`优先-${vp.name}`)
            await page.locator('.lan-consent-submit').click()
            await expect(page.locator('#video-url')).toBeVisible()

            // 1. Submit task 1 first so it reliably holds the single download slot (max_concurrent_downloads = 1).
            const created1 = await page.evaluate(async ({ mediaBase, cover, vpName }) => {
                const ctxRes = await fetch('/api/workbench/context').then(r => r.json())
                const csrf = ctxRes?.data?.csrfToken || ''
                return await fetch('/api/createTask', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                    body: JSON.stringify([{
                        bvid: 'BV1KX4y1V7sA', cid: 2101, format: 80, owner: '合成UP', cover,
                        duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
                        title: `${vpName}-队列1-运行中`, video: `${mediaBase}/${vpName}/t1.mp4`,
                    }]),
                }).then(r => r.json())
            }, { mediaBase, cover, vpName: vp.name })
            expect(created1.success).toBe(true)

            await page.goto(`${lanBase}/#/task`)
            const card1 = page.locator('.task-item', { hasText: `${vp.name}-队列1-运行中` })
            await expect(card1).toContainText('正在下载', { timeout: 6000 })

            // 2. Submit tasks 2, 3, 4 in one batch while task 1 holds the slot.
            const createdRest = await page.evaluate(async ({ mediaBase, cover, vpName }) => {
                const ctxRes = await fetch('/api/workbench/context').then(r => r.json())
                const csrf = ctxRes?.data?.csrfToken || ''
                const base = {
                    bvid: 'BV1KX4y1V7sA',
                    format: 80,
                    owner: '合成UP',
                    cover,
                    duration: 1,
                    downloadType: 'video',
                    outputExt: '.mp4',
                    deliveryMode: 'staged',
                    audio: '',
                }
                return await fetch('/api/createTask', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                    body: JSON.stringify([
                        { ...base, cid: 2102, title: `${vpName}-队列2-普通`, video: `${mediaBase}/${vpName}/t2.mp4` },
                        { ...base, cid: 2103, title: `${vpName}-队列3-普通`, video: `${mediaBase}/${vpName}/t3.mp4` },
                        { ...base, cid: 2104, title: `${vpName}-队列4-将优先`, video: `${mediaBase}/${vpName}/t4.mp4` },
                    ]),
                }).then(r => r.json())
            }, { mediaBase, cover, vpName: vp.name })
            expect(createdRest.success).toBe(true)

            await page.reload()
            await expect(page.locator('.task-item')).toHaveCount(4)

            const card2 = page.locator('.task-item', { hasText: `${vp.name}-队列2-普通` })
            const card3 = page.locator('.task-item', { hasText: `${vp.name}-队列3-普通` })
            const card4 = page.locator('.task-item', { hasText: `${vp.name}-队列4-将优先` })

            // Wait until task 1 is actively running and tasks 2..4 show waiting positions.
            await expect(card1).toContainText('正在下载', { timeout: 6000 })
            await expect(card2.locator('.queue-order-badge')).toContainText('排队第 1 位', { timeout: 6000 })
            await expect(card3.locator('.queue-order-badge')).toContainText('排队第 2 位', { timeout: 6000 })
            await expect(card4.locator('.queue-order-badge')).toContainText('排队第 3 位', { timeout: 6000 })
            // Running task 1 must NOT show prioritize button.
            await expect(card1.locator('.task-prioritize-btn')).toHaveCount(0)

            // Double-click / promote task 4 rapidly -> idempotent, no duplicates, task 1 keeps running.
            const prioBtn4 = card4.locator('.task-prioritize-btn')
            await expect(prioBtn4).toBeVisible()
            await prioBtn4.dblclick()

            await expect(card4.locator('.queue-order-badge')).toContainText('下一项优先 · 排队第 1 位', { timeout: 6000 })
            await expect(card4.locator('.task-prioritize-btn')).toBeDisabled()
            await expect(card4.locator('.task-prioritize-btn')).toContainText('已是下一项优先')
            await expect(card2.locator('.queue-order-badge')).toContainText('排队第 2 位', { timeout: 6000 })
            await expect(card3.locator('.queue-order-badge')).toContainText('排队第 3 位', { timeout: 6000 })
            await expect(page.locator('.task-item')).toHaveCount(4)
            await expect(card1).toContainText('正在下载')

            // Zero horizontal overflow on phone/iPad.
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

            // Reload page -> prioritized state persists!
            await page.reload()
            await expect(page).toHaveURL(/#\/task/)
            const card4After = page.locator('.task-item', { hasText: `${vp.name}-队列4-将优先` })
            await expect(card4After.locator('.queue-order-badge')).toContainText('下一项优先 · 排队第 1 位', { timeout: 6000 })

            // Release task 1 -> verify real download order [t1, t4, t2, t3] with 1 hit each!
            releaseT1?.()
            await expect(page.locator('.task-item', { hasText: '主机暂存 · 已就绪' })).toHaveCount(4, { timeout: 20000 })
            expect(hitOrder).toEqual(['t1.mp4', 't4.mp4', 't2.mp4', 't3.mp4'])
            expect(hitCounts).toEqual({ 't1.mp4': 1, 't2.mp4': 1, 't3.mp4': 1, 't4.mp4': 1 })
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
        } finally {
            releaseT1?.()
            await ctx.close()
            mediaSrv.close()
        }
    })
}
