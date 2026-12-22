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
    const mgmtBase = process.env.KAMIYADOWN_MGMT_URL || 'http://127.0.0.1:18652'
    await page.goto(`${mgmtBase}/#/setting`)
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

    // Unroute and switch to 普通 (1) -> persists across reload.
    await page.unroute('**/api/saveFields')
    await radios.nth(3).click()
    await expect(radios.nth(3)).toHaveAttribute('aria-checked', 'true', { timeout: 5000 })
    await expect(page.locator('.download-tier-legacy-note')).toHaveCount(0)

    await page.reload()
    await expect(page.getByRole('radio', { name: /普通/ })).toHaveAttribute('aria-checked', 'true', { timeout: 8000 })
})
