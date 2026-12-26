import { test, expect, Page } from '@playwright/test'
import { resolve } from 'node:path'

const cover = 'data:image/svg+xml;base64,' + Buffer.from('<svg xmlns="http://www.w3.org/2000/svg" width="640" height="360"><rect width="640" height="360" fill="#345578"/><path d="M0 270 160 80 300 240 440 120 640 300v60H0" fill="#7a9baf"/><circle cx="500" cy="70" r="26" fill="#e7c798"/></svg>').toString('base64')
const baseTask = { bvid: 'BV1KX4y1V7sA', cid: 123, format: 80, owner: '示例发布者', cover, folder: 'D:/Downloads/kamiyadown', duration: 183, downloadType: 'merge', createAt: '2026-10-21T10:00:00Z' }
const task = (id: number, status: string, title: string) => ({ ...baseTask, id, status, title })
async function mockApp(page: Page, overrides: Record<string, unknown> = {}) {
    const state = { login: true, startup: false, startupFailure: false, folderFailure: false, deleteFailure: false, qrFailure: false, noAudio: false, connectionFailure: false, progressFailure: false,
        folder: 'D:/Downloads/kamiyadown', tasks: [] as ReturnType<typeof task>[], active: [] as any[], calls: [] as string[], startupWrites: [] as boolean[], creations: [] as any[], qrStatusCalls: 0, ...overrides }
    await page.route('**/api/**', async route => {
        const url = new URL(route.request().url())
        const name = url.pathname.split('/').pop()!
        state.calls.push(name)
        const reply = (data: unknown = null, success = true, message = '') => route.fulfill({ contentType: 'application/json', body: JSON.stringify({ success, data, message }) })
        switch (name) {
            case 'checkLogin': return state.connectionFailure ? route.abort() : reply(null, state.login)
            case 'getFields': return reply({ download_folder: state.folder })
            case 'saveFields':
                if (state.folderFailure) return reply(null, false, '目录不可写，请选择其他位置。')
                state.folder = route.request().postDataJSON()[0][1]
                return reply(null, true, '保存成功')
            case 'getStartup': return reply({ supported: true, enabled: state.startup, otherCopy: false })
            case 'setStartup':
                state.startupWrites.push(route.request().postDataJSON().enabled)
                if (state.startupFailure) return reply(null, false, '无法更新开机自启：访问被拒绝')
                state.startup = route.request().postDataJSON().enabled
                return reply({ supported: true, enabled: state.startup, otherCopy: false })
            case 'getTaskList': return reply(Number(url.searchParams.get('page')) > 0 ? [] : state.tasks)
            case 'getActiveTask': return state.progressFailure ? route.abort() : reply(state.active)
            case 'downloadVideo': return route.fulfill({ contentType: 'video/mp4', path: resolve('../server/task/testdata/video.mp4') })
            case 'deleteTask':
                if (state.deleteFailure) return reply(null, false, '文件正被占用，请稍后重试。')
                state.tasks = state.tasks.filter(t => t.id !== Number(url.searchParams.get('id')))
                return reply()
            case 'getQRInfo': return state.qrFailure ? reply(null, false, '网络暂不可用') : reply({ key: 'test-key', image: cover })
            case 'getQRStatus': state.qrStatusCalls++; return reply(null, false, '未扫码')
            case 'getVideoInfo': return reply({ bvid: baseTask.bvid, title: '山间的一天', desc: '用镜头记录一段安静的山间旅程。', pic: cover, pubdate: 1792530000, duration: 183,
                owner: { mid: 1, name: '示例发布者', face: '' }, dimension: { width: 1920, height: 1080, rotate: 0 }, staff: [],
                pages: [{ cid: 123, page: 1, part: '山间的一天', duration: 183, dimension: { width: 1920, height: 1080, rotate: 0 } }], ugc_season: null })
            case 'getPlayInfo': return reply({ accept_quality: [80, 64], dash: { duration: 183,
                video: [80, 64].map(id => ({ id, codecid: 12, baseUrl: 'https://example.invalid/video', width: 1920, height: 1080, codecs: 'hev1' })),
                audio: state.noAudio ? [] : [{ id: 30280, baseUrl: 'https://example.invalid/audio' }], flac: null } })
            case 'createTask':
                state.creations.push(route.request().postDataJSON())
                state.tasks = [task(10, 'waiting', route.request().postDataJSON()[0].title)]
                return reply()
            default: return reply()
        }
    })
    return state
}
const pageErrors = new WeakMap<Page, string[]>()
test.beforeEach(({ page }) => { const errors: string[] = []; pageErrors.set(page, errors); page.on('pageerror', e => errors.push(e.message)) })
test.afterEach(({ page }) => expect(pageErrors.get(page)).toEqual([]))

const screenshot = async (page: Page, name: string) => page.screenshot({ path: resolve('../../.validation/screenshots', name + '.png'), fullPage: (page.viewportSize()?.width || 1360) > 720, animations: 'disabled' })

