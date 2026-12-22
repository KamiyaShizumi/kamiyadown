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
    test(`后台/断网恢复对账 (${vp.name})：保留DOM与滚动、合并事件、摘要定位、无变化不打扰、401不误报同步`, async ({ browser }) => {
        const audioBytes = fs.readFileSync(path.resolve('../server/task/testdata/audio.m4a'))
        const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))

        let releaseA: (() => void) | undefined
        let releaseB: (() => void) | undefined
        const gateA = new Promise<void>(resolve => { releaseA = resolve })
        const gateB = new Promise<void>(resolve => { releaseB = resolve })

        let mediaHits = 0
        const mediaSrv = http.createServer(async (req, res) => {
            mediaHits++
            if (req.url === '/video-a.mp4') {
                await gateA
                res.setHeader('Accept-Ranges', 'bytes')
                res.setHeader('Content-Type', 'video/mp4')
                res.setHeader('Content-Length', String(videoBytes.length))
                res.end(videoBytes)
                return
            }
            if (req.url === '/video-b.mp4') {
                await gateB
                res.statusCode = 500
                res.end('simulated upstream error')
                return
            }
            if (req.url === '/video-c.mp4') {
                res.setHeader('Accept-Ranges', 'bytes')
                res.setHeader('Content-Type', 'video/mp4')
                res.setHeader('Content-Length', String(videoBytes.length))
                res.end(videoBytes)
                return
            }
            if (req.url === '/audio.m4a') {
                res.setHeader('Accept-Ranges', 'bytes')
                res.setHeader('Content-Type', 'audio/mp4')
                res.setHeader('Content-Length', String(audioBytes.length))
                res.end(audioBytes)
                return
            }
            res.statusCode = 404
            res.end()
        })
        await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
        const mediaPort = (mediaSrv.address() as { port: number }).port
        const mediaBase = `http://127.0.0.1:${mediaPort}`
        const adminBase = process.env.KAMIYADOWN_ADMIN_URL || 'http://127.0.0.1:18642'
        const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18643'

        const ctx = await browser.newContext({
            hasTouch: vp.hasTouch,
            viewport: { width: vp.width, height: vp.height },
        })

        try {
            const page = await ctx.newPage()
            await page.goto(`${lanBase}/`)
            await expect(page.locator('.lan-consent-gate')).toBeVisible()
            await page.locator('#lan-consent-label').fill(`对账-${vp.name}`)
            await page.locator('.lan-consent-submit').click()
            await expect(page.locator('#video-url')).toBeVisible()

            // Create 3 real synthetic staged tasks via the workbench API inside the authenticated session.
            const createResult = await page.evaluate(async ({ mediaBase, cover, vpName }) => {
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
                const payload = [
                    { ...base, cid: 1101, title: `${vpName}-任务A-将完成`, video: `${mediaBase}/video-a.mp4` },
                    { ...base, cid: 1102, title: `${vpName}-任务B-将失败`, video: `${mediaBase}/video-b.mp4` },
                    { ...base, cid: 1103, title: `${vpName}-任务C-将清理`, video: `${mediaBase}/video-c.mp4` },
                ]
                const res = await fetch('/api/createTask', {
                    method: 'POST',
                    headers: { 'Content-Type': 'application/json', 'X-Kamiya-CSRF': csrf },
                    body: JSON.stringify(payload),
                }).then(r => r.json())
                return res
            }, { mediaBase, cover, vpName: vp.name })
            expect(createResult.success).toBe(true)

            await page.goto(`${lanBase}/#/task`)
            await expect(page.locator('.task-item')).toHaveCount(3)

            // Wait for Task C to become ready before going offline.
            const cardC = page.locator('.task-item', { hasText: `${vp.name}-任务C-将清理` })
            await expect(cardC).toContainText('主机暂存 · 已就绪', { timeout: 15000 })
            const taskCId = Number(await cardC.getAttribute('data-task-id'))
            expect(taskCId).toBeGreaterThan(0)

            // Tag DOM nodes to prove in-place reconciliation preserves DOM elements instead of recreating the list.
            await page.evaluate(() => {
                document.querySelectorAll('.task-item').forEach((el, idx) => {
                    el.setAttribute('data-dom-marker', `preserved-${idx}`)
                })
            })

            const hitsAtStart = mediaHits
            void hitsAtStart

            // 1. Go offline -> list stays visible with honest stale/offline wording (no loading wipe).
            await page.evaluate(() => window.dispatchEvent(new Event('offline')))
            const syncBar = page.locator('.sync-status-bar')
            await expect(syncBar).toBeVisible()
            await expect(syncBar).toHaveAttribute('data-sync-state', 'offline')
            await expect(syncBar).toContainText('旧快照')
            await expect(page.locator('.task-item')).toHaveCount(3)

            // 2. Mutate real tasks on host while client is offline: A completes, B fails, C cleaned.
            releaseA?.()
            releaseB?.()
            const cleanRes = await fetch(`${adminBase}/api/lan/stage/clean`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ taskId: taskCId }),
            }).then(r => r.json()) as { success: boolean }
            expect(cleanRes.success).toBe(true)

            // Give the host a brief moment to finish A, fail B, and persist states.
            await page.waitForTimeout(1200)
            const hitsBeforeReconcile = mediaHits

            // 3. Simulate browser 'online' while host endpoints are still unreachable -> MUST NOT report synced!
            let blockHost = true
            await page.route('**/api/getTaskList*', route => blockHost ? route.abort('failed') : route.continue())
            await page.route('**/api/getActiveTask*', route => blockHost ? route.abort('failed') : route.continue())
            await page.route('**/api/health*', route => blockHost ? route.abort('failed') : route.continue())

            await page.evaluate(() => window.dispatchEvent(new Event('online')))
            await page.waitForTimeout(350)
            await expect(syncBar).toHaveAttribute('data-sync-state', 'offline')
            await expect(syncBar).toContainText('旧快照')
            await expect(page.locator('.sync-fresh-pill')).toHaveCount(0)

            // 4. Restore host reachability and fire a rapid burst of resume events -> MUST coalesce to 1 taskList fetch.
            blockHost = false
            let listFetchCount = 0
            await page.unroute('**/api/getTaskList*')
            await page.route('**/api/getTaskList*', route => {
                listFetchCount++
                return route.continue()
            })

            await page.evaluate(() => {
                window.dispatchEvent(new Event('online'))
                document.dispatchEvent(new Event('visibilitychange'))
                window.dispatchEvent(new Event('pageshow'))
                window.dispatchEvent(new Event('focus'))
            })

            const summaryBanner = page.locator('.reconcile-summary-banner')
            await expect(summaryBanner).toBeVisible({ timeout: 8000 })
            expect(listFetchCount).toBe(1)

            // Verify synced fresh pill, summary content, DOM preserved, zero duplicate tasks, zero extra upstream fetches.
            await expect(page.locator('.sync-fresh-pill')).toContainText('已同步')
            await expect(summaryBanner).toContainText('已完成')
            await expect(summaryBanner).toContainText('失败')
            await expect(summaryBanner).toContainText('已清理')
            await expect(page.locator('.task-item')).toHaveCount(3)
            const markers = await page.evaluate(() =>
                Array.from(document.querySelectorAll('.task-item')).map(el => el.getAttribute('data-dom-marker')),
            )
            expect(markers).toEqual(['preserved-0', 'preserved-1', 'preserved-2'])
            expect(mediaHits).toBe(hitsBeforeReconcile)

            // 5. Clicking jump button locates & highlights changed task.
            const jumpA = summaryBanner.locator('.reconcile-jump-btn.is-completed').first()
            await jumpA.click()
            const cardA = page.locator('.task-item', { hasText: `${vp.name}-任务A-将完成` })
            await expect(cardA).toHaveClass(/is-reconcile-highlight/)

            // 6. Dismiss summary -> go offline -> manual reconnect with NO changes -> stays silent!
            await summaryBanner.locator('.reconcile-dismiss-btn').click()
            await expect(summaryBanner).toBeHidden()
            await page.evaluate(() => window.dispatchEvent(new Event('offline')))
            await expect(syncBar).toHaveAttribute('data-sync-state', 'offline')
            await syncBar.locator('.sync-reconnect-btn').click()
            await expect(page.locator('.sync-fresh-pill')).toContainText('已同步')
            await expect(summaryBanner).toBeHidden()

            // Zero horizontal overflow on task screen.
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)

            // 7. Revoke session (real HTTP 401!) -> manual reconnect MUST show 401 unauthorized & never report synced!
            const revokeRes = await fetch(`${adminBase}/api/lan/sessions/revoke`, { method: 'POST' }).then(r => r.json()) as { success: boolean }
            expect(revokeRes.success).toBe(true)
            await page.evaluate(() => window.dispatchEvent(new Event('offline')))
            await expect(syncBar).toHaveAttribute('data-sync-state', 'offline')
            await syncBar.locator('.sync-reconnect-btn').click()
            await expect(syncBar).toHaveAttribute('data-sync-state', 'unauthorized', { timeout: 6000 })
            await expect(syncBar).toContainText('401')
            await expect(syncBar).toContainText('旧快照')
            await expect(syncBar.locator('.sync-reauth-btn')).toBeVisible()
            await expect(page.locator('.sync-fresh-pill')).toHaveCount(0)
            await expect(page.locator('.task-item')).toHaveCount(3)
            expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
        } finally {
            releaseA?.()
            releaseB?.()
            await ctx.close()
            mediaSrv.close()
        }
    })
}
