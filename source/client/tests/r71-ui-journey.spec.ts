import { expect, test } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'

const cover = 'https://example.com/cover.jpg'

test('r71 full UI/IA journey: desktop + keyboard + destination flow + claim + mobile overflow', async ({ browser }) => {
    test.setTimeout(60000)
    const baseURL = process.env.R71_BASE_URL
    const lanURL = process.env.R71_LAN_URL
    const vPath = process.env.R71_SYNTH_VIDEO
    const aPath = process.env.R71_SYNTH_AUDIO
    if (!baseURL || !lanURL || !vPath || !aPath) {
        test.skip(true, 'Missing R71_* env vars')
        return
    }
    const videoBytes = fs.readFileSync(vPath)
    const audioBytes = fs.readFileSync(aPath)

    const mediaSrv = http.createServer((req, res) => {
        if (req.url === '/video.mp4' || req.url === '/v.mp4') {
            res.writeHead(200, { 'Content-Type': 'video/mp4', 'Accept-Ranges': 'bytes', 'ETag': '"r71-j-v"', 'Content-Length': String(videoBytes.length) })
            if (req.url === '/v.mp4') {
                const chunk = 64 * 1024
                let off = 0
                const pump = () => {
                    if (req.destroyed || res.writableEnded) return
                    if (off >= videoBytes.length) { res.end(); return }
                    const stop = Math.min(videoBytes.length, off + chunk)
                    res.write(videoBytes.subarray(off, stop))
                    off = stop
                    setTimeout(pump, 30)
                }
                pump()
                return
            }
            res.end(videoBytes)
            return
        }
        if (req.url === '/audio.m4a') {
            res.writeHead(200, { 'Content-Type': 'audio/mp4', 'Accept-Ranges': 'bytes', 'ETag': '"r71-j-a"', 'Content-Length': String(audioBytes.length) })
            res.end(audioBytes)
            return
        }
        if (req.url === '/a.m4a') {
            res.writeHead(429, { 'Retry-After': '4', 'Content-Type': 'text/plain' })
            res.end('rate limited')
            return
        }
        if (req.url === '/fail.mp4') {
            res.writeHead(500, { 'Content-Type': 'text/plain' })
            res.end('synth error')
            return
        }
        res.writeHead(404)
        res.end()
    })
    await new Promise<void>(r => mediaSrv.listen(0, '127.0.0.1', r))
    const mediaBase = `http://127.0.0.1:${(mediaSrv.address() as { port: number }).port}`

    const mockAuth = async (p: import('@playwright/test').Page) => {
        await p.route('**/api/checkLogin', r => r.fulfill({ contentType: 'application/json', body: JSON.stringify({ success: true, message: 'ok' }) }))
    }
    const mockParse = async (p: import('@playwright/test').Page) => {
        await p.route('**/api/getVideoInfo*', r => r.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: 'R71 端到端合成验收视频', desc: '合成说明', pic: cover,
                    pubdate: 1792530000, duration: 2, owner: { mid: 1, name: '合成UP主', face: '' },
                    dimension: { width: 640, height: 360, rotate: 0 }, staff: [],
                    pages: [{ cid: 901, page: 1, part: '测试分集', duration: 2, dimension: { width: 640, height: 360, rotate: 0 } }],
                    ugc_season: null,
                },
            }),
        }))
        await p.route('**/api/getPlayInfo*', r => r.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    accept_quality: [80],
                    dash: {
                        duration: 2,
                        video: [{ id: 80, codecid: 7, baseUrl: `${mediaBase}/video.mp4`, width: 640, height: 360, codecs: 'avc1.64001e', bandwidth: 500000 }],
                        audio: [{ id: 30280, baseUrl: `${mediaBase}/audio.m4a`, codecs: 'mp4a.40.2', bandwidth: 128000 }],
                        flac: null,
                    },
                },
            }),
        }))
    }

    try {
        // --- 1. Desktop journey (1360x900) ---
        const dCtx = await browser.newContext({ viewport: { width: 1360, height: 900 }, acceptDownloads: true, locale: 'zh-CN' })
        const page = await dCtx.newPage()
        await mockAuth(page)
        await mockParse(page)
        await page.request.post(`${baseURL}/api/saveFields`, { data: [['download_threads', '4']] })

        await page.goto(`${baseURL}/#/work`)
        await expect(page.getByRole('heading', { name: '新建下载', exact: true })).toBeVisible()
        await expect(page.locator('.primary-nav a[aria-current="page"]')).toContainText('新建下载')
        await expect(page.locator('.bottom-nav')).toBeHidden()

        // Keyboard Tab focus check
        await page.keyboard.press('Tab')
        const focusedTag = await page.evaluate(() => document.activeElement?.tagName || '')
        expect(focusedTag.length).toBeGreaterThan(0)

        // Parse & open download modal
        await page.fill('#video-url', 'BV1KX4y1V7sA')
        await page.press('#video-url', 'Enter')
        await page.locator('.video-detail-panel').waitFor({ state: 'visible' })
        const firstEp = page.locator('.video-item-btn').first()
        if ((await firstEp.getAttribute('aria-pressed')) !== 'true') {
            await firstEp.click()
        }
        await page.getByRole('button', { name: '下一步：下载设置' }).click()
        const modal = page.locator('.download-dialog.show')
        await expect(modal).toBeVisible()

        // Choice cards radiogroup with keyboard arrows
        await expect(modal.locator('#delivery-mode-staged')).toBeChecked()
        await modal.locator('#delivery-mode-staged').focus()
        await page.keyboard.press('ArrowDown')
        await expect(modal.locator('#delivery-mode-direct')).toBeChecked()
        await expect(modal.locator('.modal-destination-line')).toContainText('主机不保留副本')
        await page.keyboard.press('ArrowUp')
        await expect(modal.locator('#delivery-mode-staged')).toBeChecked()
        await expect(modal.locator('.modal-destination-line')).toContainText('主机暂存区')

        // Submit staged task
        await modal.getByRole('button', { name: '开始下载' }).click()
        await expect(page.getByRole('heading', { name: '任务队列', exact: true })).toBeVisible()
        await expect(page.locator('.primary-nav a[aria-current="page"]')).toContainText('任务队列')

        // Wait for staged task to become ready & verify destination line + download
        const stagedCard = page.locator('.task-item').filter({ hasText: '测试分集' }).first()
        await expect(stagedCard.locator('.task-destination[data-destination="staged"]')).toBeVisible()
        const saveBtn = stagedCard.locator('.lan-save-local-btn')
        await expect(saveBtn).toBeVisible({ timeout: 15000 })
        const [dl] = await Promise.all([page.waitForEvent('download'), saveBtn.click()])
        const dlPath = await dl.path()
        expect(dlPath && fs.statSync(dlPath).size > 0).toBe(true)

        // Create real claim for /claim page verification
        const listJson = await (await page.request.get(`${baseURL}/api/getTaskList?page=0&pageSize=20`)).json()
        const stagedRow = listJson.data.find((t: { deliveryMode: string }) => t.deliveryMode === 'staged')
        expect(stagedRow).toBeTruthy()
        const claimRes = await (await page.request.post(`${baseURL}/api/lan/claims/create`, { data: { taskId: stagedRow.id } })).json()
        expect(claimRes.success).toBe(true)
        const claimCode: string = claimRes.data.code

        // Direct 429 interrupted task semantics check
        const d429 = await (await page.request.post(`${baseURL}/api/createTask`, {
            data: [{
                bvid: 'BV1KX4y1V7sA', cid: 902, format: 80, title: 'R71_Direct429',
                owner: '合成UP主', cover, video: `${mediaBase}/v.mp4`, audio: `${mediaBase}/a.m4a`,
                outputExt: '.mp4', downloadType: 'merge', deliveryMode: 'direct', directBufferTier: 'medium', duration: 2,
            }],
        })).json()
        const dClaim = d429.data.claims[0]
        const dConf = await (await page.request.post(`${lanURL}/claim/api/confirm`, { data: { code: dClaim.code } })).json()
        const dResp = await page.request.get(`${lanURL}${dConf.data.downloadUrl}`)
        expect(dResp.status()).toBe(429)

        await page.reload()
        const p429 = page.locator(`[data-task-id="${dClaim.taskId}"] [data-direct-429="true"]`)
        await expect(p429).toBeVisible()
        await expect(p429).toContainText('当前活跃：0 路')
        await expect(p429).toContainText('限流后上限：1 路')
        await expect(p429).toContainText('已选档位上限：4 路')
        await expect(p429).toHaveAttribute('data-cooldown-state', 'expired', { timeout: 9000 })
        await expect(p429).toContainText('原任务不会自动恢复')

        // Error task -> single retry receipt
        await page.request.post(`${baseURL}/api/createTask`, {
            data: [{
                bvid: 'BV1KX4y1V7sA', cid: 901, format: 80, title: 'R71_Error_Retry',
                owner: '合成UP主', cover, video: `${mediaBase}/fail.mp4`, audio: '',
                outputExt: '.mp4', downloadType: 'video', deliveryMode: 'local', duration: 2,
            }],
        })
        await page.reload()
        const errCard = page.locator('.task-item').filter({ hasText: 'R71_Error_Retry' }).first()
        await expect(errCard.locator('.task-retry-one-btn')).toBeVisible({ timeout: 10000 })
        await errCard.locator('.task-retry-one-btn').click()
        await expect(errCard).toContainText(/已新建|已有重试|已完成/, { timeout: 10000 })

        // Settings sticky nav present on desktop
        await page.goto(`${baseURL}/#/setting`)
        await expect(page.locator('.settings-nav')).toBeVisible()
        await dCtx.close()

        // --- 2. Mobile 390x844 overflow + bottom nav + LAN consent + independent /claim ---
        const mCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, acceptDownloads: true, locale: 'zh-CN' })
        const mPage = await mCtx.newPage()
        await mockAuth(mPage)
        for (const hash of ['#/work', '#/task', '#/setting', '#/error']) {
            await mPage.goto(`${baseURL}/${hash}`)
            await mPage.waitForTimeout(300)
            const overflow = await mPage.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
            expect(overflow, `horizontal overflow on ${hash}`).toBe(false)
            if (hash !== '#/error') {
                await expect(mPage.locator('.bottom-nav')).toBeVisible()
            }
        }

        // LAN consent gate -> authorize -> scoped task list
        await mPage.goto(`${lanURL}/`)
        await expect(mPage.locator('.lan-consent-card')).toBeVisible()
        expect(await mPage.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)).toBe(false)
        await mPage.locator('.lan-consent-submit').click()
        await expect(mPage.getByRole('heading', { name: '新建下载', exact: true })).toBeVisible({ timeout: 10000 })
        await mPage.locator('.bottom-nav a[href="#/task"]').click()
        await expect(mPage.getByRole('heading', { name: '任务队列', exact: true })).toBeVisible()
        await mCtx.close()

        // Independent /claim page with real claim code -> confirm -> download completes
        const cCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, acceptDownloads: true, locale: 'zh-CN' })
        const cPage = await cCtx.newPage()
        await cPage.goto(`${lanURL}/claim`)
        await cPage.fill('#code-input', claimCode)
        await cPage.getByRole('button', { name: '查询' }).click()
        await expect(cPage.locator('#info-card')).toBeVisible()
        await expect(cPage.locator('.dest-line')).toContainText('当前设备')
        expect(await cPage.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)).toBe(false)
        const [cDl] = await Promise.all([
            cPage.waitForEvent('download'),
            cPage.locator('#confirm-btn').click(),
        ])
        const cDlPath = await cDl.path()
        expect(cDlPath && fs.statSync(cDlPath).size > 0).toBe(true)
        await cCtx.close()
    } finally {
        await new Promise<void>(r => mediaSrv.close(() => r()))
    }
})
