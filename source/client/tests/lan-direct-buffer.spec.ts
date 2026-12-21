import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('直传主机缓冲三档：UI 展示、默认 staged/中档、小档 Range、中档 fMP4 播放、大档取消回收至 0 B', async ({ page, browser }) => {
    const audioBytes = fs.readFileSync(path.resolve('../server/task/testdata/audio.m4a'))
    const videoBytes = fs.readFileSync(path.resolve('../server/task/testdata/video.mp4'))

    let releaseSlow!: () => void
    const slowGate = new Promise<void>(resolve => { releaseSlow = resolve })

    const serveBytes = (req: http.IncomingMessage, res: http.ServerResponse, buf: Buffer, contentType: string) => {
        const range = req.headers.range
        res.setHeader('Accept-Ranges', 'bytes')
        res.setHeader('ETag', `"buf-${buf.length}"`)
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
            serveBytes(req, res, audioBytes, 'audio/mp4')
            return
        }
        if (req.url === '/video.mp4') {
            serveBytes(req, res, videoBytes, 'video/mp4')
            return
        }
        if (req.url === '/slow.m4a') {
            res.setHeader('Accept-Ranges', 'bytes')
            res.setHeader('Content-Type', 'audio/mp4')
            res.setHeader('Content-Length', String(8 * 1024 * 1024))
            res.writeHead(200)
            const chunk = Buffer.alloc(64 * 1024, 0x41)
            let closed = false
            req.on('close', () => { closed = true })
            const pump = async () => {
                for (let i = 0; i < 64 && !closed; i++) {
                    if (!res.write(chunk)) {
                        await new Promise<void>(r => res.once('drain', r))
                    }
                    if (i === 4) {
                        await Promise.race([slowGate, new Promise<void>(r => req.once('close', () => r()))])
                    }
                }
                if (!closed) res.end()
            }
            void pump()
            return
        }
        res.statusCode = 404
        res.end()
    })
    await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
    const mediaPort = (mediaSrv.address() as { port: number }).port
    const mediaBase = `http://127.0.0.1:${mediaPort}`
    let audioTarget = `${mediaBase}/audio.m4a`

    const dlRoot = fs.mkdtempSync(path.join(path.resolve('../../..'), 'lan-buf-dl-'))

    try {
        await page.route('**/api/checkLogin*', route => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ success: true, data: null }) }))
        await page.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: '直传缓冲合成测试', desc: '', pic: cover, pubdate: 1792530000, duration: 1,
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
                        audio: [{ id: 30280, baseUrl: audioTarget, codecs: 'mp4a.40.2', bandwidth: 70000 }],
                        flac: null,
                    },
                },
            }),
        }))

        // 1. 开启 LAN 并检查设置页直传主机内存缓冲与链路速率面板
        await page.goto('/#/setting')
        await page.getByLabel('保存位置', { exact: true }).fill(dlRoot)
        await page.getByRole('button', { name: '保存', exact: true }).click()
        await expect(page.getByText('下载目录已保存')).toBeVisible()

        await page.locator('#lan-enabled-switch').check()
        await page.locator('#lan-bind-ip').selectOption('127.0.0.1')
        await page.locator('#lan-port').fill('18613')
        await page.locator('.lan-save-btn').click()
        await expect(page.locator('.lan-info-panel')).toContainText('已启用（运行中）')
        await expect(page.locator('.lan-info-panel')).toContainText('协商链路速率 (Link Speed)')
        await expect(page.locator('.lan-info-panel')).toContainText('直传主机内存缓冲')
        await expect(page.locator('.lan-info-panel')).toContainText('0 B / 96.0 MB')

        // 2. 验证下载弹窗默认 staged；切到 direct 后默认中档（16 MiB），三档文案准确
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()

        const dlDialog = page.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog).toBeVisible()
        await expect(dlDialog.locator('#delivery-mode')).toHaveValue('staged')

        await dlDialog.locator('#delivery-mode').selectOption('direct')
        const tierSelect = dlDialog.locator('#direct-buffer-tier')
        await expect(tierSelect).toBeVisible()
        await expect(tierSelect).toHaveValue('medium')
        await expect(dlDialog.locator('.direct-buffer-spec')).toContainText('16 MiB')
        await expect(dlDialog.locator('.direct-buffer-spec')).toContainText('256 KiB')
        await expect(dlDialog.locator('.direct-buffer-spec')).toContainText('96 MiB')
        await expect(dlDialog.locator('.direct-buffer-spec')).toContainText('临时磁盘占用：0 B')

        await tierSelect.selectOption('large')
        await expect(dlDialog.locator('.direct-buffer-spec')).toContainText('48 MiB')
        await expect(dlDialog.locator('.direct-buffer-spec')).toContainText('不改变网卡协商速率、不保证更快')

        // 3. 中档（16 MiB）直传 FFmpeg fMP4 流式合并 -> Chromium <video> 可播放，主机零副本
        await tierSelect.selectOption('medium')
        await dlDialog.locator('#download-mode').selectOption('merge')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(page).toHaveURL(/#\/task/)

        const fmp4ClaimUrl = ((await page.locator('.lan-claim-box .lan-claim-url').first().textContent()) || '').replace('领取地址：', '').trim()
        const fmp4Code = fmp4ClaimUrl.split('code=')[1]
        const targetCtx = await browser.newContext({ acceptDownloads: true })
        const targetPage = await targetCtx.newPage()

        // 验证 /claim/api/info 不泄漏主机缓冲与网卡字段
        const infoText = await (await targetPage.request.get(`http://127.0.0.1:18613/claim/api/info?code=${encodeURIComponent(fmp4Code)}`)).text()
        for (const forbidden of ['macAddress', 'networkName', 'linkSpeedDisplay', 'directBufferCapBytes', 'directBufferInUseBytes']) {
            expect(infoText).not.toContain(forbidden)
        }

        const confirmFmp4 = await (await targetPage.request.post('http://127.0.0.1:18613/claim/api/confirm', {
            data: { code: fmp4Code },
            headers: { 'Content-Type': 'application/json' },
        })).json() as { success: boolean; data: { downloadUrl: string } }
        const fmp4Resp = await targetPage.request.get('http://127.0.0.1:18613' + confirmFmp4.data.downloadUrl)
        expect(fmp4Resp.status()).toBe(200)
        expect(fmp4Resp.headers()['x-kamiyadown-direct-buffer']).toBe('medium')
        expect(fmp4Resp.headers()['x-kamiyadown-stream-mux']).toBe('fmp4')
        const fmp4Bytes = await fmp4Resp.body()
        expect(fs.readdirSync(dlRoot).length).toBe(0)

        const compat = await targetPage.evaluate(async (b64: string) => {
            const raw = Uint8Array.from(atob(b64), c => c.charCodeAt(0))
            const url = URL.createObjectURL(new Blob([raw], { type: 'video/mp4' }))
            const v = document.createElement('video')
            v.muted = true
            v.preload = 'auto'
            v.src = url
            try {
                await new Promise<void>((resolve, reject) => {
                    const timer = setTimeout(() => reject(new Error('timeout')), 6000)
                    v.onloadeddata = () => { clearTimeout(timer); resolve() }
                    v.onerror = () => { clearTimeout(timer); reject(new Error('err')) }
                })
                return { readyState: v.readyState, w: v.videoWidth, h: v.videoHeight, d: v.duration }
            } finally {
                URL.revokeObjectURL(url)
            }
        }, fmp4Bytes.toString('base64'))
        expect(compat.readyState).toBeGreaterThanOrEqual(2)
        expect(compat.w).toBeGreaterThan(0)
        expect(compat.d).toBeGreaterThan(0.5)

        // 4. 小档（4 MiB）直传音频 -> Range 206 续传字节一致，主机零副本
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        await expect(dlDialog).toBeVisible()
        await dlDialog.locator('#delivery-mode').selectOption('direct')
        await dlDialog.locator('#download-mode').selectOption('audio')
        await dlDialog.locator('#direct-buffer-tier').selectOption('small')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(page).toHaveURL(/#\/task/)

        const smallClaimUrl = ((await page.locator('.lan-claim-box .lan-claim-url').first().textContent()) || '').replace('领取地址：', '').trim()
        const smallCode = smallClaimUrl.split('code=')[1]
        const confirmSmall = await (await targetPage.request.post('http://127.0.0.1:18613/claim/api/confirm', {
            data: { code: smallCode },
            headers: { 'Content-Type': 'application/json' },
        })).json() as { success: boolean; data: { downloadUrl: string } }
        const smallUrl = 'http://127.0.0.1:18613' + confirmSmall.data.downloadUrl
        const p1 = await targetPage.request.get(smallUrl, { headers: { Range: 'bytes=0-4095' } })
        expect(p1.status()).toBe(206)
        expect(p1.headers()['x-kamiyadown-direct-buffer']).toBe('small')
        const p2 = await targetPage.request.get(smallUrl, { headers: { Range: 'bytes=4096-' } })
        expect(p2.status()).toBe(206)
        expect(Buffer.compare(Buffer.concat([await p1.body(), await p2.body()]), audioBytes)).toBe(0)
        expect(fs.readdirSync(dlRoot).length).toBe(0)

        // 5. 大档（48 MiB）慢流直传 -> 撤销取消 -> 主机内存缓冲立即回收到 0 B，零落盘
        audioTarget = `${mediaBase}/slow.m4a`
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        await expect(dlDialog).toBeVisible()
        await dlDialog.locator('#delivery-mode').selectOption('direct')
        await dlDialog.locator('#download-mode').selectOption('audio')
        await dlDialog.locator('#direct-buffer-tier').selectOption('large')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(page).toHaveURL(/#\/task/)

        const largeBox = page.locator('.lan-claim-box').first()
        const largeClaimUrl = ((await largeBox.locator('.lan-claim-url').textContent()) || '').replace('领取地址：', '').trim()
        const largeCode = largeClaimUrl.split('code=')[1]
        const confirmLarge = await (await targetPage.request.post('http://127.0.0.1:18613/claim/api/confirm', {
            data: { code: largeCode },
            headers: { 'Content-Type': 'application/json' },
        })).json() as { success: boolean; data: { downloadUrl: string } }
        const largeDlPromise = targetPage.request.get('http://127.0.0.1:18613' + confirmLarge.data.downloadUrl).catch(() => null)

        await page.waitForTimeout(250)
        await largeBox.locator('.lan-revoke-btn').click()
        await expect(page.getByText('已撤销领取码')).toBeVisible()
        releaseSlow()
        await largeDlPromise

        await expect.poll(async () => {
            const st = await (await page.request.get('/api/lan/status?refresh=1')).json() as { data: { directBufferInUseBytes: number } }
            return st.data.directBufferInUseBytes
        }, { timeout: 6000 }).toBe(0)
        expect(fs.readdirSync(dlRoot).length).toBe(0)

        await targetCtx.close()
    } finally {
        releaseSlow()
        mediaSrv.close()
        fs.rmSync(dlRoot, { recursive: true, force: true })
    }
})
