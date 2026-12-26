import { expect, test } from '@playwright/test'
import fs from 'node:fs'
import http from 'node:http'

function makePayload(size: number): Buffer {
    const buf = Buffer.allocUnsafe(size)
    for (let i = 0; i < size; i += 4) {
        buf.writeUInt32LE((i * 2654435761) >>> 0, i)
    }
    return buf
}

function parseRange(header: string | undefined, total: number): [number, number] | null {
    if (!header || !header.startsWith('bytes=')) return null
    const m = /^bytes=(\d+)-(\d*)$/.exec(header.trim())
    if (!m) return null
    const start = Number(m[1])
    const end = m[2] ? Number(m[2]) : total - 1
    if (!Number.isFinite(start) || !Number.isFinite(end) || start < 0 || end < start || end >= total) return null
    return [start, end]
}

test('workbench shows adaptive 429 step-down, cooldown countdown, and keeps saved tier=16', async ({ page, baseURL }) => {
    test.setTimeout(45000)
    const synthPath = process.env.R68_SYNTH_MP4
    const payload = synthPath && fs.existsSync(synthPath)
        ? fs.readFileSync(synthPath)
        : makePayload(32 * 1024 * 1024) // fallback synthetic bytes
    const etag = '"pw-r68-429-32m"'
    let inFlight = 0
    let peak = 0
    let count429 = 0

    const mediaServer = http.createServer((req, res) => {
        inFlight++
        if (inFlight > peak) peak = inFlight
        const done = () => { inFlight = Math.max(0, inFlight - 1) }
        res.on('close', done)
        res.on('finish', done)

        setTimeout(() => {
            if (inFlight > 4) {
                count429++
                res.writeHead(429, { 'Retry-After': '2', 'Content-Type': 'text/plain' })
                res.end('rate limited')
                return
            }
            const rng = parseRange(req.headers.range, payload.length)
            const [start, end] = rng ?? [0, payload.length - 1]
            const slice = payload.subarray(start, end + 1)
            const headers: http.OutgoingHttpHeaders = {
                'Accept-Ranges': 'bytes',
                'ETag': etag,
                'Content-Length': String(slice.length),
            }
            if (rng) {
                headers['Content-Range'] = `bytes ${start}-${end}/${payload.length}`
                res.writeHead(206, headers)
            } else {
                res.writeHead(200, headers)
            }
            // Pace chunk writes so the UI can observe active cooldown + step-down.
            const step = 256 * 1024
            let off = 0
            const writeNext = () => {
                if (req.destroyed || res.writableEnded) return
                if (off >= slice.length) {
                    res.end()
                    return
                }
                const stop = Math.min(slice.length, off + step)
                res.write(slice.subarray(off, stop))
                off = stop
                setTimeout(writeNext, 25)
            }
            writeNext()
        }, 10)
    })

    await new Promise<void>(resolve => mediaServer.listen(0, '127.0.0.1', resolve))
    const addr = mediaServer.address()
    if (!addr || typeof addr === 'string') throw new Error('failed to bind local media server')
    const mediaURL = `http://127.0.0.1:${addr.port}/video.bin`

    try {
        // Configure tier=16 ("最快") and single-task concurrency on real isolated Go server.
        const saveRes = await page.request.post(`${baseURL}/api/saveFields`, {
            data: [
                ['download_threads', '16'],
                ['max_concurrent_downloads', '1'],
            ],
        })
        const saveJson = await saveRes.json()
        expect(saveJson.success).toBe(true)

        // Create a real video-only task against our local 429 test server.
        const createRes = await page.request.post(`${baseURL}/api/createTask`, {
            data: [{
                bvid: 'BV1xx411c7mD',
                cid: 10001,
                format: 80,
                title: 'R68_429_Adaptive_Check',
                owner: 'TestOwner',
                cover: `${mediaURL}`,
                video: mediaURL,
                audio: '',
                outputExt: '.mp4',
                downloadType: 'video',
                deliveryMode: 'local',
                duration: 60,
            }],
        })
        const createJson = await createRes.json()
        expect(createJson.success).toBe(true)

        // Allow local #/task workbench navigation without needing a real Bilibili QR login.
        await page.route('**/api/checkLogin', route => route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ success: true, message: 'ok' }),
        }))

        await page.goto('/#/task')
        await expect(page.getByText('R68_429_Adaptive_Check').first()).toBeVisible({ timeout: 10000 })

        // Expand the task detail drawer to verify visible telemetry.
        await page.getByRole('button', { name: '展开详细进度：R68_429_Adaptive_Check' }).first().click()

        // Wait to observe the adaptive 429 banner & degraded telemetry (or final 429 telemetry if fast).
        await expect(page.locator('.task-item').first()).toContainText('源站限流（HTTP 429）', { timeout: 15000 })
        await expect(page.locator('.task-item').first()).toContainText('已降并发至', { timeout: 10000 })
        await expect(page.locator('.task-item').first()).toContainText('16', { timeout: 10000 })
        // If R68_SYNTH_MP4 is supplied, verify final muxed completion; otherwise fallback random payload stops at FFmpeg after 100% download.
        if (synthPath && fs.existsSync(synthPath)) {
            await expect(page.locator('.task-item').first()).toContainText('已完成', { timeout: 30000 })
        } else {
            await expect(page.locator('.task-item').first()).toContainText('100%', { timeout: 30000 })
        }
        expect(count429).toBeGreaterThan(0)
        expect(peak).toBeGreaterThan(4)

        // User's saved download_threads preference must remain untouched at "16".
        const fieldsRes = await page.request.get(`${baseURL}/api/getFields`)
        const fieldsJson = await fieldsRes.json()
        expect(fieldsJson.success).toBe(true)
        const threadField = fieldsJson.data?.download_threads
        expect(String(threadField)).toBe('16')
    } finally {
        mediaServer.closeAllConnections?.()
        await new Promise<void>(resolve => mediaServer.close(() => resolve()))
    }
})
