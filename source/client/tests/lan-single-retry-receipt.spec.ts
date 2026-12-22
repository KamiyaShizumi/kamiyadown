import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('失败项单独重试：真实回执、丢响应去重、已完成不重下、跨刷新/页签追踪与会话隔离 (mobile 390×844)', async ({ browser }) => {
    test.setTimeout(45000)
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))
    const shouldFail: Record<string, boolean> = {
        't1.mp4': true,
        't2.mp4': true,
        't3.mp4': true,
    }
    const hits: Record<string, number> = {}
    const retryHits: Record<string, number> = {}

    const mediaSrv = http.createServer((req, res) => {
        const key = (req.url || '').replace(/^\//, '')
        hits[key] = (hits[key] || 0) + 1
        if (shouldFail[key]) {
            res.writeHead(500, { 'Content-Type': 'text/plain' })
            res.end('synthetic temporary failure')
            return
        }
        if (key === 't1.mp4' || key === 't2.mp4' || key === 't3.mp4') {
            retryHits[key] = (retryHits[key] || 0) + 1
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
    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18651'

    const mockPlayInfo = (videoPath: string) => ({
        success: true,
        data: {
            dash: {
                duration: 1,
                video: [{
                    id: 80,
                    baseUrl: `${mediaBase}/${videoPath}`,
                    backupUrl: [],
                    bandwidth: 100000,
                    codecid: 7,
                    codecs: 'avc1.640028',
                    width: 1280,
                    height: 720,
                    frameRate: '30',
                }],
                audio: [],
            },
        },
    })

    const ctxA = await browser.newContext({
        hasTouch: true,
        viewport: { width: 390, height: 844 },
    })
    const ctxB = await browser.newContext({
        hasTouch: true,
        viewport: { width: 390, height: 844 },
    })

    try {
        const page = await ctxA.newPage()
        await page.route('**/api/getPlayInfo**', async route => {
            const url = new URL(route.request().url())
            const cid = url.searchParams.get('cid')
            const file = cid === '5101' ? 't1.mp4' : cid === '5102' ? 't2.mp4' : 't3.mp4'
            await route.fulfill({
                status: 200,
                contentType: 'application/json',
                body: JSON.stringify(mockPlayInfo(file)),
            })
        })

        await page.goto(`${lanBase}/`)
        await expect(page.locator('.lan-consent-gate')).toBeVisible()
        await page.locator('#lan-consent-label').fill('重试回执-手机验收')
        await page.locator('.lan-consent-submit').click()
        await expect(page.locator('#video-url')).toBeVisible()

        // Create t1 (fails) and t2 (fails) via real backend.
        const created = await page.evaluate(async ({ mediaBase, cover }) => {
            const csrf = (await fetch('/api/workbench/context').then(r => r.json()))?.data?.csrfToken || ''
            const base = {
                bvid: 'BV1KX4y1V7sA', format: 80, owner: '合成UP', cover,
                duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
            }
            return await fetch('/api/createTask', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                body: JSON.stringify([
                    { ...base, cid: 5101, title: '回执验收-1-正常重试', video: `${mediaBase}/t1.mp4` },
                    { ...base, cid: 5102, title: '回执验收-2-丢响应去重', video: `${mediaBase}/t2.mp4` },
                    { ...base, cid: 5103, title: '回执验收-3-已完成去重', video: `${mediaBase}/t3.mp4` },
                ]),
            }).then(r => r.json())
        }, { mediaBase, cover })
        expect(created.success).toBe(true)

        await page.goto(`${lanBase}/#/task`)
        const card1 = page.locator('.task-item', { hasText: '回执验收-1-正常重试' }).first()
        const card2 = page.locator('.task-item', { hasText: '回执验收-2-丢响应去重' }).first()
        const card3 = page.locator('.task-item', { hasText: '回执验收-3-已完成去重' }).first()
        await expect(card1.locator('.task-retry-one-btn')).toBeVisible({ timeout: 12000 })
        await expect(card2.locator('.task-retry-one-btn')).toBeVisible({ timeout: 12000 })
        await expect(card3.locator('.task-retry-one-btn')).toBeVisible({ timeout: 12000 })
        const t1OrigId = await card1.getAttribute('data-task-id')
        const t2OrigId = await card2.getAttribute('data-task-id')
        const t3OrigId = await card3.getAttribute('data-task-id')
        expect(t1OrigId && t2OrigId && t3OrigId).toBeTruthy()
        const orig1 = page.locator(`[data-task-id="${t1OrigId}"]`)
        const orig2 = page.locator(`[data-task-id="${t2OrigId}"]`)
        const orig3 = page.locator(`[data-task-id="${t3OrigId}"]`)

        // 1. First retry succeeds -> truthful receipt, tracked child, jump, reload & second tab persist!
        shouldFail['t1.mp4'] = false
        await orig1.locator('.task-retry-one-btn').click()
        await expect(orig1.locator('.task-retry-receipt-head')).toContainText('已新建重试任务', { timeout: 8000 })
        await expect(orig1.locator('.task-view-retry-btn')).toBeVisible({ timeout: 8000 })
        await expect(orig1.locator('.task-retry-followup-text')).toContainText('已完成', { timeout: 12000 })
        expect(retryHits['t1.mp4']).toBe(1)

        // Jump button highlights child task without breaking mobile viewport width.
        await orig1.locator('.task-view-retry-btn').click()
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

        // Reload preserves tracked child & jump button on original failed card.
        await page.reload()
        const card1Reload = page.locator(`[data-task-id="${t1OrigId}"]`)
        await expect(card1Reload.locator('.task-view-retry-btn')).toBeVisible({ timeout: 8000 })
        await expect(card1Reload.locator('.task-retry-followup-text')).toContainText('已完成')

        // Second tab in same session also sees tracked child on original failed card.
        const tab2 = await ctxA.newPage()
        await tab2.goto(`${lanBase}/#/task`)
        const card1Tab2 = tab2.locator(`[data-task-id="${t1OrigId}"]`)
        await expect(card1Tab2.locator('.task-view-retry-btn')).toBeVisible({ timeout: 8000 })
        await tab2.close()

        // 2. Simulate lost browser response AFTER real backend created the retry task.
        let dropOnce = true
        await page.route('**/api/createTask', async route => {
            if (dropOnce) {
                dropOnce = false
                const req = route.request()
                const resp = await page.request.fetch(req.url(), {
                    method: req.method(),
                    headers: req.headers(),
                    data: req.postData() || undefined,
                })
                expect(resp.ok()).toBe(true)
                await route.abort('failed')
                return
            }
            await route.continue()
        })
        shouldFail['t2.mp4'] = false
        await orig2.locator('.task-retry-one-btn').click()
        await expect(orig2.locator('.task-view-retry-btn')).toBeVisible({ timeout: 10000 })
        await expect(orig2.locator('.task-retry-followup-text')).toContainText('已完成', { timeout: 12000 })
        await expect(orig2.locator('.task-retry-receipt-head')).toContainText('无法确认重试是否已新建')
        expect(retryHits['t2.mp4']).toBe(1)

        // 3. Create an already-completed duplicate for cid 5103 (no retryOf), then tap retry on orig3.
        await page.unroute('**/api/createTask')
        shouldFail['t3.mp4'] = false
        const done3 = await page.evaluate(async ({ mediaBase, cover }) => {
            const csrf = (await fetch('/api/workbench/context').then(r => r.json()))?.data?.csrfToken || ''
            return await fetch('/api/createTask', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                body: JSON.stringify([{
                    bvid: 'BV1KX4y1V7sA', cid: 5103, format: 80, owner: '合成UP', cover,
                    duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
                    title: '回执验收-3-已完成副本', video: `${mediaBase}/t3.mp4`,
                }]),
            }).then(r => r.json())
        }, { mediaBase, cover })
        expect(done3.success).toBe(true)
        await page.reload()
        await expect(page.locator('.task-item', { hasText: '回执验收-3-已完成副本' })).toContainText('主机暂存 · 已就绪', { timeout: 12000 })
        expect(retryHits['t3.mp4']).toBe(1)

        // Retry on original failed orig3 must report existing_done and NOT fetch t3.mp4 again!
        await orig3.locator('.task-retry-one-btn').click()
        await expect(orig3.locator('.task-retry-receipt-head')).toContainText('已有同类已完成任务，无需重复下载', { timeout: 8000 })
        await expect(orig3.locator('.task-retry-receipt-head')).not.toContainText('已新建')
        expect(retryHits['t3.mp4']).toBe(1)

        // 4. Session B isolation: cannot retry or inspect Session A's failed task.
        const pageB = await ctxB.newPage()
        await pageB.goto(`${lanBase}/`)
        await pageB.locator('#lan-consent-label').fill('重试回执-隔离会话B')
        await pageB.locator('.lan-consent-submit').click()
        await expect(pageB.locator('#video-url')).toBeVisible()
        const crossRes = await pageB.evaluate(async ({ mediaBase, cover, retryOf }) => {
            const csrf = (await fetch('/api/workbench/context').then(r => r.json()))?.data?.csrfToken || ''
            return await fetch('/api/createTask', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                body: JSON.stringify([{
                    bvid: 'BV1KX4y1V7sA', cid: 5101, format: 80, owner: '合成UP', cover,
                    duration: 1, downloadType: 'video', outputExt: '.mp4', deliveryMode: 'staged', audio: '',
                    title: '越权重试', video: `${mediaBase}/t1.mp4`, retryOf,
                }]),
            }).then(r => r.json())
        }, { mediaBase, cover, retryOf: Number(t1OrigId) })
        expect(crossRes.data?.created).toBe(0)
        expect(crossRes.data?.retryResults?.[0]?.outcome).toBe('owner_mismatch')
        expect(crossRes.data?.retryResults?.[0]?.targetTaskId).toBeFalsy()
        expect(retryHits['t1.mp4']).toBe(1)
    } finally {
        await ctxA.close()
        await ctxB.close()
        mediaSrv.close()
    }
})
