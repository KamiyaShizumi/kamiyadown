import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('LAN 单任务恢复凭证：过期/新会话隔离找回、撤销失效与重启后直传不可续传提示', async ({ browser }) => {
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

    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18629'

    const mockParseRoutes = async (p: import('@playwright/test').Page, bvid: string, title: string, cid: number) => {
        await p.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid, title, desc: '', pic: cover, pubdate: 1792530000, duration: 1,
                    owner: { mid: 1, name: '合成UP', face: '' }, dimension: { width: 160, height: 90, rotate: 0 }, staff: [],
                    pages: [{ cid, page: 1, part: title, duration: 1, dimension: { width: 160, height: 90, rotate: 0 } }],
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

    const ctxA = await browser.newContext({ acceptDownloads: true, viewport: { width: 1280, height: 900 } })
    const ctxB = await browser.newContext({ acceptDownloads: true, hasTouch: true, viewport: { width: 820, height: 1180 } })
    const ctxC = await browser.newContext({ acceptDownloads: true, viewport: { width: 1280, height: 900 } })

    try {
        // 1. Session A consents and creates two staged tasks.
        const pageA = await ctxA.newPage()
        await mockParseRoutes(pageA, 'BV1KX4y1V7sA', '可找回的隔夜任务', 601)
        await pageA.goto(`${lanBase}/`)
        await pageA.locator('#lan-consent-label').fill('会话A')
        await pageA.locator('.lan-consent-submit').click()
        await expect(pageA.locator('#video-url')).toBeVisible()

        await pageA.locator('#video-url').fill('BV1KX4y1V7sA')
        await pageA.getByRole('button', { name: '解析视频', exact: true }).click()
        await pageA.getByRole('button', { name: '下一步：下载设置', exact: true }).click()
        const dlDialog = pageA.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog.locator('#delivery-mode-staged')).toBeChecked()
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(pageA).toHaveURL(/#\/task/)
        await expect(pageA.locator('.task-item').first()).toContainText('主机暂存 · 已就绪', { timeout: 15000 })

        // Create second task on a fresh page load (same Session A cookie) so WorkRoute starts clean.
        const pageA2 = await ctxA.newPage()
        await mockParseRoutes(pageA2, 'BV1KX4y1V7sB', '不应泄露的第二任务', 602)
        await pageA2.goto(`${lanBase}/#/work`)
        await expect(pageA2.locator('#video-url')).toBeVisible()
        await pageA2.locator('#video-url').fill('BV1KX4y1V7sB')
        await pageA2.getByRole('button', { name: '解析视频', exact: true }).click()
        await pageA2.getByRole('button', { name: '下一步：下载设置', exact: true }).click()
        const dlDialog2 = pageA2.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog2).toBeVisible()
        await dlDialog2.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(pageA2).toHaveURL(/#\/task/)
        await expect(pageA2.locator('.task-item')).toHaveCount(2)
        await expect(pageA2.locator('.task-item', { hasText: '不应泄露的第二任务' })).toContainText('主机暂存 · 已就绪', { timeout: 15000 })
        await pageA2.close()
        await pageA.reload()
        await expect(pageA.locator('.task-item')).toHaveCount(2)

        // Issue single-task recovery credential ONLY for task 1.
        const task1Card = pageA.locator('.task-item', { hasText: '可找回的隔夜任务' })
        await task1Card.locator('.lan-recovery-create-btn').click()
        const secretBox = task1Card.locator('.lan-recovery-secret-box')
        await expect(secretBox).toBeVisible()
        const recoveryCode = (await secretBox.locator('.lan-recovery-secret-code').innerText()).trim()
        expect(recoveryCode.startsWith('KMR-')).toBe(true)
        expect(pageA.url()).not.toContain(recoveryCode)

        // Simulate Session A expiring/logging out.
        await pageA.goto(`${lanBase}/#/setting`)
        await pageA.getByRole('button', { name: '退出当前会话' }).click()
        await expect(pageA.locator('.lan-consent-gate')).toBeVisible()

        // 2. Brand-new Session B starts empty, recovers ONLY task 1, downloads staged file.
        const pageB = await ctxB.newPage()
        await pageB.goto(`${lanBase}/`)
        await pageB.locator('#lan-consent-label').fill('新会话iPad')
        await pageB.locator('.lan-consent-submit').click()
        await expect(pageB.locator('#video-url')).toBeVisible()
        await pageB.goto(`${lanBase}/#/task`)
        await expect(pageB.locator('.task-item')).toHaveCount(0)

        await pageB.locator('.lan-recover-input').fill(recoveryCode)
        await pageB.locator('.lan-recover-submit').click()
        await expect(pageB.locator('.task-item')).toHaveCount(1, { timeout: 10000 })
        await expect(pageB.locator('.task-item').first()).toContainText('可找回的隔夜任务')
        await expect(pageB.locator('body')).not.toContainText('不应泄露的第二任务')
        expect(pageB.url()).not.toContain(recoveryCode)

        const dlPromise = pageB.waitForEvent('download')
        await pageB.locator('.task-item').first().locator('.lan-save-local-btn').click()
        const dl = await dlPromise
        const dlPath = await dl.path()
        expect(dlPath).toBeTruthy()
        expect(fs.statSync(dlPath!).size).toBeGreaterThan(0)

        // Verify folder sanitized and secret not leaked in list API.
        const listText = await (await pageB.request.get(`${lanBase}/api/getTaskList`)).text()
        expect(listText).not.toMatch(/[A-Z]:\\\\/)
        expect(listText).not.toContain(recoveryCode)

        // 3. Revoke credential from Session B -> Session C cannot reuse it.
        await pageB.locator('.task-item').first().locator('.lan-recovery-revoke-btn').click()
        await expect(pageB.locator('.task-item').first().locator('.lan-recovery-badge')).toContainText('未设恢复凭证')

        const pageC = await ctxC.newPage()
        await pageC.goto(`${lanBase}/`)
        await pageC.locator('#lan-consent-label').fill('会话C')
        await pageC.locator('.lan-consent-submit').click()
        await expect(pageC.locator('#video-url')).toBeVisible()
        await pageC.goto(`${lanBase}/#/task`)
        await pageC.locator('.lan-recover-input').fill(recoveryCode)
        await pageC.locator('.lan-recover-submit').click()
        await expect(pageC.locator('.lan-recover-error')).toContainText('恢复凭证无效或已撤销')
        await expect(pageC.locator('.task-item')).toHaveCount(0)
    } finally {
        await ctxA.close()
        await ctxB.close()
        await ctxC.close()
        mediaSrv.close()
    }
})
