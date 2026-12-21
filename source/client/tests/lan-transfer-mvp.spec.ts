import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('局域网托管优化：本机 LAN 信息面板、staged 默认、直传流式 fMP4 与 Chromium 播放、安全 Range 续传、权限边界', async ({ page, browser }) => {
    const audioBytes = fs.readFileSync(path.resolve('../server/task/testdata/audio.m4a'))
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))

    let audioHits = 0
    let videoHits = 0

    const serveBytes = (req: http.IncomingMessage, res: http.ServerResponse, buf: Buffer, contentType: string) => {
        const range = req.headers.range
        res.setHeader('Accept-Ranges', 'bytes')
        res.setHeader('ETag', `"synth-${buf.length}"`)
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
        await page.route('**/api/checkLogin*', route => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ success: true, data: null }) }))
        await page.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: '合成局域网测试视频', desc: '', pic: cover, pubdate: 1792530000, duration: 1,
                    owner: { mid: 1, name: '合成UP', face: '' }, dimension: { width: 160, height: 90, rotate: 0 }, staff: [],
                    pages: [{ cid: 123, page: 1, part: 'P1', duration: 1, dimension: { width: 160, height: 90, rotate: 0 } }],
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
                        duration: 1,
                        video: [{ id: 80, codecid: 7, baseUrl: `${mediaBase}/video.mp4`, width: 160, height: 90, codecs: 'avc1.64001e', bandwidth: 100000 }],
                        audio: [{ id: 30280, baseUrl: `${mediaBase}/audio.m4a`, codecs: 'mp4a.40.2', bandwidth: 70000 }],
                        flac: null,
                    },
                },
            }),
        }))

        // 1. 设置下载目录并确认 LAN 默认关闭、且不提供 0.0.0.0，核验本机 LAN 信息面板
        await page.goto('/#/setting')
        const folderInput = page.getByLabel('保存位置', { exact: true })
        await folderInput.fill(dlRoot)
        await page.getByRole('button', { name: '保存', exact: true }).click()
        await expect(page.getByText('下载目录已保存')).toBeVisible()

        const lanSwitch = page.locator('#lan-enabled-switch')
        await expect(lanSwitch).not.toBeChecked()
        const bindOptions = await page.locator('#lan-bind-ip option').allTextContents()
        expect(bindOptions.some(t => t.includes('0.0.0.0'))).toBe(false)

        const infoPanel = page.locator('.lan-info-panel')
        await expect(infoPanel).toBeVisible()
        await expect(infoPanel).toContainText('监听状态')
        await expect(infoPanel).toContainText('网卡 / 网络名称')
        await expect(infoPanel).toContainText('MAC 地址')
        await expect(infoPanel).toContainText('本机 IPv4')
        await expect(infoPanel).toContainText('协商链路速率 (Link Speed)')
        // 确保面板不包含实时吞吐率字样
        const panelText = await infoPanel.innerText()
        expect(panelText).not.toContain('实时上传')
        expect(panelText).not.toContain('实时下载')
        expect(panelText).not.toContain('吞吐')
        await page.locator('.lan-refresh-btn').click()
        await expect(page.locator('.lan-refresh-btn')).toBeEnabled()
        await expect(infoPanel).toContainText('最后更新：')

        await lanSwitch.check()
        await page.locator('#lan-bind-ip').selectOption('127.0.0.1')
        await page.locator('#lan-port').fill('18611')
        await page.locator('.lan-save-btn').click()
        await expect(page.locator('.lan-status-summary')).toContainText('运行中：http://127.0.0.1:18611')
        await expect(infoPanel).toContainText('已启用（运行中）')
        await expect(infoPanel).toContainText('端口 18611')
        await expect(infoPanel).toContainText('http://127.0.0.1:18611/claim')

        // 2. 启用 LAN 后，下载弹窗默认交付方式应为 staged；切到 direct 时 MP4+弹幕 必须显式阻断
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await expect(page.getByRole('button', { name: '选择画质并下载', exact: true })).toBeEnabled()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()

        const dlDialog = page.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog).toBeVisible()
        await expect(dlDialog.locator('#delivery-mode')).toHaveValue('staged')

        await dlDialog.locator('#delivery-mode').selectOption('direct')
        await dlDialog.locator('#container-mode').selectOption('mp4')
        await dlDialog.locator('#include-danmaku').check()
        await expect(dlDialog.locator('.direct-mode-blocker')).toContainText('MP4 容器无法在单流直传中无损保留 ASS 弹幕')
        await expect(dlDialog.locator('.switch-to-mkv-btn')).toBeVisible()
        await expect(dlDialog.locator('.switch-to-staged-btn')).toBeVisible()
        await expect(dlDialog.getByRole('button', { name: '开始下载', exact: true })).toBeDisabled()

        // 取消弹幕 -> fMP4 流式合并直传可用，并提示不支持字节续传
        await dlDialog.locator('#include-danmaku').uncheck()
        await expect(dlDialog.locator('.direct-mode-blocker')).toHaveCount(0)
        await expect(dlDialog.locator('.direct-mode-notice')).toContainText('不支持字节断点续传')
        await expect(dlDialog.getByRole('button', { name: '开始下载', exact: true })).toBeEnabled()
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()

        await expect(page).toHaveURL(/#\/task/)
        const fmp4ClaimBox = page.locator('.lan-claim-box').first()
        await expect(fmp4ClaimBox).toBeVisible()
        const fmp4ClaimUrl = ((await fmp4ClaimBox.locator('.lan-claim-url').textContent()) || '').replace('领取地址：', '').trim()
        const fmp4Code = fmp4ClaimUrl.split('code=')[1]
        expect(videoHits).toBe(0)
        expect(audioHits).toBe(0)

        // 3. 目标设备独立上下文：打开领取页不泄漏敏感网卡信息，确认后流式 fMP4 可被 Chromium <video> 播放且主机零副本
        const targetCtx = await browser.newContext({ acceptDownloads: true })
        const targetPage = await targetCtx.newPage()
        const claimInfoResp = await targetPage.request.get(`http://127.0.0.1:18611/claim/api/info?code=${encodeURIComponent(fmp4Code)}`)
        const claimInfoText = await claimInfoResp.text()
        for (const forbidden of ['macAddress', 'networkName', 'linkSpeedDisplay', 'rxLinkSpeedMbps', 'activeConnections', '"interfaces"']) {
            expect(claimInfoText).not.toContain(forbidden)
        }

        await targetPage.goto(fmp4ClaimUrl)
        await expect(targetPage.locator('#mode-badge')).toContainText('直传流式封装')
        expect(videoHits).toBe(0)
        expect(audioHits).toBe(0)

        const [fmp4Dl] = await Promise.all([
            targetPage.waitForEvent('download'),
            targetPage.locator('#confirm-btn').click(),
        ])
        const fmp4Path = await fmp4Dl.path()
        expect(fmp4Path).toBeTruthy()
        const fmp4Bytes = fs.readFileSync(fmp4Path!)
        expect(fmp4Bytes.length).toBeGreaterThan(0)
        expect(fs.readdirSync(dlRoot).length).toBe(0)

        // 使用真实 Chromium <video> 校验 fMP4 播放器兼容性
        const videoCompat = await targetPage.evaluate(async (b64: string) => {
            const raw = Uint8Array.from(atob(b64), c => c.charCodeAt(0))
            const blob = new Blob([raw], { type: 'video/mp4' })
            const url = URL.createObjectURL(blob)
            const v = document.createElement('video')
            v.muted = true
            v.preload = 'auto'
            v.src = url
            try {
                await new Promise<void>((resolve, reject) => {
                    const timer = setTimeout(() => reject(new Error('video load timeout')), 6000)
                    v.onloadeddata = () => { clearTimeout(timer); resolve() }
                    v.onerror = () => { clearTimeout(timer); reject(new Error('video error ' + (v.error?.code ?? 'unknown'))) }
                })
                return { readyState: v.readyState, width: v.videoWidth, height: v.videoHeight, duration: v.duration, err: null }
            } finally {
                URL.revokeObjectURL(url)
            }
        }, fmp4Bytes.toString('base64'))
        expect(videoCompat.err).toBeNull()
        expect(videoCompat.readyState).toBeGreaterThanOrEqual(2)
        expect(videoCompat.width).toBeGreaterThan(0)
        expect(videoCompat.height).toBeGreaterThan(0)
        expect(videoCompat.duration).toBeGreaterThan(0.5)

        // 4. 单流直传音频 + 安全 Range 206 分段续传（字节完全一致且主机零副本）
        const vHitsBeforeAudio = videoHits
        const aHitsBeforeAudio = audioHits
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        await expect(dlDialog).toBeVisible()
        await dlDialog.locator('#delivery-mode').selectOption('direct')
        await dlDialog.locator('#download-mode').selectOption('audio')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(page).toHaveURL(/#\/task/)
        const audioClaimUrl = ((await page.locator('.lan-claim-box .lan-claim-url').first().textContent()) || '').replace('领取地址：', '').trim()
        const audioCode = audioClaimUrl.split('code=')[1]
        const confirmAudio = await (await targetPage.request.post('http://127.0.0.1:18611/claim/api/confirm', {
            data: { code: audioCode },
            headers: { 'Content-Type': 'application/json' },
        })).json() as { success: boolean; data: { downloadUrl: string } }
        expect(confirmAudio.success).toBe(true)
        const audioDlUrl = 'http://127.0.0.1:18611' + confirmAudio.data.downloadUrl
        const p1 = await targetPage.request.get(audioDlUrl, { headers: { Range: 'bytes=0-4095' } })
        expect(p1.status()).toBe(206)
        const p2 = await targetPage.request.get(audioDlUrl, { headers: { Range: 'bytes=4096-' } })
        expect(p2.status()).toBe(206)
        const reassembled = Buffer.concat([await p1.body(), await p2.body()])
        expect(Buffer.compare(reassembled, audioBytes)).toBe(0)
        expect(fs.readdirSync(dlRoot).length).toBe(0)
        expect(videoHits).toBe(vHitsBeforeAudio)
        expect(audioHits).toBeGreaterThan(aHitsBeforeAudio)

        // 5. 默认主机暂存模式（staged）：拉取一次，本机保存 + Range 206 + 撤销 + 清理
        const vBeforeStage = videoHits
        const aBeforeStage = audioHits
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        await expect(dlDialog).toBeVisible()
        await expect(dlDialog.locator('#delivery-mode')).toHaveValue('staged')
        await dlDialog.locator('#download-mode').selectOption('merge')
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
        expect(videoHits).toBe(vBeforeStage + 1)
        expect(audioHits).toBe(aBeforeStage + 1)

        const stagedRow = page.locator('.task-item', { hasText: '主机暂存 · 暂存就绪' }).first()
        const stagedSaveHref = await stagedRow.locator('.lan-save-local-btn').getAttribute('href')
        const hostSaveRange = await page.request.get(stagedSaveHref!, { headers: { Range: 'bytes=0-15' } })
        expect(hostSaveRange.status()).toBe(206)
        expect(hostSaveRange.headers()['etag']).toBeTruthy()

        await stagedRow.locator('.lan-claim-btn').click()
        const stagedClaimBox = stagedRow.locator('.lan-claim-box')
        await expect(stagedClaimBox).toBeVisible()
        const stagedUrl = ((await stagedClaimBox.locator('.lan-claim-url').textContent()) || '').replace('领取地址：', '').trim()
        await targetPage.goto(stagedUrl)
        const [stagedDl] = await Promise.all([
            targetPage.waitForEvent('download'),
            targetPage.locator('#confirm-btn').click(),
        ])
        expect(await stagedDl.path()).toBeTruthy()
        expect(videoHits).toBe(vBeforeStage + 1)
        expect(audioHits).toBe(aBeforeStage + 1)

        await stagedClaimBox.locator('.lan-revoke-btn').click()
        await expect(page.getByText('已撤销领取码')).toBeVisible()
        await targetPage.locator('#refresh-btn').click()
        await expect(targetPage.locator('#error-box')).toContainText('撤销')
        await expect(targetPage.locator('#confirm-btn')).toBeDisabled()

        await stagedRow.locator('.lan-clean-btn').click()
        await expect(page.locator('.lan-badge', { hasText: '主机暂存 · 已清理' })).toBeVisible()
        const stageDir = path.join(dlRoot, '.kamiyadown-staging')
        if (fs.existsSync(stageDir)) {
            expect(fs.readdirSync(stageDir).length).toBe(0)
        }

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
