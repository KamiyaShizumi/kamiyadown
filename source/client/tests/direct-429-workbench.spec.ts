import { expect, test } from '@playwright/test'
import fs from 'node:fs'
import http from 'node:http'

function makeDirect429MediaServer(videoBytes: Buffer, audioBytes: Buffer, retryAfterSec = 4) {
    let videoReqs = 0
    let audioReqs = 0
    const server = http.createServer((req, res) => {
        if (req.url === '/v.mp4') {
            videoReqs++
            res.writeHead(200, {
                'Content-Type': 'video/mp4',
                'Accept-Ranges': 'bytes',
                'ETag': '"r70-v"',
                'Content-Length': String(videoBytes.length),
            })
            const chunk = 64 * 1024
            let off = 0
            const pump = () => {
                if (req.destroyed || res.writableEnded) return
                if (off >= videoBytes.length) {
                    res.end()
                    return
                }
                const stop = Math.min(videoBytes.length, off + chunk)
                res.write(videoBytes.subarray(off, stop))
                off = stop
                setTimeout(pump, 30)
            }
            pump()
            return
        }
        if (req.url === '/a.m4a') {
            audioReqs++
            res.writeHead(429, {
                'Retry-After': String(retryAfterSec),
                'Content-Type': 'text/plain',
            })
            res.end('rate limited')
            return
        }
        res.writeHead(404)
        res.end()
    })
    return {
        server,
        counts: () => ({ videoReqs, audioReqs }),
    }
}

