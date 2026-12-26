import { test, expect } from '@playwright/test'
import fs from 'node:fs'
import path from 'node:path'

const shotDir = process.env.KAMIYADOWN_R73_SHOT_DIR || ''

async function maybeShot(page: import('@playwright/test').Page, name: string) {
    if (!shotDir) return
    fs.mkdirSync(shotDir, { recursive: true })
    await page.screenshot({ path: path.join(shotDir, `${name}.png`), fullPage: true })
}

test('r73 unified UI: no LAN surfaces, external FFmpeg settings, legacy read-only row, desktop & narrow', async ({ page }) => {
    let savedFFmpeg = ''
    await page.route('**/api/health', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
            success: true,
            data: {
                version: 'v2.4.0',
                managed: false,
                ffmpeg: {
                    available: true,
                    path: savedFFmpeg || 'C:\\Tools\\ffmpeg.exe',
                    configuredPath: savedFFmpeg,
                    guidance: '请安装外部 FFmpeg。',
                },
            },
        }),
    }))
    await page.route('**/api/checkLogin', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, message: '登录成功' }),
    }))
    await page.route('**/api/getFields', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
            success: true,
            data: {
                download_folder: 'C:\\Users\\Demo\\Downloads\\kamiyadown',
                max_concurrent_downloads: '3',
                download_threads: '4',
                ffmpeg_path: savedFFmpeg,
            },
        }),
    }))
    await page.route('**/api/saveFields', async route => {
        const body = route.request().postDataJSON() as [string, string][]
        for (const [k, v] of body) {
            if (k === 'ffmpeg_path') savedFFmpeg = v
        }
        await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ success: true, message: '保存成功' }),
        })
    })
    await page.route('**/api/getStartup', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
            success: true,
            data: { supported: true, enabled: false, otherCopy: false, scopeNote: '仅当前用户登录后启动（默认关闭）。' },
        }),
    }))
    await page.route('**/api/getTaskList*', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
            success: true,
            data: [
                {
                    id: 101,
                    bvid: 'BV1SYNTH00001',
                    cid: 1001,
                    format: 80,
                    title: '合成测试视频 [1080P] [60s]',
                    owner: 'SynthTestUP',
                    cover: '',
                    status: 'done',
                    folder: 'C:\\Users\\Demo\\Downloads\\kamiyadown',
                    duration: 60,
                    downloadType: 'merge',
                    outputExt: '.mp4',
                },
                {
                    id: 102,
                    bvid: 'BV1OLD000001',
                    cid: 1002,
                    format: 80,
                    title: '旧版局域网暂存任务（已冻结）',
                    owner: '历史记录',
                    cover: '',
                    status: 'error',
                    folder: '',
                    duration: 30,
                    downloadType: 'merge',
                    outputExt: '.mkv',
                    deliveryMode: 'staged',
                    stageStatus: 'legacy_removed',
                    errorMessage: '局域网功能已在 v2.4.0 中移除，仅保留历史记录。',
                },
            ],
        }),
    }))
    await page.route('**/api/getActiveTask', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: [] }),
    }))
    await page.route('**/api/getPopularVideos', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: [] }),
    }))

    // Desktop 1280x800
    await page.setViewportSize({ width: 1280, height: 800 })
    await page.goto('/#/work')
    await expect(page.locator('.lan-consent-gate')).toHaveCount(0)
    await expect(page.locator('.nav-claim-link')).toHaveCount(0)
    await expect(page.locator('body')).not.toContainText('局域网托管')
    await expect(page.locator('body')).not.toContainText('领取码')
    await maybeShot(page, 'r73-desktop-work')

    // Task queue: verify local done row + legacy_removed read-only row
    await page.goto('/#/task')
    await expect(page.locator('[data-task-id="101"]')).toContainText('合成测试视频')
    await expect(page.locator('[data-task-id="102"]')).toContainText('历史局域网记录')
    await expect(page.locator('[data-task-id="102"]')).toContainText('已移除')
    const overflowDesktop = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    expect(overflowDesktop).toBeLessThanOrEqual(1)
    await maybeShot(page, 'r73-desktop-queue')

    // Settings: verify external FFmpeg card, no LAN settings, version 2.4.0
    await page.goto('/#/setting')
    await expect(page.locator('#setting-lan')).toHaveCount(0)
    await expect(page.locator('#setting-ffmpeg')).toBeVisible()
    await expect(page.locator('#setting-ffmpeg')).toContainText('已检测到外部 FFmpeg')
    await expect(page.locator('.version-note')).toContainText('2.4.0')
    await page.fill('#ffmpeg-path-input', 'D:\\Custom\\ffmpeg.exe')
    await page.locator('#setting-ffmpeg button[type="submit"]').click()
    await expect(page.locator('#ffmpeg-message')).toContainText('外部 FFmpeg 路径已保存')
    await maybeShot(page, 'r73-desktop-setting-ffmpeg')

    // Dark theme screenshot
    await page.locator('input[name="appearance"][value="dark"]').check()
    await page.waitForTimeout(150)
    await maybeShot(page, 'r73-desktop-dark-setting')

    // Narrow 390x844 mobile viewport
    await page.locator('input[name="appearance"][value="light"]').check()
    await page.setViewportSize({ width: 390, height: 844 })
    await page.goto('/#/setting')
    await expect(page.locator('#setting-ffmpeg')).toBeVisible()
    const overflowSetting = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    expect(overflowSetting).toBeLessThanOrEqual(1)
    await maybeShot(page, 'r73-mobile-setting')

    await page.goto('/#/task')
    await expect(page.locator('[data-task-id="102"]')).toBeVisible()
    const overflowQueue = await page.evaluate(() => document.documentElement.scrollWidth - window.innerWidth)
    expect(overflowQueue).toBeLessThanOrEqual(1)
    await maybeShot(page, 'r73-mobile-queue')
})
