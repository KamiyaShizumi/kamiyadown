import { test, expect } from '@playwright/test'
import {
    DEFAULT_DOWNLOAD_THREADS,
    describeLegacyThreads,
    DOWNLOAD_TIERS,
    findDownloadTier,
    normalizeLoadedDownloadThreads,
} from '../src/setting/downloadTier'

test('download tier config defines exact four tiers with conservative default 4 and preserves legacy values', () => {
    expect(DOWNLOAD_TIERS.map(t => t.label)).toEqual(['最快', '极快', '快', '普通'])
    expect(DOWNLOAD_TIERS.map(t => t.connections)).toEqual([16, 8, 4, 1])
    expect(DEFAULT_DOWNLOAD_THREADS).toBe('4')
    expect(findDownloadTier('4')?.label).toBe('快')
    expect(findDownloadTier('1')?.label).toBe('普通')
    expect(findDownloadTier('6')).toBeNull()
    expect(normalizeLoadedDownloadThreads('')).toBe('4')
    expect(normalizeLoadedDownloadThreads(undefined)).toBe('4')
    expect(normalizeLoadedDownloadThreads('2')).toBe('2')
    expect(normalizeLoadedDownloadThreads('6')).toBe('6')
    expect(normalizeLoadedDownloadThreads('12')).toBe('12')
    expect(describeLegacyThreads('6')).toContain('6')
    expect(describeLegacyThreads('4')).toBe('')
})

test('settings UI preserves legacy 6 until user switches, persists 普通 (1), and rolls back on save failure', async ({ page }) => {
    let savedThreads = '6'
    await page.route('**/api/getFields', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
            success: true,
            data: { download_folder: 'C:\\Temp', max_concurrent_downloads: '3', download_threads: savedThreads },
        }),
    }))
    await page.route('**/api/getStartup', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: { supported: true, enabled: false, otherCopy: false } }),
    }))
    await page.route('**/api/health', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: { version: 'v2.4.0', ffmpeg: { available: true, path: 'ffmpeg.exe' } } }),
    }))
    await page.route('**/api/checkLogin', route => route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true }),
    }))

    await page.goto('/#/setting')
    const group = page.getByRole('radiogroup', { name: '下载速度档位' })
    await expect(group).toBeVisible({ timeout: 8000 })
    const radios = group.getByRole('radio')
    await expect(radios).toHaveCount(4)
    await expect(radios.nth(0)).toContainText('最快')
    await expect(radios.nth(1)).toContainText('极快')
    await expect(radios.nth(2)).toContainText('快')
    await expect(radios.nth(3)).toContainText('普通')

    // Legacy value 6 must be shown honestly without falsely selecting any of the 4 tiers.
    await expect(page.locator('.download-tier-legacy-note')).toContainText('6')
    for (let i = 0; i < 4; i++) {
        await expect(radios.nth(i)).toHaveAttribute('aria-checked', 'false')
    }

    // Save failure must roll back selection cleanly.
    await page.route('**/api/saveFields', async route => {
        await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ success: false, message: '模拟保存失败' }),
        })
    })
    await radios.nth(3).click()
    await expect(page.locator('.text-danger', { hasText: '模拟保存失败' })).toBeVisible({ timeout: 5000 })
    await expect(radios.nth(3)).toHaveAttribute('aria-checked', 'false')
    await expect(page.locator('.download-tier-legacy-note')).toContainText('6')

    // Switch to succeeding save handler -> persists 普通 (1) across reload.
    await page.unroute('**/api/saveFields')
    await page.route('**/api/saveFields', async route => {
        const body = route.request().postDataJSON() as [string, string][]
        for (const [k, v] of body) {
            if (k === 'download_threads') savedThreads = v
        }
        await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ success: true, message: 'ok' }),
        })
    })
    await radios.nth(3).click()
    await expect(radios.nth(3)).toHaveAttribute('aria-checked', 'true', { timeout: 5000 })
    await expect(page.locator('.download-tier-legacy-note')).toHaveCount(0)

    await page.reload()
    await expect(page.getByRole('radio', { name: /普通/ })).toHaveAttribute('aria-checked', 'true', { timeout: 8000 })
})
