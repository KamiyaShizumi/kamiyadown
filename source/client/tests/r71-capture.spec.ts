import { test } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'data:image/svg+xml;utf8,' + encodeURIComponent(
    `<svg xmlns="http://www.w3.org/2000/svg" width="320" height="200" viewBox="0 0 320 200">` +
    `<defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop stop-color="#844b73"/><stop offset="1" stop-color="#3d3045"/></linearGradient></defs>` +
    `<rect width="320" height="200" fill="url(#g)"/><text x="160" y="106" fill="#fff" font-family="sans-serif" font-size="18" text-anchor="middle">kamiyadown synth</text></svg>`
)

async function waitQuiet(page: import('@playwright/test').Page, ms = 350) {
    await page.waitForTimeout(ms)
}

test('r71 capture screenshots (selector-tolerant)', async ({ browser }) => {
    test.setTimeout(90000)
    const baseURL = process.env.R71_BASE_URL
    const lanURL = process.env.R71_LAN_URL
    const shotDir = process.env.R71_SHOT_DIR
    const vPath = process.env.R71_SYNTH_VIDEO
    const aPath = process.env.R71_SYNTH_AUDIO
    if (!baseURL || !lanURL || !shotDir || !vPath || !aPath) {
        test.skip(true, 'Missing R71_* env vars')
        return
    }
    fs.mkdirSync(shotDir, { recursive: true })
    const videoBytes = fs.readFileSync(vPath)
    const audioBytes = fs.readFileSync(aPath)

    const mediaSrv = http.createServer((req, res) => {
        if (req.url === '/video.mp4' || req.url === '/v.mp4') {
            res.writeHead(200, {
                'Content-Type': 'video/mp4',
                'Accept-Ranges': 'bytes',
                'ETag': '"r71-v"',
                'Content-Length': String(videoBytes.length),
            })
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
            res.writeHead(200, {
                'Content-Type': 'audio/mp4',
                'Accept-Ranges': 'bytes',
                'ETag': '"r71-a"',
                'Content-Length': String(audioBytes.length),
            })
            res.end(audioBytes)
            return
        }
        if (req.url === '/a.m4a') {
            res.writeHead(429, { 'Retry-After': '12', 'Content-Type': 'text/plain' })
            res.end('rate limited')
            return
        }
        if (req.url === '/fail.mp4') {
            res.writeHead(500, { 'Content-Type': 'text/plain' })
            res.end('synthetic failure')
            return
        }
        res.writeHead(404)
        res.end()
    })
    await new Promise<void>(r => mediaSrv.listen(0, '127.0.0.1', r))
    const mediaPort = (mediaSrv.address() as { port: number }).port
    const mediaBase = `http://127.0.0.1:${mediaPort}`

    const mockAuth = async (p: import('@playwright/test').Page, loggedIn = true) => {
        await p.route('**/api/checkLogin', route => route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify(loggedIn ? { success: true, message: 'ok' } : { success: false, message: '未登录' }),
        }))
    }
    const mockParse = async (p: import('@playwright/test').Page) => {
        await p.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA',
                    title: 'UI 重构合成验收示例视频（多P与画质预览）',
                    desc: '这是用于界面与交互回归的本地合成视频信息，不涉及任何真实外部视频或账号。',
                    pic: cover,
                    pubdate: 1792530000,
                    duration: 185,
                    owner: { mid: 1, name: '合成UP主', face: '' },
                    dimension: { width: 1920, height: 1080, rotate: 0 },
                    staff: [],
                    pages: [
                        { cid: 701, page: 1, part: '第一集 · 主机暂存与直传说明', duration: 95, dimension: { width: 1920, height: 1080, rotate: 0 } },
                        { cid: 702, page: 2, part: '第二集 · 任务队列与中断重试', duration: 90, dimension: { width: 1920, height: 1080, rotate: 0 } },
                    ],
                    ugc_season: null,
                },
            }),
        }))
        await p.route('**/api/getPlayInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    accept_quality: [80, 64],
                    dash: {
                        duration: 95,
                        video: [
                            { id: 80, codecid: 12, baseUrl: `${mediaBase}/video.mp4`, width: 1920, height: 1080, codecs: 'hev1.1.6.L120.90', frameRate: '30', bandwidth: 2500000 },
                            { id: 64, codecid: 7, baseUrl: `${mediaBase}/video.mp4`, width: 1280, height: 720, codecs: 'avc1.640028', frameRate: '30', bandwidth: 1200000 },
                        ],
                        audio: [{ id: 30280, baseUrl: `${mediaBase}/audio.m4a`, codecs: 'mp4a.40.2', bandwidth: 128000 }],
                        flac: null,
                    },
                },
            }),
        }))
    }

    const shot = async (p: import('@playwright/test').Page, name: string, fullPage = false) => {
        await p.screenshot({ path: path.join(shotDir, `${name}.png`), fullPage })
    }

    try {
        // 1. Desktop light shots (empty task queue first)
        const dCtx = await browser.newContext({ viewport: { width: 1360, height: 900 }, locale: 'zh-CN' })
        const dPage = await dCtx.newPage()
        await mockAuth(dPage, true)
        await mockParse(dPage)

        // task-empty (before creating tasks)
        await dPage.goto(`${baseURL}/#/task`)
        await waitQuiet(dPage, 600)
        await shot(dPage, 'desktop-task-empty')

        // work-empty
        await dPage.goto(`${baseURL}/#/work`)
        await waitQuiet(dPage, 500)
        await shot(dPage, 'desktop-work-empty')

        // work-parsed (select episode 1 so next button is enabled)
        await dPage.fill('#video-url', 'BV1KX4y1V7sA')
        await dPage.press('#video-url', 'Enter')
        await dPage.locator('.video-detail-panel').waitFor({ state: 'visible', timeout: 8000 })
        await dPage.locator('.video-item-btn').first().click()
        await waitQuiet(dPage, 400)
        await shot(dPage, 'desktop-work-parsed', true)

        // download-options modal
        await dPage.locator('.selection-toolbar .btn-primary').click()
        await dPage.locator('.download-dialog.show').waitFor({ state: 'visible', timeout: 8000 })
        await waitQuiet(dPage, 600)
        await shot(dPage, 'desktop-download-options')
        await dPage.keyboard.press('Escape')
        await waitQuiet(dPage, 300)

        // setting
        await dPage.goto(`${baseURL}/#/setting`)
        await waitQuiet(dPage, 600)
        await shot(dPage, 'desktop-setting', true)

        // error
        await dPage.goto(`${baseURL}/#/error`)
        await waitQuiet(dPage, 400)
        await shot(dPage, 'desktop-error')

        // login (separate unauthenticated route mock)
        const loginCtx = await browser.newContext({ viewport: { width: 1360, height: 900 }, locale: 'zh-CN' })
        const loginPage = await loginCtx.newPage()
        await mockAuth(loginPage, false)
        await loginPage.route('**/api/getQRInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ success: true, data: { image: cover, key: 'synth-qr-key' } }),
        }))
        await loginPage.route('**/api/getQRStatus*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({ success: false, message: '未扫码' }),
        }))
        await loginPage.goto(`${baseURL}/#/login`)
        await waitQuiet(loginPage, 500)
        await shot(loginPage, 'desktop-login')
        await loginCtx.close()

        // Seed synthetic tasks for task-queue + claim shots
        await dPage.request.post(`${baseURL}/api/saveFields`, { data: [['download_threads', '4']] })
        // Task 1: local done
        await dPage.request.post(`${baseURL}/api/createTask`, {
            data: [{
                bvid: 'BV1KX4y1V7sA', cid: 801, format: 80, title: '本地已完成 · 合成视频',
                owner: '合成UP主', cover, video: `${mediaBase}/video.mp4`, audio: `${mediaBase}/audio.m4a`,
                outputExt: '.mp4', downloadType: 'merge', deliveryMode: 'local', duration: 2,
            }],
        })
        // Task 2: staged ready (we'll create a claim for it too)
        await dPage.request.post(`${baseURL}/api/createTask`, {
            data: [{
                bvid: 'BV1KX4y1V7sA', cid: 802, format: 80, title: '主机暂存已就绪 · 跨设备保存',
                owner: '合成UP主', cover, video: `${mediaBase}/video.mp4`, audio: `${mediaBase}/audio.m4a`,
                outputExt: '.mp4', downloadType: 'merge', deliveryMode: 'staged', duration: 2,
            }],
        })
        // Task 3: error
        await dPage.request.post(`${baseURL}/api/createTask`, {
            data: [{
                bvid: 'BV1KX4y1V7sA', cid: 803, format: 80, title: '源站临时故障 · 可重试任务',
                owner: '合成UP主', cover, video: `${mediaBase}/fail.mp4`, audio: '',
                outputExt: '.mp4', downloadType: 'video', deliveryMode: 'local', duration: 2,
            }],
        })
        // Task 4: direct 429 interrupted
        const d429Res = await dPage.request.post(`${baseURL}/api/createTask`, {
            data: [{
                bvid: 'BV1KX4y1V7sA', cid: 804, format: 80, title: '同源双轨直传 · 429 限流中断',
                owner: '合成UP主', cover, video: `${mediaBase}/v.mp4`, audio: `${mediaBase}/a.m4a`,
                outputExt: '.mp4', downloadType: 'merge', deliveryMode: 'direct', directBufferTier: 'medium', duration: 4,
            }],
        })
        const d429Json = await d429Res.json()
        const d429Claim = d429Json.data?.claims?.[0]
        if (d429Claim?.code) {
            const conf = await (await dPage.request.post(`${lanURL}/claim/api/confirm`, { data: { code: d429Claim.code } })).json()
            if (conf.data?.downloadUrl) {
                await dPage.request.get(`${lanURL}${conf.data.downloadUrl}`)
            }
        }
        await waitQuiet(dPage, 1500)

        // Create a real claim for the staged task
        let stagedClaimCode = ''
        const listRes = await (await dPage.request.get(`${baseURL}/api/getTaskList?page=0&pageSize=20`)).json()
        const stagedTask = (listRes.data || []).find((t: { cid: number }) => t.cid === 802)
        if (stagedTask) {
            const cRes = await (await dPage.request.post(`${baseURL}/api/lan/claims/create`, { data: { taskId: stagedTask.id } })).json()
            stagedClaimCode = cRes.data?.code || ''
        }

        // desktop task-queue
        await dPage.goto(`${baseURL}/#/task`)
        await waitQuiet(dPage, 1000)
        await shot(dPage, 'desktop-task-queue', true)

        // Dark theme shots (desktop)
        await dPage.evaluate(() => document.documentElement.setAttribute('data-bs-theme', 'dark'))
        await waitQuiet(dPage, 300)
        await shot(dPage, 'desktop-dark-task-queue', true)
        await dPage.goto(`${baseURL}/#/work`)
        await waitQuiet(dPage, 400)
        await shot(dPage, 'desktop-dark-work-empty')
        await dCtx.close()

        // 2. Mobile 390x844 light shots
        const mCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, locale: 'zh-CN' })
        const mPage = await mCtx.newPage()
        await mockAuth(mPage, true)
        await mockParse(mPage)

        await mPage.goto(`${baseURL}/#/work`)
        await waitQuiet(mPage, 500)
        await shot(mPage, 'mobile-work-empty')

        await mPage.fill('#video-url', 'BV1KX4y1V7sA')
        await mPage.press('#video-url', 'Enter')
        await mPage.locator('.video-detail-panel').waitFor({ state: 'visible', timeout: 8000 })
        await mPage.locator('.video-item-btn').first().click()
        await waitQuiet(mPage, 350)
        await mPage.locator('.selection-toolbar .btn-primary').click()
        await mPage.locator('.download-dialog.show').waitFor({ state: 'visible', timeout: 8000 })
        await waitQuiet(mPage, 500)
        await shot(mPage, 'mobile-download-options')
        await mPage.keyboard.press('Escape')
        await waitQuiet(mPage, 250)

        await mPage.goto(`${baseURL}/#/task`)
        await waitQuiet(mPage, 900)
        await shot(mPage, 'mobile-task-queue', true)

        await mPage.goto(`${baseURL}/#/setting`)
        await waitQuiet(mPage, 500)
        await shot(mPage, 'mobile-setting', true)
        await mCtx.close()

        // 3. LAN consent gate + LAN workbench task + independent /claim page
        const lanCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, locale: 'zh-CN' })
        const lanPage = await lanCtx.newPage()
        await lanPage.goto(`${lanURL}/`)
        await waitQuiet(lanPage, 600)
        await shot(lanPage, 'mobile-lan-consent')
        await lanPage.locator('.lan-consent-submit').click()
        await waitQuiet(lanPage, 1000)
        await lanPage.goto(`${lanURL}/#/task`)
        await waitQuiet(lanPage, 700)
        await shot(lanPage, 'mobile-lan-task')
        await lanCtx.close()

        const claimCtx = await browser.newContext({ viewport: { width: 390, height: 844 }, hasTouch: true, locale: 'zh-CN' })
        const claimPage = await claimCtx.newPage()
        await claimPage.goto(stagedClaimCode ? `${lanURL}/claim?code=${encodeURIComponent(stagedClaimCode)}` : `${lanURL}/claim`)
        await waitQuiet(claimPage, 700)
        await shot(claimPage, 'mobile-claim', true)
        await claimCtx.close()

        const claimDCtx = await browser.newContext({ viewport: { width: 1360, height: 900 }, locale: 'zh-CN' })
        const claimDPage = await claimDCtx.newPage()
        await claimDPage.goto(stagedClaimCode ? `${lanURL}/claim?code=${encodeURIComponent(stagedClaimCode)}` : `${lanURL}/claim`)
        await waitQuiet(claimDPage, 700)
        await shot(claimDPage, 'desktop-claim')
        await claimDCtx.close()
    } finally {
        await new Promise<void>(r => mediaSrv.close(() => r()))
    }
})
