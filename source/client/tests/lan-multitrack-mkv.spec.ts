import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'
import os from 'node:os'
import { execFileSync } from 'node:child_process'

test('多轨 MKV 端到端 UI + 4 张真实无头验收截图 (desktop / mobile / iPad)', async ({ browser }) => {
    test.setTimeout(60000)
    const shotsDir = process.env.KAMIYADOWN_SHOTS_DIR || fs.mkdtempSync(path.join(os.tmpdir(), 'kd-r66-shots-'))
    const ffmpeg = process.env.KAMIYADOWN_FFMPEG || 'ffmpeg'
    const mgmtBase = process.env.KAMIYADOWN_MGMT_URL || 'http://127.0.0.1:18654'
    const lanBase = process.env.KAMIYADOWN_LAN_URL || 'http://127.0.0.1:18655'
    fs.mkdirSync(shotsDir, { recursive: true })

    const tmpMedia = fs.mkdtempSync(path.join(os.tmpdir(), 'kd-r66-media-'))
    const v720Path = path.join(tmpMedia, 'v720.mp4')
    const v360Path = path.join(tmpMedia, 'v360.mp4')
    const aChiPath = path.join(tmpMedia, 'achi.m4a')
    const aEngPath = path.join(tmpMedia, 'aeng.m4a')
    execFileSync(ffmpeg, ['-y', '-hide_banner', '-loglevel', 'error', '-f', 'lavfi', '-i', 'testsrc2=size=1280x720:rate=24:duration=2', '-c:v', 'libx264', '-preset', 'ultrafast', '-f', 'mp4', v720Path])
    execFileSync(ffmpeg, ['-y', '-hide_banner', '-loglevel', 'error', '-f', 'lavfi', '-i', 'testsrc2=size=640x360:rate=24:duration=2', '-c:v', 'libx264', '-preset', 'ultrafast', '-f', 'mp4', v360Path])
    execFileSync(ffmpeg, ['-y', '-hide_banner', '-loglevel', 'error', '-f', 'lavfi', '-i', 'sine=frequency=440:sample_rate=48000:duration=2', '-c:a', 'aac', '-b:a', '128k', '-f', 'mp4', aChiPath])
    execFileSync(ffmpeg, ['-y', '-hide_banner', '-loglevel', 'error', '-f', 'lavfi', '-i', 'sine=frequency=880:sample_rate=48000:duration=2', '-c:a', 'aac', '-b:a', '128k', '-f', 'mp4', aEngPath])

    const v720Bytes = fs.readFileSync(v720Path)
    const v360Bytes = fs.readFileSync(v360Path)
    const aChiBytes = fs.readFileSync(aChiPath)
    const aEngBytes = fs.readFileSync(aEngPath)
    const subChi = Buffer.from('1\n00:00:00,200 --> 00:00:01,500\n你好，多轨 MKV 中文字幕\n\n', 'utf8')
    const subEng = Buffer.from(JSON.stringify({ body: [{ from: 0.3, to: 1.6, content: 'Hello multi-track MKV' }] }), 'utf8')
    const coverSvg = Buffer.from(`<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360"><rect width="640" height="360" fill="#2c3e50"/><text x="320" y="185" fill="#ecf0f1" font-family="sans-serif" font-size="28" text-anchor="middle">Synthetic Fixture Video</text></svg>`)

    const mediaSrv = http.createServer((req, res) => {
        const p = (req.url || '').split('?')[0]
        const table: Record<string, { data: Buffer; ct: string }> = {
            '/v720.mp4': { data: v720Bytes, ct: 'video/mp4' },
            '/v360.mp4': { data: v360Bytes, ct: 'video/mp4' },
            '/achi.m4a': { data: aChiBytes, ct: 'audio/mp4' },
            '/aeng.m4a': { data: aEngBytes, ct: 'audio/mp4' },
            '/sub_chi.srt': { data: subChi, ct: 'text/plain; charset=utf-8' },
            '/sub_eng.bcc': { data: subEng, ct: 'application/json; charset=utf-8' },
            '/cover.svg': { data: coverSvg, ct: 'image/svg+xml' },
        }
        const entry = table[p]
        if (!entry) { res.statusCode = 404; res.end(); return }
        res.writeHead(200, { 'Content-Type': entry.ct, 'Content-Length': String(entry.data.length) })
        res.end(entry.data)
    })
    await new Promise<void>(resolve => mediaSrv.listen(0, '127.0.0.1', resolve))
    const mediaPort = (mediaSrv.address() as { port: number }).port
    const mediaBase = `http://127.0.0.1:${mediaPort}`

    const mockVideoInfo = {
        success: true,
        data: {
            bvid: 'BV1KX4y1V7sA',
            title: '合成多轨样片 · 双画质双音轨双字幕',
            desc: '用于本地合成验证的多轨 MKV 测试样片，不含真实账号或个人媒体。',
            pic: `${mediaBase}/cover.svg`,
            duration: 2,
            pubdate: 1700000000,
            owner: { mid: 1, name: 'SyntheticStudio', face: '' },
            dimension: { width: 1280, height: 720, rotate: 0 },
            pages: [{ cid: 9701, page: 1, from: 'vupload', part: '主样片', duration: 2, dimension: { width: 1280, height: 720, rotate: 0 } }],
        },
    }
    const mockPlayInfo = {
        success: true,
        data: {
            accept_quality: [64, 16],
            dash: {
                duration: 2,
                video: [
                    { id: 64, baseUrl: `${mediaBase}/v720.mp4`, backupUrl: [], bandwidth: 900000, mimeType: 'video/mp4', codecs: 'avc1.640028', width: 1280, height: 720, frameRate: '24', codecid: 7 },
                    { id: 16, baseUrl: `${mediaBase}/v360.mp4`, backupUrl: [], bandwidth: 320000, mimeType: 'video/mp4', codecs: 'avc1.4d401e', width: 640, height: 360, frameRate: '24', codecid: 7 },
                ],
                audio: [
                    { id: 30280, baseUrl: `${mediaBase}/achi.m4a`, backupUrl: [], bandwidth: 128000, mimeType: 'audio/mp4', codecs: 'mp4a.40.2', lang: 'zh-CN' },
                    { id: 30232, baseUrl: `${mediaBase}/aeng.m4a`, backupUrl: [], bandwidth: 128000, mimeType: 'audio/mp4', codecs: 'mp4a.40.2', lang: 'en-US' },
                ],
                flac: null,
            },
            subtitles: [
                { lan: 'zh-CN', lan_doc: '简体中文', subtitle_url: `${mediaBase}/sub_chi.srt` },
                { lan: 'en-US', lan_doc: 'English', subtitle_url: `${mediaBase}/sub_eng.bcc` },
            ],
            subtitle_status: 'ok',
        },
    }

    const desktopCtx = await browser.newContext({ viewport: { width: 1360, height: 900 } })
    const mobileSettingsCtx = await browser.newContext({ hasTouch: true, viewport: { width: 390, height: 844 } })
    const ipadCtx = await browser.newContext({ hasTouch: true, viewport: { width: 1024, height: 768 } })

    try {
        // Shot 1: Desktop wide workbench (1360×900)
        const dPage = await desktopCtx.newPage()
        await dPage.route('**/api/getVideoInfo**', r => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockVideoInfo) }))
        await dPage.route('**/api/getPlayInfo**', r => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockPlayInfo) }))
        await dPage.goto(`${lanBase}/`)
        await dPage.locator('#lan-consent-label').fill('DesktopReview')
        await dPage.locator('.lan-consent-submit').click()
        await dPage.locator('#video-url').fill('BV1KX4y1V7sA')
        await dPage.locator('.parse-button').click()
        await expect(dPage.locator('.video-summary')).toContainText('合成多轨样片', { timeout: 8000 })
        await dPage.screenshot({ path: path.join(shotsDir, '01-desktop-workbench-1360x900.png'), fullPage: false })

        // Shot 2: Mobile narrow 4-tier download speed settings (390×844)
        const mSetPage = await mobileSettingsCtx.newPage()
        await mSetPage.goto(`${mgmtBase}/#/setting`)
        const tierGroup = mSetPage.getByRole('radiogroup', { name: '下载速度档位' })
        await expect(tierGroup).toBeVisible({ timeout: 8000 })
        await tierGroup.scrollIntoViewIfNeeded()
        await mSetPage.screenshot({ path: path.join(shotsDir, '02-mobile-settings-tiers-390x844.png'), fullPage: false })

        // Shot 3: iPad multi-track MKV picker (1024×768) + real submission!
        const iPage = await ipadCtx.newPage()
        await iPage.route('**/api/getVideoInfo**', r => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockVideoInfo) }))
        await iPage.route('**/api/getPlayInfo**', r => r.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(mockPlayInfo) }))
        await iPage.goto(`${lanBase}/`)
        await iPage.locator('#lan-consent-label').fill('iPadReview')
        await iPage.locator('.lan-consent-submit').click()
        await iPage.locator('#video-url').fill('BV1KX4y1V7sA')
        await iPage.locator('.parse-button').click()
        await expect(iPage.locator('.video-summary')).toContainText('合成多轨样片', { timeout: 8000 })
        await iPage.getByRole('button', { name: '下一步：下载设置' }).click()
        await expect(iPage.locator('#multi-track-mkv')).toBeVisible({ timeout: 8000 })
        await iPage.locator('#multi-track-mkv').check()
        await expect(iPage.locator('.multitrack-picker')).toBeVisible()
        // Select all tracks (2 videos + 2 audios + 2 subtitles)
        const checks = iPage.locator('.multitrack-picker input[type="checkbox"]')
        const cnt = await checks.count()
        expect(cnt).toBe(6)
        for (let i = 0; i < cnt; i++) {
            await checks.nth(i).check()
        }
        await iPage.locator('.multitrack-picker').scrollIntoViewIfNeeded()
        await iPage.screenshot({ path: path.join(shotsDir, '03-ipad-multitrack-picker-1024x768.png'), fullPage: false })

        // Submit multi-track MKV task from UI
        await iPage.getByRole('button', { name: '开始下载' }).click()
        await expect(iPage.locator('.task-item')).toContainText('主机暂存 · 已就绪', { timeout: 20000 })
        await expect(iPage.locator('.task-item')).toContainText('多轨 MKV')

        // Shot 4: Mobile viewport (390×844) showing completed multi-track MKV task + overview
        await iPage.setViewportSize({ width: 390, height: 844 })
        await expect(iPage.locator('.transfer-overview')).toBeVisible()
        expect(await iPage.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth + 1)).toBe(true)
        await iPage.screenshot({ path: path.join(shotsDir, '04-mobile-multitrack-task-overview-390x844.png'), fullPage: false })
    } finally {
        await desktopCtx.close()
        await mobileSettingsCtx.close()
        await ipadCtx.close()
        mediaSrv.close()
        fs.rmSync(tmpMedia, { recursive: true, force: true })
    }
})
