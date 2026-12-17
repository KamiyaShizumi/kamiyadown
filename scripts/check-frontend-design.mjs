import { chromium } from '../source/client/node_modules/playwright/index.mjs'
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { createServer } from 'node:net'
import { readFile, writeFile, mkdir } from 'node:fs/promises'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(fileURLToPath(new URL('..', import.meta.url)))
const release = resolve(root, process.argv[2] || '.validation/frontend-redesign/release')
const expectedEntry = await readFile(resolve(release, 'static/index.html'))
const entryHash = createHash('sha256').update(expectedEntry).digest('hex')
const output = resolve(root, '.validation/frontend-redesign')
await mkdir(output, { recursive: true })
const port = await new Promise((done, reject) => {
    const reservation = createServer()
    reservation.once('error', reject)
    reservation.listen(0, '127.0.0.1', () => {
        const chosen = reservation.address().port
        reservation.close(() => done(chosen))
    })
})
const base = `http://127.0.0.1:${port}`
const application = spawn(resolve(release, 'kamiyadown.exe'), ['--headless', '--background', '--port', String(port)], { cwd: root, windowsHide: true, stdio: 'ignore' })
let browser
const finished = new Promise(resolve => application.once('exit', resolve))
try {
    let ready = false
    for (let i = 0; i < 60; i++) {
        try { ready = (await fetch(base + '/')).ok } catch {}
        if (ready) break
        await new Promise(resolve => setTimeout(resolve, 100))
    }
    if (!ready) throw new Error('Isolated application did not start')
    if ((await (await fetch(base + '/')).text()) !== expectedEntry.toString()) throw new Error('Test server assets do not match the expected release')
    browser = await chromium.launch({ channel: 'chrome', headless: true })
    const page = await browser.newPage({ locale: 'zh-CN', viewport: { width: 1440, height: 1000 } })
    await page.goto(base + '/#/setting')
    await page.getByRole('heading', { name: '设置', exact: true }).waitFor()
    await page.getByLabel('保存位置', { exact: true }).waitFor()
    const cdp = await page.context().newCDPSession(page)
    await cdp.send('DOM.enable')
    await cdp.send('CSS.enable')
    const { root: document } = await cdp.send('DOM.getDocument')
    const fonts = {}
    for (const selector of ['.settings-page .page-heading h1', '.settings-page .setting-description', '.brand-name']) {
        const { nodeId } = await cdp.send('DOM.querySelector', { nodeId: document.nodeId, selector })
        fonts[selector] = (await cdp.send('CSS.getPlatformFontsForNode', { nodeId })).fonts.map(font => ({ family: font.familyName, glyphs: font.glyphCount, custom: font.isCustomFont }))
    }
    const luminance = hex => {
        const raw = hex.replace('#', '')
        const full = raw.length === 3 ? raw.split('').map(value => value + value).join('') : raw
        const values = full.match(/../g).map(value => {
            const n = parseInt(value, 16) / 255
            return n <= .04045 ? n / 12.92 : ((n + .055) / 1.055) ** 2.4
        })
        return values[0] * .2126 + values[1] * .7152 + values[2] * .0722
    }
    const pairs = [['ink', 'surface'], ['muted', 'surface'], ['muted', 'canvas'], ['accent', 'surface'], ['accent', 'accent-soft'], ['on-accent', 'accent-fill'], ['success-ink', 'surface'], ['danger-ink', 'surface']]
    const contrast = [], layouts = []
    for (const mode of ['light', 'dark']) {
        await page.getByRole('radio', { name: mode === 'light' ? '浅色' : '深色', exact: true }).check()
        const tokens = await page.evaluate(() => {
            const style = getComputedStyle(document.documentElement)
            return Object.fromEntries(['ink', 'surface', 'canvas', 'muted', 'accent', 'accent-soft', 'on-accent', 'accent-fill', 'success-ink', 'danger-ink'].map(name => [name, style.getPropertyValue('--' + name).trim()]))
        })
        for (const [foreground, background] of pairs) {
            const values = [luminance(tokens[foreground]), luminance(tokens[background])].sort((a, b) => b - a)
            const ratio = (values[0] + .05) / (values[1] + .05)
            contrast.push({ mode, foreground, background, ratio: Number(ratio.toFixed(2)), passed: ratio >= 4.5 })
        }
        for (const width of [320, 390, 768, 1024, 1440]) {
            await page.setViewportSize({ width, height: 1000 })
            for (const scale of [100, 200]) {
                await page.evaluate(scale => document.documentElement.style.fontSize = scale + '%', scale)
                const dimensions = await page.evaluate(() => ({ document: document.documentElement.scrollWidth, viewport: innerWidth }))
                layouts.push({ mode, width, scale, ...dimensions, passed: dimensions.document <= dimensions.viewport })
            }
        }
        await page.evaluate(() => document.documentElement.style.removeProperty('font-size'))
        await page.setViewportSize({ width: 1440, height: 1000 })
    }
    const report = { checked_at: new Date().toISOString(), entry_sha256: entryHash, fonts, contrast, layouts, passed: contrast.every(item => item.passed) && layouts.every(item => item.passed) }
    await writeFile(resolve(output, 'quality.json'), JSON.stringify(report, null, 2) + '\n')
    console.log(JSON.stringify({ passed: report.passed, fonts, contrast_checks: contrast.length, layout_checks: layouts.length, failures: [...contrast, ...layouts].filter(item => !item.passed) }, null, 2))
    if (!report.passed) process.exitCode = 1
} finally {
    if (browser) await browser.close()
    try { await fetch(base + '/api/quit') } catch {}
    await Promise.race([finished, new Promise(resolve => setTimeout(resolve, 9000))])
    if (application.exitCode === null) application.kill()
}