test('外观跟随系统，手动选择持久保存，恢复自动切换', async ({ page }) => {
    await mockApp(page, { login: false })
    await page.emulateMedia({ colorScheme: 'light' })
    await page.goto('/#/setting')
    await expect(page.getByRole('heading', { name: '设置', exact: true })).toBeVisible()
    await expect(page.locator('html')).toHaveAttribute('data-bs-theme', 'light')
    await page.emulateMedia({ colorScheme: 'dark' })
    await expect(page.locator('html')).toHaveAttribute('data-bs-theme', 'dark')
    await page.getByRole('radio', { name: '浅色', exact: true }).check()
    await page.reload()
    await expect(page.locator('html')).toHaveAttribute('data-bs-theme', 'light')
    await screenshot(page, 'settings-light')
    await page.getByRole('radio', { name: '深色', exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-bs-theme', 'dark')
    await screenshot(page, 'settings-dark')
    await page.getByRole('radio', { name: '跟随系统', exact: true }).check()
    await page.emulateMedia({ colorScheme: 'light' })
    await expect(page.locator('html')).toHaveAttribute('data-bs-theme', 'light')
})

test('未登录也能设置自启，开关依据保存结果更新', async ({ page }) => {
    const state = await mockApp(page, { login: false })
    await page.goto('/#/setting')
    const toggle = page.locator('#startup-switch')
    await expect(toggle).toBeEnabled()
    await toggle.check()
    await expect(toggle).toBeChecked()
    await expect(page.getByRole('status').filter({ hasText: '已开启，下次登录 Windows 时生效。' })).toBeVisible()
    await toggle.uncheck()
    await expect(toggle).not.toBeChecked()
    expect(state.startupWrites).toEqual([true, false])
    state.startupFailure = true
    await toggle.click()
    await expect(page.getByText('无法更新开机自启：访问被拒绝')).toBeVisible()
    await expect(toggle).not.toBeChecked()
    state.startupFailure = false
    await page.getByRole('button', { name: '重试', exact: true }).click()
    await expect(toggle).toBeEnabled()
    await toggle.check()
    await expect(toggle).toBeChecked()
})

test('下载目录显示保存反馈，失败后可修正并重试', async ({ page }) => {
    const state = await mockApp(page)
    await page.goto('/#/setting')
    const folder = page.getByLabel('保存位置', { exact: true })
    await expect(folder).toHaveValue('D:/Downloads/kamiyadown')
    await folder.fill('')
    await page.locator('#setting-download').getByRole('button', { name: '保存', exact: true }).click()
    await expect(page.getByText('请输入下载目录', { exact: true })).toBeVisible()
    state.folderFailure = true
    await folder.fill('D:/New Downloads')
    await page.locator('#setting-download').getByRole('button', { name: '保存', exact: true }).click()
    await expect(page.getByText('目录不可写，请选择其他位置。')).toBeVisible()
    state.folderFailure = false
    await page.locator('#setting-download').getByRole('button', { name: '保存', exact: true }).click()
    await expect(page.getByText('下载目录已保存，新任务将使用此目录。')).toBeVisible()
    expect(state.folder).toBe('D:/New Downloads')
})

test('解析链接并选择画质下载，创建后进入下载列表', async ({ page }) => {
    const state = await mockApp(page)
    await page.goto('/#/work')
    await expect(page.getByText('从一个链接开始', { exact: true })).toBeVisible()
    await screenshot(page, 'work-empty-light')
    await page.emulateMedia({ colorScheme: 'dark' })
    await screenshot(page, 'work-empty-dark')
    await page.emulateMedia({ colorScheme: 'light' })
    expect(state.calls).not.toContain('getPopularVideos')
    await page.getByRole('button', { name: '解析视频', exact: true }).click()
    await expect(page.getByText('请先输入视频链接或 BV、EP、SS 号。')).toBeVisible()
    await page.getByLabel('视频链接', { exact: true }).fill('not-a-video')
    await page.getByLabel('视频链接', { exact: true }).press('Enter')
    await expect(page.getByText('链接格式不正确，请输入哔哩哔哩链接或有效的视频编号。')).toBeVisible()
    await page.getByLabel('视频链接', { exact: true }).fill('BV1KX4y1V7sA')
    await page.getByLabel('视频链接', { exact: true }).press('Enter')
    await expect(page.getByRole('heading', { name: '山间的一天', exact: true })).toBeVisible()
    await screenshot(page, 'parse-result-light')
    await page.getByRole('button', { name: '下一步：下载设置' }).click()
    const modal = page.getByRole('dialog', { name: '选择画质与下载方式' })
    await expect(modal.getByLabel('画质：山间的一天')).toBeVisible()
    await modal.getByLabel('画质：山间的一天').selectOption('1')
    await screenshot(page, 'download-options-light')
    await modal.getByLabel('下载方式').selectOption('audio')
    await modal.getByRole('button', { name: '开始下载', exact: true }).click()
    await expect(page.getByRole('heading', { name: '任务队列', exact: true })).toBeVisible()
    expect(state.creations[0][0].downloadType).toBe('audio')
    expect(state.creations[0][0].format).toBe(64)
})

test('筛选、搜索和失败状态可用，等待任务会继续更新', async ({ page }) => {
    const list = [task(1, 'done', '完成的视频'), task(2, 'error', '失败的视频'), task(3, 'waiting', '排队的视频')]
    const state = await mockApp(page, { tasks: list })
    await page.goto('/#/task')
    await expect(page.getByText('完成的视频', { exact: true })).toBeVisible()
    await page.getByRole('button', { name: '失败', exact: true }).click()
    await expect(page.getByText('失败的视频', { exact: true })).toBeVisible()
    await expect(page.getByText('完成的视频', { exact: true })).not.toBeVisible()
    await page.getByRole('button', { name: '全部', exact: true }).click()
    await page.getByRole('searchbox').fill('不存在的标题')
    await expect(page.getByText('没有匹配的下载', { exact: true })).toBeVisible()
    await page.getByRole('searchbox').clear()
    state.active = [{ ...list[2], status: 'running', audioProgress: .42, videoProgress: 0, mergeProgress: 0 }]
    await expect(page.getByText('正在下载音频 42%', { exact: true })).toBeVisible({ timeout: 7000 })
    await screenshot(page, 'downloads-light')
    await page.emulateMedia({ colorScheme: 'dark' })
    await screenshot(page, 'downloads-dark')
    await page.getByRole('link', { name: '设置', exact: true }).click()
    const count = state.calls.filter(c => c === 'getActiveTask').length
    await page.waitForTimeout(1800)
    expect(state.calls.filter(c => c === 'getActiveTask').length).toBe(count)
})

test('删除必须确认，删除失败后保留原任务且可再次操作', async ({ page }) => {
    const state = await mockApp(page, { tasks: [task(1, 'done', '完成的视频')], deleteFailure: true })
    await page.goto('/#/task')
    const remove = page.getByRole('button', { name: '删除 完成的视频', exact: true })
    await remove.click()
    await page.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
    expect(state.calls).not.toContain('deleteTask')
    await remove.click()
    await page.getByRole('dialog').getByRole('button', { name: '删除', exact: true }).click()
    await expect(page.getByText('文件正被占用，请稍后重试。')).toBeVisible()
    await expect(remove).toBeEnabled()
    state.deleteFailure = false
    await remove.click()
    await page.getByRole('dialog').getByRole('button', { name: '删除', exact: true }).click()
    await expect(page.getByText('还没有下载任务', { exact: true })).toBeVisible()
})

test('登录二维码加载失败可重试，离开登录页停止轮询', async ({ page }) => {
    const state = await mockApp(page, { login: false, qrFailure: true })
    await page.goto('/#/login')
    await expect(page.getByText('二维码加载失败，请检查网络后重试。')).toBeVisible()
    state.qrFailure = false
    await page.getByRole('button', { name: '刷新二维码', exact: true }).click()
    await expect(page.getByRole('img', { name: '使用哔哩哔哩 App 扫描此二维码登录' })).toBeVisible()
    await screenshot(page, 'login-light')
    await expect.poll(() => state.qrStatusCalls).toBeGreaterThan(0)
    await page.getByRole('link', { name: '设置', exact: true }).click()
    const count = state.qrStatusCalls
    await page.waitForTimeout(1800)
    expect(state.qrStatusCalls).toBe(count)
    await expect(page.getByRole('heading', { name: '登录哔哩哔哩' })).not.toBeVisible()
})

test('窄屏和放大文本下控件可用且页面没有横向溢出', async ({ page }) => {
    await mockApp(page, { login: false })
    await page.setViewportSize({ width: 390, height: 844 })
    await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
    await page.goto('/#/setting')
    await expect(page.locator('#startup-switch')).toBeEnabled()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await screenshot(page, 'settings-mobile-dark')
    await page.getByRole('link', { name: '新建下载', exact: true }).click()
    await expect(page.getByRole('heading', { name: '登录哔哩哔哩' })).toBeVisible()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await screenshot(page, 'login-mobile-dark')
    await page.getByRole('link', { name: '设置', exact: true }).click()
    await page.addStyleTag({ content: 'html { font-size: 200% } body { font-size: 1rem }' })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

test('外观在浏览器存储不可用时仍可切换', async ({ page }) => {
    await page.addInitScript(() => { Storage.prototype.getItem = () => { throw new Error('blocked') }; Storage.prototype.setItem = () => { throw new Error('blocked') } })
    await mockApp(page, { login: false })
    await page.goto('/#/setting')
    await page.getByRole('radio', { name: '深色', exact: true }).check()
    await expect(page.locator('html')).toHaveAttribute('data-bs-theme', 'dark')
})


test('实时速度按任务显示，总速度包含所有下载任务', async ({ page }) => {
    const first = task(1, 'running', '下载任务一')
    const second = task(2, 'running', '下载任务二')
    const merge = task(3, 'running', '正在合并的任务')
    const state = await mockApp(page, { tasks: [first, second, merge], active: [
        { ...first, phase: 'video', videoProgress: .4, audioProgress: 1, mergeProgress: 0, downloadSpeed: 4 * 1024 ** 2, downloadedBytes: 40 * 1024 ** 2, totalBytes: 100 * 1024 ** 2, progressKnown: true },
        { ...second, phase: 'audio', videoProgress: 0, audioProgress: .5, mergeProgress: 0, downloadSpeed: 512 * 1024, downloadedBytes: 5 * 1024 ** 2, totalBytes: 10 * 1024 ** 2, progressKnown: true },
        { ...merge, phase: 'merging', videoProgress: 1, audioProgress: 1, mergeProgress: .6, downloadSpeed: 99999999, progressKnown: true },
    ] })
    await page.goto('/#/task')
    const row = page.locator('.task-item').filter({ hasText: '下载任务一' })
    await expect(row.getByLabel('下载速度', { exact: true })).toHaveText('4.0 MB/s')
    await expect(row.getByText('40.0 MB / 100 MB', { exact: true })).toBeVisible()
    await expect(page.locator('.transfer-overview')).toContainText('4.5 MB/s')
    await page.getByRole('searchbox').fill('下载任务一')
    await expect(page.locator('.task-item:visible')).toHaveCount(1)
    await expect(page.locator('.transfer-overview')).toContainText('4.5 MB/s')
    await page.getByRole('searchbox').clear()
    await expect(page.locator('.task-item').filter({ hasText: '正在合并的任务' }).getByLabel('下载速度', { exact: true })).not.toBeVisible()
    await page.emulateMedia({ colorScheme: 'dark' })
    await screenshot(page, 'download-speeds-dark')
    state.active[0].downloadSpeed = 2 * 1024 ** 2
    await expect(row.getByLabel('下载速度', { exact: true })).toHaveText('2.0 MB/s')
    await page.setViewportSize({ width: 390, height: 844 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await screenshot(page, 'download-speeds-mobile-dark')
})

test('未知文件大小不显示百分比，完成后清除速度', async ({ page }) => {
    const current = task(1, 'running', '未知大小的下载')
    const state = await mockApp(page, { tasks: [current], active: [
        { ...current, phase: 'video', videoProgress: 0, audioProgress: 1, mergeProgress: 0, downloadSpeed: 2048, downloadedBytes: 4096, totalBytes: -1, progressKnown: false },
    ] })
    await page.goto('/#/task')
    await expect(page.getByLabel('下载速度', { exact: true })).toHaveText('2.0 KB/s')
    const progress = page.getByRole('progressbar')
    await expect(progress).not.toHaveAttribute('aria-valuenow')
    await expect(page.locator('.status-badge')).toHaveText('正在下载视频')
    state.active[0].progressKnown = true
    state.active[0].totalBytes = 8192
    state.active[0].videoProgress = .5
    await expect(progress).toHaveAttribute('aria-valuenow', '50')
    state.active[0].progressKnown = false
    await expect(progress).not.toHaveAttribute('aria-valuenow')
    state.active[0].status = 'done'
    state.active[0].phase = 'done'
    state.active[0].downloadSpeed = 999999
    await expect(page.locator('.transfer-overview')).toContainText('0 B/s')
    await expect(page.getByLabel('下载速度', { exact: true })).not.toBeVisible()
    await expect(page.getByRole('progressbar')).not.toBeVisible()
})

test('缺少音频时显示原因，改为仅视频后可以继续下载', async ({ page }) => {
    const state = await mockApp(page, { noAudio: true })
    await page.goto('/#/work')
    await page.getByLabel('视频链接', { exact: true }).fill('BV1KX4y1V7sA')
    await page.getByLabel('视频链接', { exact: true }).press('Enter')
    await page.getByRole('button', { name: '下一步：下载设置' }).click()
    const modal = page.getByRole('dialog', { name: '选择画质与下载方式' })
    const start = modal.getByRole('button', { name: '开始下载', exact: true })
    await start.click()
    await expect(modal.getByRole('alert')).toHaveText('未找到可用的音频，请选择仅视频或稍后重试。')
    await expect(start).toBeEnabled()
    expect(state.creations).toHaveLength(0)
    await modal.getByLabel('下载方式').selectOption('video')
    await start.click()
    await expect(page.getByRole('heading', { name: '任务队列', exact: true })).toBeVisible()
    expect(state.creations[0][0].downloadType).toBe('video')
    expect(state.creations[0][0].audio).toBe('')
})


test('导航状态准确，键盘可跳到主要内容', async ({ page }) => {
    await mockApp(page)
    await page.goto('/#/work')
    const navigation = page.getByRole('navigation', { name: '主导航' })
    await expect(navigation.getByRole('link', { name: '新建下载', exact: true })).toHaveAttribute('aria-current', 'page')
    await expect(navigation.locator('[aria-current]')).toHaveCount(1)
    await page.keyboard.press('Tab')
    await expect(page.getByRole('link', { name: '跳到主要内容' })).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(page.locator('#main-content')).toBeFocused()
    await navigation.getByRole('link', { name: '设置', exact: true }).click()
    await expect(navigation.locator('[aria-current]')).toHaveCount(1)
    await expect(navigation.getByRole('link', { name: '设置', exact: true })).toHaveAttribute('aria-current', 'page')
    await expect(navigation.getByRole('link', { name: '设置', exact: true })).toBeFocused()
})

test('下载选项支持键盘关闭，并返回触发按钮', async ({ page }) => {
    await mockApp(page)
    await page.goto('/#/work')
    await page.getByLabel('视频链接', { exact: true }).fill('BV1KX4y1V7sA')
    await page.getByLabel('视频链接', { exact: true }).press('Enter')
    const trigger = page.getByRole('button', { name: '下一步：下载设置' })
    await trigger.click()
    const modal = page.getByRole('dialog', { name: '选择画质与下载方式' })
    await expect(modal).toBeFocused()
    await expect(modal.getByLabel('视频编码')).toBeEnabled()
    await modal.getByLabel('下载方式').selectOption('audio')
    await expect(modal.getByLabel('视频编码')).toBeDisabled()
    await page.keyboard.press('Escape')
    await expect(modal).not.toBeVisible()
    await expect(trigger).toBeFocused()
})

test('窄屏下载选项可滚动，放大文字后没有横向溢出', async ({ page }) => {
    await mockApp(page)
    await page.setViewportSize({ width: 390, height: 844 })
    await page.emulateMedia({ colorScheme: 'dark', reducedMotion: 'reduce' })
    await page.goto('/#/work')
    await page.getByLabel('视频链接', { exact: true }).fill('BV1KX4y1V7sA')
    await page.getByLabel('视频链接', { exact: true }).press('Enter')
    await page.getByRole('button', { name: '下一步：下载设置' }).click()
    const modal = page.getByRole('dialog', { name: '选择画质与下载方式' })
    await expect(modal.getByLabel('下载方式')).toBeVisible()
    expect(await modal.locator('.modal-body').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await screenshot(page, 'download-options-mobile-dark')
    await page.addStyleTag({ content: 'html { font-size: 200% }' })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    expect(await modal.locator('.modal-body').evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    await modal.getByRole('button', { name: '关闭下载选项' }).click()
    await expect(modal).not.toBeVisible()
})

test('播放器使用下载编号，中文控件可用，关闭后释放媒体', async ({ page }) => {
    await mockApp(page, { tasks: [task(1, 'done', '山间的一天')] })
    await page.goto('/#/task')
    const trigger = page.getByRole('button', { name: '播放 山间的一天', exact: true })
    await trigger.click()
    const modal = page.getByRole('dialog', { name: '媒体播放器' })
    await expect(modal).toBeVisible()
    const video = page.locator('.player-dialog video')
    await expect(video).toHaveAttribute('src', '/api/downloadVideo?id=1')
    await expect.poll(() => video.evaluate(el => (el as HTMLVideoElement).readyState)).toBeGreaterThan(0)
    await expect(modal.getByRole('button', { name: '播放设置', exact: true })).toBeVisible()
    await screenshot(page, 'player-light')
    const downloadPromise = page.waitForEvent('download')
    await modal.getByRole('button', { name: '下载文件', exact: true }).click()
    const download = await downloadPromise
    expect(download.suggestedFilename()).toBe('山间的一天.mp4')
    await page.keyboard.press('Escape')
    await expect(modal).not.toBeVisible()
    await expect(video).not.toHaveAttribute('src')
    await expect(trigger).toBeFocused()
})

test('连接失败显示恢复操作，重新连接后可继续解析', async ({ page }) => {
    const state = await mockApp(page, { connectionFailure: true })
    await page.goto('/#/work')
    await expect(page.getByRole('heading', { name: '暂时无法连接' })).toBeVisible()
    await screenshot(page, 'connection-error-light')
    state.connectionFailure = false
    await page.getByRole('button', { name: '重新连接' }).click()
    await expect(page.getByLabel('视频链接', { exact: true })).toBeVisible()
})

test('退出应用先确认，成功后显示退出状态', async ({ page }) => {
    const state = await mockApp(page)
    await page.goto('/#/setting')
    await page.getByRole('button', { name: '退出应用', exact: true }).click()
    await page.getByRole('dialog').getByRole('button', { name: '取消', exact: true }).click()
    await expect(page.getByRole('dialog')).toHaveCount(0)
    expect(state.calls).not.toContain('quit')
    await page.getByRole('button', { name: '退出应用', exact: true }).click()
    await screenshot(page, 'exit-confirm-light')
    await page.getByRole('dialog').getByRole('button', { name: '退出应用', exact: true }).click()
    await expect(page.getByRole('heading', { name: 'kamiyadown 已退出' })).toBeVisible()
    expect(state.calls).toContain('quit')
})

test('进度连接失败清除旧速度，恢复后继续显示', async ({ page }) => {
    const current = task(1, 'running', '持续下载的视频')
    const state = await mockApp(page, { tasks: [current], active: [{ ...current, phase: 'video', audioProgress: 1, videoProgress: .5, mergeProgress: 0, downloadSpeed: 2048, progressKnown: true }] })
    await page.goto('/#/task')
    await expect(page.getByLabel('下载速度', { exact: true })).toHaveText('2.0 KB/s')
    state.progressFailure = true
    await expect(page.locator('.sync-status-bar')).toBeVisible()
    await expect(page.locator('.transfer-overview')).toContainText('旧快照')
    state.progressFailure = false
    await page.locator('.sync-reconnect-btn').click()
    await expect(page.getByLabel('下载速度', { exact: true })).toHaveText('2.0 KB/s')
    await expect(page.getByText('进度暂时无法更新，请检查应用是否仍在运行。')).not.toBeVisible()
})

test('320 像素与放大文字下保持完整导航和长标题布局', async ({ page }) => {
    await mockApp(page, { tasks: [task(1, 'done', '一段很长的视频标题用来验证窄屏下的文字换行与文件操作是否保持可用')] })
    await page.setViewportSize({ width: 320, height: 740 })
    await page.goto('/#/task')
    await page.addStyleTag({ content: 'html { font-size: 200% }' })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
    await page.getByRole('navigation').getByRole('link', { name: '设置', exact: true }).click()
    await expect(page.locator('#startup-switch')).toBeEnabled()
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

const prepareOptions = async (page: Page) => {
    await page.goto('/#/work')
    await page.getByLabel('视频链接', { exact: true }).fill('BV1KX4y1V7sA')
    await page.getByLabel('视频链接', { exact: true }).press('Enter')
    await expect(page.getByRole('button', { name: '下一步：下载设置' })).toBeVisible()
}

test('动效可中断：弹窗打开途中立即按 Escape，并可再次打开', async ({ page }) => {
    await mockApp(page)
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await prepareOptions(page)
    const trigger = page.getByRole('button', { name: '下一步：下载设置' })
    await trigger.evaluate(el => { (el as HTMLElement).focus(); (el as HTMLElement).click(); document.activeElement?.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true })) })
    await expect(page.locator('.modal-backdrop')).toHaveCount(0)
    await expect(trigger).toBeFocused()
    await trigger.click()
    await expect(page.getByRole('dialog', { name: '选择画质与下载方式' })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(page.locator('.modal-backdrop')).toHaveCount(0)
    await expect(page.locator('body')).not.toHaveClass(/modal-open/)
})

test('动效可中断：打开弹窗时快速切页，以最终页面为准', async ({ page }) => {
    await mockApp(page)
    await prepareOptions(page)
    await page.getByRole('button', { name: '下一步：下载设置' }).evaluate(el => {
        (el as HTMLElement).click()
        location.hash = '/task'
    })
    await expect(page.getByRole('heading', { name: '任务队列', exact: true })).toBeVisible()
    await expect(page.locator('.modal-backdrop')).toHaveCount(0)
    await page.evaluate(() => { location.hash = '/work'; setTimeout(() => location.hash = '/setting', 10) })
    await expect(page.getByRole('heading', { name: '设置', exact: true })).toBeVisible()
    await expect(page.getByLabel('视频链接', { exact: true })).not.toBeVisible()
    await expect.poll(() => page.evaluate(() => document.getAnimations().filter(a => a.playState === 'running' && a.effect instanceof KeyframeEffect && (a.effect.target as HTMLElement)?.closest('.route-page[hidden]')).length)).toBe(0)
})

test('减少动态效果即时停止动画，弹窗和确认流程保持可用', async ({ page }) => {
    const state = await mockApp(page)
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await prepareOptions(page)
    await page.getByRole('button', { name: '下一步：下载设置' }).click()
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await expect.poll(() => page.evaluate(() => document.getAnimations().filter(a => a.playState === 'running').length)).toBe(0)
    await page.keyboard.press('Escape')
    await expect(page.locator('.modal-backdrop')).toHaveCount(0)
    await page.getByRole('navigation').getByRole('link', { name: '设置', exact: true }).click()
    await page.getByRole('button', { name: '退出应用', exact: true }).click()
    await page.keyboard.press('Escape')
    await expect(page.locator('.confirm-dialog')).toHaveCount(0)
    expect(state.calls).not.toContain('quit')
    await expect(page.getByRole('button', { name: '退出应用', exact: true })).toBeFocused()
})

test('真实进度平滑插值，保留元素并在阶段变化时重置', async ({ page }) => {
    const current = task(1, 'running', '平滑进度的视频')
    const state = await mockApp(page, { tasks: [current], active: [{ ...current, phase: 'video', videoProgress: .2, downloadSpeed: 1024, progressKnown: true }] })
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await page.goto('/#/task')
    const progress = page.getByRole('progressbar')
    await expect(progress).toHaveAttribute('aria-valuenow', '20')
    const bar = await progress.locator('div').elementHandle()
    state.active[0].videoProgress = .8
    await expect(progress).toHaveAttribute('aria-valuenow', '80')
    expect(await bar!.evaluate(el => el === document.querySelector('.task-progress > div'))).toBe(true)
    expect(await bar!.evaluate(el => el.getAttribute('style'))).toContain('scaleX(0.8)')
    expect(await bar!.evaluate(el => getComputedStyle(el).transitionProperty)).toBe('transform')
    await expect.poll(() => bar!.evaluate(el => Number(new DOMMatrix(getComputedStyle(el).transform).a))).toBeCloseTo(.8, 2)
    state.active[0].phase = 'audio'
    state.active[0].audioProgress = .1
    await expect(progress).toHaveAttribute('data-phase', 'audio')
    expect(await progress.locator('div').evaluate(el => Number(new DOMMatrix(getComputedStyle(el).transform).a))).toBeCloseTo(.1, 2)
    await page.emulateMedia({ reducedMotion: 'reduce' })
    state.active[0].audioProgress = .6
    await expect(progress).toHaveAttribute('aria-valuenow', '60')
    expect(await progress.locator('div').evaluate(el => Number(new DOMMatrix(getComputedStyle(el).transform).a))).toBeCloseTo(.6, 2)
})

test('筛选保留下载记录元素和焦点，连续输入不重建列表', async ({ page }) => {
    await mockApp(page, { tasks: [task(1, 'done', '山间的一天'), task(2, 'error', '另一个视频')] })
    await page.goto('/#/task')
    const row = page.getByRole('button', { name: '播放 山间的一天', exact: true })
    await expect(row).toBeVisible()
    const original = await row.elementHandle()
    const search = page.getByLabel('搜索下载记录')
    await search.fill('山间')
    await expect(search).toBeFocused()
    await expect(page.getByRole('button', { name: '删除 另一个视频', exact: true })).not.toBeVisible()
    await page.waitForTimeout(1100) // Cross VanJS's detached-binding cleanup interval.
    await search.fill('')
    expect(await original!.evaluate(el => el === document.querySelector('.task-actions button[aria-label="播放 山间的一天"]'))).toBe(true)
    await page.getByRole('button', { name: '已完成', exact: true }).click()
    await expect(row).toBeVisible()
    await page.getByRole('button', { name: '全部', exact: true }).click()
    await expect(page.getByRole('button', { name: '删除 另一个视频', exact: true })).toBeVisible()
})

test('弹窗动效关键帧可见，结束后释放动画实例', async ({ page }) => {
    await mockApp(page)
    await page.emulateMedia({ reducedMotion: 'no-preference' })
    await prepareOptions(page)
    await page.getByRole('button', { name: '下一步：下载设置' }).evaluate(el => {
        (el as HTMLElement).click()
        for (const animation of document.getAnimations()) {
            if (animation.effect instanceof KeyframeEffect && (animation.effect.target as HTMLElement)?.matches('.modal-content, .modal-backdrop')) animation.pause()
        }
    })
    const panel = page.locator('.download-dialog .modal-content')
    const snapshots: unknown[] = []
    for (const time of [0, 110, 220]) {
        await page.evaluate(time => {
            for (const animation of document.getAnimations()) {
                if (animation.effect instanceof KeyframeEffect && (animation.effect.target as HTMLElement)?.matches('.modal-content, .modal-backdrop')) animation.currentTime = time
            }
        }, time)
        snapshots.push({ time, ...await panel.evaluate(el => ({ opacity: getComputedStyle(el).opacity, transform: getComputedStyle(el).transform })) })
        await page.screenshot({ path: resolve('../../.validation/motion', `modal-${time}.png`) })
    }
    await test.info().attach('modal-keyframes', { body: JSON.stringify(snapshots, null, 2), contentType: 'application/json' })
    await page.keyboard.press('Escape')
    await expect(page.locator('.modal-backdrop')).toHaveCount(0)
    await expect.poll(() => page.evaluate(() => document.getAnimations().filter(a => a.effect instanceof KeyframeEffect && (a.effect.target as HTMLElement)?.matches('.modal-content, .modal-backdrop')).length)).toBe(0)
})

test('详细进度可展开与收起，显示分轨信息、遥测与取消操作', async ({ page }) => {
    const running = task(1, 'running', '杜比视界测试任务')
    const failed = task(2, 'error', '失败任务')
    await mockApp(page, {
        tasks: [running, failed],
        active: [{
            ...running,
            phase: 'video',
            videoProgress: .5,
            audioProgress: 1,
            mergeProgress: 0,
            downloadSpeed: 8 * 1024 ** 2,
            downloadedBytes: 50 * 1024 ** 2,
            totalBytes: 100 * 1024 ** 2,
            progressKnown: true,
            avgSpeed: 6 * 1024 ** 2,
            etaSeconds: 12,
            elapsedSeconds: 8,
            activeConnections: 6,
            videoTrack: { state: 'downloading', progress: .5, downloaded: 50 * 1024 ** 2, total: 100 * 1024 ** 2, speed: 8 * 1024 ** 2, known: true, connections: 6, chunksDone: 4, chunksTotal: 8, host: 'upos-sz-mirrorcos.bilivideo.com', codec: 'dvh1.08.08', label: '杜比视界', bitrate: 8500000, retries: 0 },
            audioTrack: { state: 'done', progress: 1, downloaded: 5 * 1024 ** 2, total: 5 * 1024 ** 2, speed: 0, known: true, connections: 0, chunksDone: 2, chunksTotal: 2, host: 'upos-sz-mirrorcos.bilivideo.com', codec: 'ec-3', label: '杜比全景声', bitrate: 1025000, retries: 0 },
            mergeStage: { state: 'waiting', progress: 0, container: 'MP4' },
        }, {
            ...failed,
            errorMessage: '下载服务器返回 HTTP 403',
        }],
    })
    await page.goto('/#/task')
    const expandBtn = page.getByRole('button', { name: '展开详细进度：杜比视界测试任务', exact: true })
    await expandBtn.click()
    const drawer = page.locator('#task-detail-1')
    await expect(drawer).toBeVisible()
    await expect(drawer).toContainText('杜比视界')
    await expect(drawer).toContainText('分片 4/8')
    await expect(drawer).toContainText('6 线程')
    await expect(drawer).toContainText('upos-sz-mirrorcos.bilivideo.com')
    await expect(drawer).toContainText('6.0 MB/s')
    await expect(drawer.getByRole('button', { name: '取消任务' })).toBeVisible()
    await page.getByRole('button', { name: '全部展开', exact: true }).click()
    await expect(page.locator('#task-detail-2')).toContainText('下载服务器返回 HTTP 403')
    await page.setViewportSize({ width: 320, height: 740 })
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
})

test('选择画质界面选项文本不截断，且预估大小随视频、音频与容器实时更新', async ({ page }) => {
    await mockApp(page)
    await page.route('**/api/getPlayInfo**', async route => {
        await route.fulfill({
            contentType: 'application/json',
            body: JSON.stringify({
                success: true,
                data: {
                    accept_quality: [126, 80, 64],
                    dash: {
                        duration: 180,
                        video: [
                            { id: 126, codecid: 12, baseUrl: 'https://example.invalid/dv', width: 3840, height: 2160, frameRate: '60', codecs: 'dvh1.08.08', bandwidth: 12000000 },
                            { id: 80, codecid: 12, baseUrl: 'https://example.invalid/1080-hevc', width: 1920, height: 1080, frameRate: '30', codecs: 'hev1.1.6', bandwidth: 4000000 },
                            { id: 80, codecid: 7, baseUrl: 'https://example.invalid/1080-avc', width: 1920, height: 1080, frameRate: '30', codecs: 'avc1.640032', bandwidth: 6000000 },
                            { id: 64, codecid: 12, baseUrl: 'https://example.invalid/720', width: 1280, height: 720, frameRate: '30', codecs: 'hev1', bandwidth: 1500000 },
                        ],
                        audio: [{ id: 30280, baseUrl: 'https://example.invalid/aac', codecs: 'mp4a.40.2', bandwidth: 192000 }],
                        dolby: { type: 2, audio: [{ id: 30250, baseUrl: 'https://example.invalid/ec3', codecs: 'ec-3', bandwidth: 768000 }] },
                        flac: { display: true, audio: { id: 30251, baseUrl: 'https://example.invalid/flac', codecs: 'fLaC', bandwidth: 1400000 } },
                    },
                },
            }),
        })
    })
    await page.goto('/#/work')
    await page.getByLabel('视频链接', { exact: true }).fill('BV1KX4y1V7sA')
    await page.getByLabel('视频链接', { exact: true }).press('Enter')
    await page.getByRole('button', { name: '下一步：下载设置' }).click()
    const modal = page.getByRole('dialog', { name: '选择画质与下载方式' })
    const spec = modal.locator('.download-item-spec').first()
    const footerCount = modal.locator('.selection-count')

    await expect(spec).toContainText('杜比视界'.length ? '3840×2160' : '')
    await expect(spec).toContainText('Hi-Res 无损')
    await expect(spec).toContainText('MP4')
    const initialSpec = await spec.innerText()
    const initialFooter = await footerCount.innerText()

    // 检查所有可见 select 的文本未超宽截断
    const overflowCount = await modal.evaluate(el => {
        const selects = Array.from(el.querySelectorAll('select')).filter(s => s.clientWidth > 0)
        const canvas = document.createElement('canvas')
        const ctx = canvas.getContext('2d')!
        let bad = 0
        for (const s of selects) {
            const st = getComputedStyle(s)
            ctx.font = `${st.fontWeight} ${st.fontSize} ${st.fontFamily}`
            const avail = s.clientWidth - parseFloat(st.paddingLeft) - parseFloat(st.paddingRight)
            for (const opt of Array.from(s.options)) {
                if (ctx.measureText(opt.text).width > avail + 2) bad++
            }
        }
        return bad
    })
    expect(overflowCount).toBe(0)

    // 切换画质 -> 预估更新
    await modal.getByLabel('画质：山间的一天').selectOption('1')
    await expect(spec).not.toHaveText(initialSpec)
    await expect(footerCount).not.toHaveText(initialFooter)

    // 切换视频编码 -> 预估更新
    const beforeCodec = await spec.innerText()
    await modal.locator('.advanced-options summary').click()
    await modal.getByLabel('视频编码').selectOption('7')
    await expect(spec).not.toHaveText(beforeCodec)

    // 切换音频轨偏好 -> 预估更新
    const beforeAudio = await spec.innerText()
    await modal.getByLabel('音频轨偏好').selectOption('aac')
    await expect(spec).toContainText('192K 高音质')
    await expect(spec).not.toHaveText(beforeAudio)

    // 切换封装容器 -> 标签与预估同时更新
    const beforeContainer = await spec.innerText()
    await modal.getByLabel('封装容器').selectOption('mkv')
    await expect(spec).toContainText('MKV')
    await expect(spec).not.toHaveText(beforeContainer)

    // 切换为仅音频 -> 自动保留 MKV/FLAC 并更新预估
    await modal.getByLabel('下载方式').selectOption('audio')
    await modal.getByLabel('音频轨偏好').selectOption('hires')
    await modal.getByLabel('封装容器').selectOption('auto')
    await expect(spec).toContainText('FLAC')
})

test('包含弹幕可选项联动容器与创建参数，支持设置页弹幕样式与播放器导出', async ({ page }) => {
    const danmakuTask = {
        ...task(9, 'done', '含弹幕视频'),
        outputExt: '.mkv',
        includeDanmaku: true,
        danmakuStatus: 'embedded',
        danmakuCount: 1280,
    }
    const state = await mockApp(page, { tasks: [danmakuTask] })
    await page.route('**/api/downloadDanmaku**', async route => {
        await route.fulfill({ contentType: 'text/plain; charset=utf-8', body: '[Script Info]\nTitle: kamiyadown danmaku\n' })
    })

    // 1. 下载列表详情弹幕轨与播放器导出按钮（在 createTask 覆盖 mock state.tasks 之前验证）
    await page.goto('/#/task')
    await page.getByRole('button', { name: '展开详细进度：含弹幕视频', exact: true }).click()
    const drawer = page.locator('#task-detail-9')
    await expect(drawer).toContainText('弹幕轨')
    await expect(drawer).toContainText('MKV danmaku 轨')
    await expect(drawer).toContainText('1280 条')
    await page.getByRole('button', { name: '播放 含弹幕视频', exact: true }).click()
    const playerModal = page.getByRole('dialog', { name: '媒体播放器' })
    await expect(playerModal).toContainText('PotPlayer')
    const dlPromise = page.waitForEvent('download')
    await playerModal.getByRole('button', { name: '下载弹幕 (.ass)', exact: true }).click()
    const dl = await dlPromise
    expect(dl.suggestedFilename()).toBe('含弹幕视频.ass')
    await playerModal.getByRole('button', { name: '关闭', exact: true }).first().click()

    // 2. 设置页弹幕分组可保存
    await page.goto('/#/setting')
    await page.getByLabel('不透明度', { exact: true }).selectOption('0.65')
    await expect(page.getByText('弹幕样式设置已保存，将应用于新下载任务。')).toBeVisible()

    // 3. ParseModal 包含弹幕开关联动 MKV / MP4 / 仅音频
    await page.goto('/#/work')
    await page.getByLabel('视频链接', { exact: true }).fill('BV1KX4y1V7sA')
    await page.getByRole('button', { name: '解析视频', exact: true }).click()
    await expect(page.getByRole('heading', { name: '山间的一天', exact: true })).toBeVisible()
    await page.getByRole('button', { name: '下一步：下载设置' }).click()
    const modal = page.getByRole('dialog', { name: '选择画质与下载方式' })
    const spec = modal.locator('.download-item-spec').first()
    const dmCheck = modal.getByLabel('包含弹幕')
    await expect(dmCheck).not.toBeChecked()
    await dmCheck.check()
    await expect(modal.locator('.download-item-spec').first()).toContainText('MKV · 含弹幕')
    await modal.locator('.advanced-options summary').click()
    await modal.getByLabel('封装容器').selectOption('mp4')
    await expect(spec).toContainText('MP4 · 外挂 ASS 弹幕')
    await modal.getByLabel('下载方式').selectOption('audio')
    await expect(dmCheck).toBeDisabled()
    await modal.getByLabel('下载方式').selectOption('merge')
    await modal.getByLabel('封装容器').selectOption('auto')
    await modal.getByRole('button', { name: '开始下载', exact: true }).click()
    expect(state.creations[0][0].includeDanmaku).toBe(true)
    expect(state.creations[0][0].outputExt).toBe('.mkv')
})
