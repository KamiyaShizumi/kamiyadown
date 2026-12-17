import { defineConfig } from '@playwright/test'
export default defineConfig({
    testDir: './tests',
    timeout: 20000,
    expect: { timeout: 6000 },
    workers: 2,
    reporter: 'list',
    outputDir: '../../.validation/playwright',
    use: { baseURL: process.env.KAMIYADOWN_TEST_URL || process.env.BILIDOWN_TEST_URL || 'http://127.0.0.1:18098', channel: 'chrome', headless: true, viewport: { width: 1360, height: 1000 }, locale: 'zh-CN', screenshot: 'only-on-failure' },
})
