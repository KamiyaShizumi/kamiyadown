import { test, expect } from '@playwright/test'
import http from 'node:http'
import fs from 'node:fs'
import path from 'node:path'

const cover = 'https://example.com/cover.jpg'

test('局域网设备发现：二维码入口、双接收页上线/去重/失联/恢复、单次定向交接与手工兜底', async ({ page, browser }) => {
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
    const dlRoot = fs.mkdtempSync(path.join(path.resolve('../../..'), 'lan-disc-dl-'))

    const ctxA = await browser.newContext({ acceptDownloads: true })
    const ctxB = await browser.newContext({ acceptDownloads: true })

    try {
        await page.route('**/api/checkLogin*', route => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ success: true, data: null }) }))
        await page.route('**/api/getVideoInfo*', route => route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    bvid: 'BV1KX4y1V7sA', title: '设备发现合成验收音频', desc: '', pic: cover, pubdate: 1792530000, duration: 1,
                    owner: { mid: 1, name: '合成UP', face: '' }, dimension: { width: 160, height: 90, rotate: 0 }, staff: [],
                    pages: [{ cid: 301, page: 1, part: 'P1', duration: 1, dimension: { width: 160, height: 90, rotate: 0 } }],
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

        // 1. 主机启用 LAN（回环测试端口 18615），校验 MiB 单位、三层说明与入口二维码 PNG
        await page.goto('/#/setting')
        await page.getByLabel('保存位置', { exact: true }).fill(dlRoot)
        await page.getByRole('button', { name: '保存', exact: true }).click()
        await expect(page.getByText('下载目录已保存')).toBeVisible()

        await page.locator('#lan-enabled-switch').check()
        await page.locator('#lan-bind-ip').selectOption('127.0.0.1')
        await page.locator('#lan-port').fill('18615')
        await page.locator('.lan-save-btn').click()
        await expect(page.locator('.lan-info-panel')).toContainText('已启用（运行中）')
        await expect(page.locator('.lan-info-panel')).toContainText('0 B / 96 MiB')

        const discPanel = page.locator('.lan-discovery-panel')
        await expect(discPanel).toContainText('mDNS / DNS-SD')
        await expect(discPanel).toContainText('不会扫描网段')
        await expect(discPanel).toContainText('http://127.0.0.1:18615/claim')
        const qrOk = await discPanel.locator('.lan-entry-qr').evaluate(async (img: HTMLImageElement) => {
            if (!img.complete) {
                await new Promise<void>(r => { img.onload = () => r(); img.onerror = () => r() })
            }
            return img.naturalWidth > 0
        })
        expect(qrOk).toBe(true)

        // 2. 打开两个独立接收页上下文 A 和 B
        const pageA = await ctxA.newPage()
        let announceResponseText = ''
        pageA.on('response', async res => {
            if (res.url().includes('/claim/api/presence/announce')) {
                try { announceResponseText = await res.text() } catch {}
            }
        })
        await pageA.goto('http://127.0.0.1:18615/claim')
        await pageA.locator('#presence-label').fill('接收端A-手机')
        await pageA.locator('#presence-label').dispatchEvent('change')
        await expect(pageA.locator('#presence-status')).toContainText('在线')

        const pageB = await ctxB.newPage()
        await pageB.goto('http://127.0.0.1:18615/claim')
        await pageB.locator('#presence-label').fill('接收端B-平板')
        await pageB.locator('#presence-label').dispatchEvent('change')
        await expect(pageB.locator('#presence-status')).toContainText('在线')

        await discPanel.locator('.lan-discovery-refresh-btn').click()
        await expect(discPanel.locator('.lan-device-row')).toHaveCount(2)
        await expect(discPanel).toContainText('接收端A-手机')
        await expect(discPanel).toContainText('接收端B-平板')

        // 验证 announce 响应不泄漏主机网卡/其他设备信息
        for (const forbidden of ['macAddress', 'networkName', 'linkSpeedDisplay', '接收端B-平板']) {
            expect(announceResponseText).not.toContain(forbidden)
        }

        // 3. 接收端 A 刷新页面保持去重（sessionStorage 相同 sessionId）
        await pageA.reload()
        await pageA.locator('#presence-label').fill('接收端A-手机')
        await pageA.locator('#presence-label').dispatchEvent('change')
        await expect(pageA.locator('#presence-status')).toContainText('在线')
        await discPanel.locator('.lan-discovery-refresh-btn').click()
        await expect(discPanel.locator('.lan-device-row')).toHaveCount(2)

        // 4. 接收端 A 离开（触发 pagehide sendBeacon）-> 消失；重新打开 -> 恢复在线
        await pageA.goto('about:blank')
        await page.waitForTimeout(300)
        await discPanel.locator('.lan-discovery-refresh-btn').click()
        await expect(discPanel.locator('.lan-device-row')).toHaveCount(1)
        await expect(discPanel).not.toContainText('接收端A-手机')

        const pageA2 = await ctxA.newPage()
        await pageA2.goto('http://127.0.0.1:18615/claim')
        await pageA2.locator('#presence-label').fill('接收端A-恢复')
        await pageA2.locator('#presence-label').dispatchEvent('change')
        await expect(pageA2.locator('#presence-status')).toContainText('在线')
        await discPanel.locator('.lan-discovery-refresh-btn').click()
        await expect(discPanel.locator('.lan-device-row')).toHaveCount(2)
        await expect(discPanel).toContainText('接收端A-恢复')

        // 5. 创建 staged 合成音频任务 -> 生成领取码 -> 仅定向发送给接收端 A
        await page.goto('/#/work')
        await page.locator('#video-url').fill('BV1KX4y1V7sA')
        await page.getByRole('button', { name: '解析视频', exact: true }).click()
        await page.getByRole('button', { name: '选择画质并下载', exact: true }).click()
        const dlDialog = page.getByRole('dialog', { name: '选择画质与下载方式' })
        await expect(dlDialog).toBeVisible()
        await expect(dlDialog.locator('#delivery-mode')).toHaveValue('staged')
        await dlDialog.locator('#download-mode').selectOption('audio')
        await dlDialog.getByRole('button', { name: '开始下载', exact: true }).click()
        await expect(page).toHaveURL(/#\/task/)

        const taskCard = page.locator('.task-item').first()
        await expect(taskCard).toContainText('暂存就绪', { timeout: 15000 })
        await taskCard.locator('.lan-claim-btn').click()
        const claimBox = taskCard.locator('.lan-claim-box')
        await expect(claimBox).toBeVisible()
        const code = (await claimBox.locator('.lan-claim-code').textContent() || '').trim()
        expect(code.length).toBeGreaterThan(8)

        // 只点击接收端 A 的「发送领取提示」
        const itemA = claimBox.locator('.lan-handoff-item', { hasText: '接收端A-恢复' })
        await expect(itemA).toBeVisible()
        await itemA.locator('.lan-handoff-btn').click()
        await expect(claimBox.locator('.lan-handoff-feedback')).toContainText('已向「接收端A-恢复」发送单次领取提示')

        // 接收端 A 自动加载卡片并出现提示横幅，但绝不自动下载（状态仍为 active）
        await expect(pageA2.locator('#handoff-banner')).toBeVisible({ timeout: 5000 })
        await expect(pageA2.locator('#info-card')).toBeVisible()
        await expect(pageA2.locator('#file-title')).toContainText('合成UP')
        // 接收端 B 未收到定向提示
        await expect(pageB.locator('#handoff-banner')).toBeHidden()
        await expect(pageB.locator('#info-card')).toBeHidden()

        const infoBeforeConfirm = await (await pageA2.request.get(`http://127.0.0.1:18615/claim/api/info?code=${encodeURIComponent(code)}`)).json() as { success: boolean; data: { status: string } }
        expect(infoBeforeConfirm.data.status).toBe('active')

        // 接收端 A 显式点击「确认领取并下载」后开始传输
        const downloadPromise = pageA2.waitForEvent('download')
        await pageA2.locator('#confirm-btn').click()
        const download = await downloadPromise
        const dlPath = await download.path()
        expect(dlPath).toBeTruthy()
        expect(fs.statSync(dlPath!).size).toBeGreaterThan(0)

        // 6. 接收端 B 仍可通过手工输入领取码查询兜底，且 /claim/api/info 不泄漏敏感字段
        await pageB.locator('#code-input').fill(code)
        await pageB.getByRole('button', { name: '查询', exact: true }).click()
        await expect(pageB.locator('#info-card')).toBeVisible()
        const infoText = await (await pageB.request.get(`http://127.0.0.1:18615/claim/api/info?code=${encodeURIComponent(code)}`)).text()
        for (const forbidden of ['macAddress', 'networkName', 'linkSpeedDisplay', 'directBufferCapBytes']) {
            expect(infoText).not.toContain(forbidden)
        }
    } finally {
        await ctxA.close()
        await ctxB.close()
        mediaSrv.close()
        fs.rmSync(dlRoot, { recursive: true, force: true })
    }
})
