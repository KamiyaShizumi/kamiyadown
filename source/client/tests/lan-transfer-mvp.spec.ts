import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('局域网托管 MVP：默认关闭、私网绑定、直传不留副本、主机暂存、权限拒绝与撤销清理', async ({ page, browser }) => {
    const audioBytes = fs.readFileSync(path.resolve('../server/task/testdata/audio.m4a'))
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))

    let audioHits = 0
    let videoHits = 0

    const serveBytes = (req: http.IncomingMessage, res: http.ServerResponse, buf: Buffer, contentType: string) => {
        const range = req.headers.range
        res.setHeader('Accept-Ranges', 'bytes')
        res.setHeader('Content-Type', contentType)
        if (range && range.startsWith('bytes=')) {
            const [sStr, eStr] = range.slice(6).split('-')
            const start = Number(sStr) || 0
            const end = eStr ? Math.min(Number(eStr), buf.length - 1) : buf.length - 1
            const slice = buf.subarray(start, end + 1)
            res.statusCode = 206
            res.setHeader('Content-Range', `bytes ${start}-${end}/${buf.length}`)
            res.setHeader('Content-Length', String(slice.length))
            res.end(slice)
            return
        }
        res.statusCode = 200
        res.setHeader('Content-Length', String(buf.length))
        res.end(buf)
    }

    const mediaSrv = http.createServer((req, res) => {
        if (req.url === '/audio.m4a') {
            audioHits++
            serveBytes(req, res, audioBytes, 'audio/mp4')
            return
        }
        if (req.url === '/video.mp4') {
            videoHits++
            serveBytes(req, res, videoBytes, 'video/mp4')
            return
        }
        res.statusCode = 404
        res.end()
    })
    await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
    const mediaPort = (mediaSrv.address() as { port: number }).port
    const mediaBase = `http://127.0.0.1:${mediaPort}`

    const dlRoot = fs.mkdtempSync(path.join(path.resolve('../../..'), 'lan-e2e-dl-'))

    try {
        // Mock only Bilibili upstream metadata APIs; let all /api/lan/*, /api/createTask, /api/saveStaged, /api/getTaskList hit real kamiyadown.exe
        await page.route('**/api/checkLogin*', route => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ success: true, data: null }) }))
        await page.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: '合成局域网测试视频', desc: '', pic: cover, pubdate: 1792530000, duration: 2,
                    owner: { mid: 1, name: '合成UP', face: '' }, dimension: { width: 640, height: 360, rotate: 0 }, staff: [],
                    pages: [{ cid: 123, page: 1, part: 'P1', duration: 2, dimension: { width: 640, height: 360, rotate: 0 } }],
                    ugc_season: null,
                },
            }),
        }))
        await page.route('**/api/getPlayInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    accept_quality: [80],
                    dash: {
                        duration: 2,
                        video: [{ id: 80, codecid: 12, baseUrl: `${mediaBase}/video.mp4`, width: 640, height: 360, codecs: 'hev1', bandwidth: 1000000 }],
                        audio: [{ id: 30280, baseUrl: `${mediaBase}/audio.m4a`, codecs: 'mp4a.40.2', bandwidth: 128000 }],
                        flac: null,
                    },
                },
            }),
        }))

        // 1. 设置下载目录并确认 LAN 默认关闭、且不提供 0.0.0.0
        await page.goto('/#/setting')
        const folderInput = page.getByLabel('保存位置', { exact: true })
        await folderInput.fill(dlRoot)
        await page.getByRole('button', { name: '保存', exact: true }).click()
        await expect(page.getByText('下载目录已保存')).toBeVisible()

        const lanSwitch = page.locator('#lan-enabled-switch')
        await expect(lanSwitch).not.toBeChecked()
        const bindOptions = await page.locator('#lan-bind-ip option').allTextContents()
        expect(bindOptions.some(t => t.includes('0.0.0.0'))).toBe(false)

        await lanSwitch.check()
        await page.locator('#lan-bind-ip').selectOption('127.0.0.1')
        await page.locator('#lan-port').fill('18611')
        await page.locator('.lan-save-btn').click()
        await expect(page.locator('.lan-status-summary')).toContainText('运行中：http://127.0.0.1:18611')

        // 2. 直传模式：音视频合并时阻断并提示改选暂存（禁止静默转存）；切仅音频后创建，确认前零拉取
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await expect(page.getByRole('button', { name: '选择画质并下载', exact: true })).toBeEnabled()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()

        const dlDialog = page.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog).toBeVisible()
        await dlDialog.locator('#delivery-mode').selectOption('direct')
        await expect(dlDialog.locator('.direct-mode-blocker')).toContainText('不支持直传')
        await expect(dlDialog.getByRole('button', { name: '开始下载', exact: true })).toBeDisabled()

        await dlDialog.locator('#download-mode').selectOption('audio')
        await expect(dlDialog.locator('.direct-mode-blocker')).toHaveCount(0)
        await expect(dlDialog.getByRole('button', { name: '开始下载', exact: true })).toBeEnabled()
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()

        await expect(page).toHaveURL(/#\/task/)
        const directClaimBox = page.locator('.lan-claim-box').first()
        await expect(directClaimBox).toBeVisible()
        const directUrlText = await directClaimBox.locator('.lan-claim-url').textContent() || ''
        const directClaimUrl = directUrlText.replace('领取地址：', '').trim()
        expect(directClaimUrl).toContain('http://127.0.0.1:18611/claim?code=')
        expect(audioHits).toBe(0)

        // 3. 目标设备独立上下文：打开领取页不触发拉取；确认领取并下载后字节一致且主机无副本
        const targetCtx = await browser.newContext({ acceptDownloads: true })
        const targetPage = await targetCtx.newPage()
        await targetPage.goto(directClaimUrl)
        await expect(targetPage.locator('#mode-badge')).toContainText('直传模式（主机不留副本）')
        expect(audioHits).toBe(0)

        const [directDl] = await Promise.all([
            targetPage.waitForEvent('download'),
            targetPage.locator('#confirm-btn').click(),
        ])
        const dlPath = await directDl.path()
        expect(dlPath).toBeTruthy()
        expect(Buffer.compare(fs.readFileSync(dlPath!), audioBytes)).toBe(0)
        expect(audioHits).toBe(1)
        expect(fs.readdirSync(dlRoot).length).toBe(0)

        // 4. 主机暂存模式：仅从上游拉取一次，当前设备点保存 + 目标设备领取同一成品，支持撤销与清理
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        await expect(dlDialog).toBeVisible()
        await dlDialog.locator('#download-mode').selectOption('merge')
        await dlDialog.locator('#delivery-mode').selectOption('staged')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()

        await expect(page).toHaveURL(/#\/task/)
        await expect.poll(async () => {
            const rows = (await (await page.request.get('/api/getTaskList?page=0&pageSize=10')).json()).data as any[]
            const staged = rows.find(r => r.deliveryMode === 'staged')
            if (staged?.status === 'error') throw new Error(`staged task failed: ${staged.errorMessage}`)
            return staged?.stageStatus
        }, { timeout: 15000 }).toBe('ready')
        await page.reload()
        await expect(page.locator('.lan-badge', { hasText: '主机暂存 · 暂存就绪' })).toBeVisible()
        expect(videoHits).toBe(1)
        expect(audioHits).toBe(2)

        const stagedSaveHref = await page.locator('.lan-save-local-btn').getAttribute('href')
        expect(stagedSaveHref).toContain('/api/saveStaged?id=')
        const hostSaveResp = await page.request.get(stagedSaveHref!)
        expect(hostSaveResp.status()).toBe(200)
        expect((await hostSaveResp.body()).length).toBeGreaterThan(0)

        await page.locator('.lan-claim-btn').first().click()
        const stagedClaimBox = page.locator('.lan-claim-box').first()
        await expect(stagedClaimBox).toBeVisible()
        const stagedUrl = ((await stagedClaimBox.locator('.lan-claim-url').textContent()) || '').replace('领取地址：', '').trim()
        await targetPage.goto(stagedUrl)
        const [stagedDl] = await Promise.all([
            targetPage.waitForEvent('download'),
            targetPage.locator('#confirm-btn').click(),
        ])
        expect(await stagedDl.path()).toBeTruthy()
        // Staged file served from host staging without re-fetching upstream
        expect(videoHits).toBe(1)
        expect(audioHits).toBe(2)

        // 撤销领取码 -> 目标设备刷新被拒绝
        await stagedClaimBox.locator('.lan-revoke-btn').click()
        await expect(page.getByText('已撤销领取码')).toBeVisible()
        await targetPage.locator('#refresh-btn').click()
        await expect(targetPage.locator('#error-box')).toContainText('撤销')
        await expect(targetPage.locator('#confirm-btn')).toBeDisabled()

        // 清理暂存 -> 磁盘文件删除
        await page.locator('.lan-clean-btn').click()
        await expect(page.locator('.lan-badge', { hasText: '主机暂存 · 已清理' })).toBeVisible()
        const stageDir = path.join(dlRoot, '.kamiyadown-staging')
        if (fs.existsSync(stageDir)) {
            expect(fs.readdirSync(stageDir).length).toBe(0)
        }

        // 5. 权限边界：LAN 端口禁止访问 /api/getFields；关闭 LAN 后端口停听
        const forbiddenAdmin = await targetPage.request.get('http://127.0.0.1:18611/api/getFields')
        expect(forbiddenAdmin.status()).toBe(404)
        await targetCtx.close()

        await page.goto('/#/setting')
        await page.locator('#lan-enabled-switch').uncheck()
        await page.locator('.lan-save-btn').click()
        await expect(page.locator('.lan-status-summary')).toContainText('当前状态：已关闭')
    } finally {
        mediaSrv.close()
        fs.rmSync(dlRoot, { recursive: true, force: true })
    }
})