test('interrupted dual-track direct 429 shows reason, cap vs active, countdown, reload persistence, and expiry honesty', async ({ page, baseURL }) => {
    test.setTimeout(45000)
    const videoPath = process.env.R70_SYNTH_VIDEO
    const audioPath = process.env.R70_SYNTH_AUDIO
    const lanBase = process.env.R70_LAN_URL
    const hostBase = process.env.R70_BASE_URL || baseURL
    if (!videoPath || !audioPath || !lanBase || !hostBase) {
        test.skip(true, 'R70_SYNTH_VIDEO, R70_SYNTH_AUDIO, R70_LAN_URL, and baseURL must be provided')
        return
    }
    const videoBytes = fs.readFileSync(videoPath)
    const audioBytes = fs.readFileSync(audioPath)
    const media = makeDirect429MediaServer(videoBytes, audioBytes, 4)
    await new Promise<void>(resolve => media.server.listen(0, '127.0.0.1', resolve))
    const addr = media.server.address()
    if (!addr || typeof addr === 'string') throw new Error('failed to bind local media server')
    const origin = `http://127.0.0.1:${addr.port}`

    try {
        // Set user configured tier to 4 ("快").
        const saveRes = await page.request.post(`${hostBase}/api/saveFields`, {
            data: [['download_threads', '4']],
        })
        expect((await saveRes.json()).success).toBe(true)

        // Create a real dual-track same-origin direct task via host /api/createTask.
        const createRes = await page.request.post(`${hostBase}/api/createTask`, {
            data: [{
                bvid: 'BV1xx411c7mD',
                cid: 70001,
                format: 80,
                title: 'R70_Direct_429_UX_Check',
                owner: 'TestOwner',
                cover: 'https://example.com/cover.jpg',
                video: `${origin}/v.mp4`,
                audio: `${origin}/a.m4a`,
                outputExt: '.mp4',
                downloadType: 'merge',
                deliveryMode: 'direct',
                directBufferTier: 'medium',
                duration: 4,
            }],
        })
        const createJson = await createRes.json()
        expect(createJson.success).toBe(true)
        const claim = createJson.data?.claims?.[0]
        expect(claim?.code).toBeTruthy()
        expect(claim?.taskId).toBeGreaterThan(0)

        // Confirm and request direct stream on LAN claim endpoint to trigger real FFmpeg + audio 429 -> cap=1 abort.
        const confirmRes = await page.request.post(`${lanBase}/claim/api/confirm`, {
            data: { code: claim.code },
        })
        const confirmJson = await confirmRes.json()
        expect(confirmJson.success).toBe(true)
        const dlPath = confirmJson.data?.downloadUrl
        expect(dlPath).toBeTruthy()
        const dlRes = await page.request.get(`${lanBase}${dlPath}`)
        expect(dlRes.status()).toBe(429)
        expect(dlRes.headers()['retry-after']).toBeTruthy()
        const countsAfterAbort = media.counts()
        expect(countsAfterAbort.audioReqs).toBe(1)

        // Verify /api/getTaskList enriches structured throttle metadata with zero URL leakage.
        const listRes = await page.request.get(`${hostBase}/api/getTaskList?page=0&pageSize=20`)
        const listJson = await listRes.json()
        const row = listJson.data.find((t: { id: number }) => t.id === claim.taskId)
        expect(row).toBeTruthy()
        expect(row.status).toBe('error')
        expect(row.stageStatus).toBe('interrupted')
        expect(row.directDualTrackAbort).toBe(true)
        expect(row.configuredConnections).toBe(4)
        expect(row.effectiveConnections).toBe(1)
        expect(row.activeConnections || 0).toBe(0)
        expect(row.cooldownUntil).toBeTruthy()
        expect(JSON.stringify(row)).not.toContain(origin)

        await page.route('**/api/checkLogin', route => route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ success: true, message: 'ok' }),
        }))

        // 1. Desktop viewport (1280x800): verify card details during active cooldown.
        await page.setViewportSize({ width: 1280, height: 800 })
        await page.goto(`${hostBase}/#/task`)
        const card = page.locator(`[data-task-id="${claim.taskId}"]`)
        await expect(card).toBeVisible()
        const panel = card.locator('[data-direct-429="true"]')
        await expect(panel).toBeVisible()
        await expect(panel).toHaveAttribute('data-cooldown-state', 'cooling')
        await expect(panel).toContainText('HTTP 429')
        await expect(panel).toContainText('主机未保留副本')
        await expect(panel).toContainText('当前活跃：0 路')
        await expect(panel).toContainText('限流后上限：1 路')
        await expect(panel).toContainText('已选档位上限：4 路')
        await expect(panel).toContainText('剩余冷却')
        await expect(panel).toContainText('改选主机暂存重新下载')
        await expect(panel.locator('.task-switch-staged-btn')).toBeEnabled()
        await expect(panel.locator('.task-retry-one-btn')).toBeDisabled()
        await expect(panel).not.toContainText('127.0.0.1')
        await expect(panel).not.toContainText('/v.mp4')

        // 2. Page reload persistence: exact state & countdown survive refresh.
        await page.reload()
        const panelAfterReload = page.locator(`[data-task-id="${claim.taskId}"] [data-direct-429="true"]`)
        await expect(panelAfterReload).toBeVisible()
        await expect(panelAfterReload).toContainText('当前活跃：0 路')
        await expect(panelAfterReload).toContainText('限流后上限：1 路')
        await expect(panelAfterReload).toContainText('已选档位上限：4 路')
        await expect(panelAfterReload).toContainText('改选主机暂存重新下载')

        // 3. Mobile viewport (390x844): verify zero horizontal overflow.
        await page.setViewportSize({ width: 390, height: 844 })
        const overflow = await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)
        expect(overflow).toBe(false)

        // 4. Wait for cooldown expiry (~4.5s): must honestly say NOT auto-resumed and issue zero auto-retries.
        await expect(panelAfterReload).toHaveAttribute('data-cooldown-state', 'expired', { timeout: 8000 })
        await expect(panelAfterReload).toContainText('原任务不会自动恢复')
        await expect(panelAfterReload.locator('.task-retry-one-btn')).toBeEnabled()
        await expect(panelAfterReload.locator('.task-retry-one-btn')).toHaveText('手动重试直传')

        const countsAfterExpiry = media.counts()
        expect(countsAfterExpiry.audioReqs).toBe(countsAfterAbort.audioReqs)
        expect(countsAfterExpiry.videoReqs).toBe(countsAfterAbort.videoReqs)
    } finally {
        await new Promise<void>(resolve => media.server.close(() => resolve()))
    }
})
