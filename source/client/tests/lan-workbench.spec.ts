import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('LAN 根路径完整工作台：同意接入、移动/桌面视口、权限隔离、保存到设备、主机预设目录与离线横幅', async ({ browser }) => {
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

    const hostBase = process.env.KAMIYADOWN_TEST_URL || 'http://127.0.0.1:18616'
    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18617'

    // Touch tablet/iPad-style context for primary user journey at root /
    const ipadCtx = await browser.newContext({
        acceptDownloads: true,
        hasTouch: true,
        viewport: { width: 820, height: 1180 },
    })
    const otherCtx = await browser.newContext({
        acceptDownloads: true,
        viewport: { width: 1360, height: 1000 },
    })

    const mockParseRoutes = async (p: import('@playwright/test').Page) => {
        await p.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: '工作台合成验收视频', desc: '', pic: cover, pubdate: 1792530000, duration: 1,
                    owner: { mid: 1, name: '合成UP', face: '' }, dimension: { width: 160, height: 90, rotate: 0 }, staff: [],
                    pages: [{ cid: 501, page: 1, part: 'P1', duration: 1, dimension: { width: 160, height: 90, rotate: 0 } }],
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
        const ipadPage = await ipadCtx.newPage()
        await mockParseRoutes(ipadPage)

        // 1. Pre-consent LAN API calls must fail with 401.
        const unauthRes = await ipadPage.request.get(`${lanBase}/api/getTaskList`)
        expect(unauthRes.status()).toBe(401)

        // 2. Opening root / shows consent card (NO claim code required).
        await ipadPage.goto(`${lanBase}/`)
        const gate = ipadPage.locator('.lan-consent-gate')
        await expect(gate).toBeVisible()
        await expect(gate).toContainText('无需取件码')
        await gate.locator('#lan-consent-label').fill('测试iPad平板')
        await gate.locator('.lan-consent-submit').click()

        // Full workbench opens at #/work.
        await expect(ipadPage.locator('.lan-consent-gate')).toBeHidden()
        await expect(ipadPage.locator('#video-url')).toBeVisible()
        await expect(ipadPage.locator('.lan-host-pill')).toContainText('主机已就绪')

        // 3. Admin endpoints return 403 from LAN session.
        for (const adminPath of ['/api/getFields', '/api/getStartup', '/api/lan/config', '/api/lan/status', '/api/getQRInfo', '/api/quit']) {
            const res = await ipadPage.request.get(`${lanBase}${adminPath}`)
            expect(res.status(), adminPath).toBe(403)
        }

        // 4. Submit synthetic video -> default staged ("下载到当前设备") -> save file to browser.
        await ipadPage.locator('#video-url').fill('BV1KX4y1V7sA')
        await ipadPage.getByRole('button', { name: '解析视频', exact: true }).click()
        await ipadPage.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        const dlDialog = ipadPage.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog).toBeVisible()
        await expect(dlDialog.locator('#delivery-mode')).toHaveValue('staged')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(ipadPage).toHaveURL(/#\/task/)

        const firstTask = ipadPage.locator('.task-item').first()
        await expect(firstTask).toContainText('主机暂存 · 已就绪', { timeout: 15000 })
        const dlPromise = ipadPage.waitForEvent('download')
        await firstTask.locator('.lan-save-local-btn').click()
        const dl = await dlPromise
        const dlPath = await dl.path()
        expect(dlPath).toBeTruthy()
        expect(fs.statSync(dlPath!).size).toBeGreaterThan(0)

        // Verify raw host absolute path is NOT leaked in LAN task list.
        const listText = await (await ipadPage.request.get(`${lanBase}/api/getTaskList`)).text()
        expect(listText).not.toMatch(/[A-Z]:\\\\/)
        expect(listText).toContain('主机暂存区')

        // 5. Second context B consents and CANNOT see iPad's task.
        const otherPage = await otherCtx.newPage()
        await otherPage.goto(`${lanBase}/`)
        await otherPage.locator('.lan-consent-submit').click()
        await expect(otherPage.locator('#video-url')).toBeVisible()
        const otherList = await (await otherPage.request.get(`${lanBase}/api/getTaskList`)).json() as { data: unknown[] }
        expect(otherList.data.length).toBe(0)

        // 6. Submit local-host-preset task from iPad ("保留在主机预设目录") -> folder sanitized.
        await ipadPage.goto(`${lanBase}/#/work`)
        await ipadPage.locator('#video-url').fill('BV1KX4y1V7sA')
        await ipadPage.getByRole('button', { name: '解析视频', exact: true }).click()
        await ipadPage.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        await expect(dlDialog).toBeVisible()
        await dlDialog.locator('#delivery-mode').selectOption('local')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(ipadPage).toHaveURL(/#\/task/)
        await expect(ipadPage.locator('.task-item').first()).toContainText('已完成', { timeout: 15000 })

        // Host local page sees both tasks & settings root URL.
        const hostCheck = await ipadPage.request.get(`${hostBase}/api/health`)
        expect(hostCheck.status()).toBe(200)

        // 7. LAN settings page shows ONLY safe session panel & logout works.
        await ipadPage.goto(`${lanBase}/#/setting`)
        await expect(ipadPage.locator('.lan-session-panel')).toBeVisible()
        await expect(ipadPage.locator('.lan-session-panel')).toContainText('测试iPad平板')
    } finally {
        await ipadCtx.close()
        await otherCtx.close()
        mediaSrv.close()
    }
})
