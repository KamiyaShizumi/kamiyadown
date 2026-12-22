import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('等待任务暂缓／恢复排队 (mobile-portrait 390×844)：暂缓不占槽、3先跑、刷新保持、恢复后每项仅拉一次', async ({ browser }) => {
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))

    let releaseT1: (() => void) | undefined
    const gateT1 = new Promise<void>(resolve => { releaseT1 = resolve })
    const hitOrder: string[] = []
    const hitCounts: Record<string, number> = {}

    const mediaSrv = http.createServer(async (req, res) => {
        const key = (req.url || '').replace(/^\//, '')
        if (!['h1.mp4', 'h2.mp4', 'h3.mp4'].includes(key)) {
            res.statusCode = 404
            res.end()
            return
        }
        hitCounts[key] = (hitCounts[key] || 0) + 1
        hitOrder.push(key)
        if (key === 'h1.mp4') await gateT1
        res.setHeader('Content-Type', 'video/mp4')
        res.setHeader('Content-Length', String(videoBytes.length))
        res.end(videoBytes)
    })
    await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
    const mediaPort = (mediaSrv.address() as { port: number }).port
    const mediaBase = `http://127.0.0.1:${mediaPort}`
    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18647'

    const ctx = await browser.newContext({
        hasTouch: true,
        viewport: { width: 390, height: 844 },
    })

    try {
        const page = await ctx.newPage()
        await page.goto(`${lanBase}/`)
        await expect(page.locator('.lan-consent-gate')).toBeVisible()
        await page.locator('#lan-consent-label').fill('暂缓-手机验收')
        await page.locator('.lan-consent-submit').click()
        await expect(page.locator('#video-url')).toBeVisible()

        // 1. Submit task 1 first to hold the single download slot.
        const c1 = await page.evaluate(async ({ mediaBase, cover }) => {
            const csrf = (await fetch('/api/workbench/context').then(r => r.json()))?.data?.csrfToken || ''
            return await fetch('/api/createTask', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                body: JSON.stringify([{
                    bvid: 'BV1KX4y1V7sA', cid: 3101, format: 80, owner: '合成UP', cover,
                    duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
                    title: '暂缓验收-任务1-运行中', video: `${mediaBase}/h1.mp4`,
                }]),
            }).then(r => r.json())
        }, { mediaBase, cover })
        expect(c1.success).toBe(true)

        await page.goto(`${lanBase}/#/task`)
        const card1 = page.locator('.task-item', { hasText: '暂缓验收-任务1-运行中' })
        await expect(card1).toContainText('正在下载', { timeout: 6000 })

        // 2. Submit tasks 2 and 3 while task 1 holds the slot.
        const cRest = await page.evaluate(async ({ mediaBase, cover }) => {
            const csrf = (await fetch('/api/workbench/context').then(r => r.json()))?.data?.csrfToken || ''
            const base = {
                bvid: 'BV1KX4y1V7sA', format: 80, owner: '合成UP', cover,
                duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
            }
            return await fetch('/api/createTask', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                body: JSON.stringify([
                    { ...base, cid: 3102, title: '暂缓验收-任务2-将暂缓', video: `${mediaBase}/h2.mp4` },
                    { ...base, cid: 3103, title: '暂缓验收-任务3-先运行', video: `${mediaBase}/h3.mp4` },
                ]),
            }).then(r => r.json())
        }, { mediaBase, cover })
        expect(cRest.success).toBe(true)

        await page.reload()
        await expect(page.locator('.task-item')).toHaveCount(3)

        const card2 = page.locator('.task-item', { hasText: '暂缓验收-任务2-将暂缓' })
        const card3 = page.locator('.task-item', { hasText: '暂缓验收-任务3-先运行' })
        const task2Id = await card2.getAttribute('data-task-id')
        expect(task2Id).toBeTruthy()

        // Running task 1 must NOT show hold button.
        await expect(card1.locator('.task-hold-btn')).toHaveCount(0)
        await expect(card2.locator('.queue-order-badge')).toContainText('排队第 1 位', { timeout: 6000 })
        await expect(card3.locator('.queue-order-badge')).toContainText('排队第 2 位', { timeout: 6000 })

        // Double-click 暂缓排队 on task 2 -> idempotent, task 3 becomes #1, task 1 stays running.
        await card2.locator('.task-hold-btn').dblclick()
        await expect(card2.locator('.queue-order-badge')).toContainText('已暂缓排队（不占槽）', { timeout: 6000 })
        await expect(card2).toContainText('已暂缓')
        await expect(card2.locator('.task-resume-btn')).toBeVisible()
        await expect(card3.locator('.queue-order-badge')).toContainText('排队第 1 位', { timeout: 6000 })
        await expect(page.locator('.task-item')).toHaveCount(3)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

        // Reload -> held state persists.
        await page.reload()
        const card2Reload = page.locator('.task-item', { hasText: '暂缓验收-任务2-将暂缓' })
        await expect(card2Reload.locator('.queue-order-badge')).toContainText('已暂缓排队（不占槽）', { timeout: 6000 })
        await expect(card2Reload).toContainText('已暂缓')

        // Release task 1 -> task 1 & task 3 complete while task 2 remains held with 0 hits for h2.mp4.
        releaseT1?.()
        const card3Reload = page.locator('.task-item', { hasText: '暂缓验收-任务3-先运行' })
        await expect(card3Reload).toContainText('主机暂存 · 已就绪', { timeout: 15000 })
        await expect(card2Reload.locator('.queue-order-badge')).toContainText('已暂缓排队（不占槽）')
        expect(hitCounts['h2.mp4'] || 0).toBe(0)

        // Double-click 恢复排队 on task 2 -> resumes under SAME task ID & completes!
        await card2Reload.locator('.task-resume-btn').dblclick()
        await expect(card2Reload).toContainText('主机暂存 · 已就绪', { timeout: 15000 })
        expect(await card2Reload.getAttribute('data-task-id')).toBe(task2Id)
        await expect(page.locator('.task-item')).toHaveCount(3)
        expect(hitOrder).toEqual(['h1.mp4', 'h3.mp4', 'h2.mp4'])
        expect(hitCounts).toEqual({ 'h1.mp4': 1, 'h2.mp4': 1, 'h3.mp4': 1 })
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
    } finally {
        releaseT1?.()
        await ctx.close()
        mediaSrv.close()
    }
})
