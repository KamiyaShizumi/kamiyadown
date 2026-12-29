import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { sourceText, moduleURL } from './source-loader.mjs'
const { desktopChannel } = await import(moduleURL(await sourceText('desktopTransport.ts')))
const { DirectoryPicker, nativeDirectoryIPC, absoluteDirectory } = await import(moduleURL(await sourceText('desktopDirectory.ts')))
const { DesktopNavigator, installDesktopNavigation } = await import(moduleURL(await sourceText('desktopNavigation.ts')))
const rawBootstrap = await readFile(new URL('../source/desktop-windows/Bootstrap.js', import.meta.url), 'utf8')
const flush = () => new Promise(resolve => setImmediate(resolve))
function windowsHost({ origin = 'http://127.0.0.1:53123', main = true, seed = 1 } = {}) {
    const requests = [], messages = [], events = {}
    const webview = { postMessage: message => requests.push(message), addEventListener: (name, callback) => messages.push(callback) }
    const host = { chrome: { webview }, addEventListener: (name, callback) => { (events[name] ??= []).push(callback) } }
    host.top = main ? host : {}
    const script = rawBootstrap.replace('@@NONCE@@', JSON.stringify('test-nonce')).replace('@@ORIGIN@@', JSON.stringify('http://127.0.0.1:53123')).replace('@@APPEARANCE@@', JSON.stringify('system'))
    let sample = seed
    vm.runInNewContext(script, { window: host, location: { origin }, crypto: { getRandomValues: array => { for (let i = 0; i < array.length; i++) array[i] = sample + i; sample += 100; return array } } })
    const reply = (request, result, nonce = 'test-nonce') => messages.forEach(callback => callback({ data: { id: request.id, nonce, result } }))
    return { host, requests, reply, hide: () => events.pagehide?.forEach(callback => callback({})), show: () => events.pageshow?.forEach(callback => callback({ persisted: true })) }
}
test('transport detects verified native providers and ordinary browser stays unavailable', async () => {
    for (const host of [null, {}, { kamiyadownDesktopBridge: { platform: 'windows', version: 2, request() {} } }, { get webkit() { throw Error('unavailable') } }]) {
        assert.equal(desktopChannel('directoryPicker', host), undefined)
    }
    const ipc = { postMessage: async () => ({ status: 'ready' }) }
    assert.equal(desktopChannel('desktopNavigation', { webkit: { messageHandlers: { desktopNavigation: ipc } } }), ipc)
    assert.equal(desktopChannel('readClipboard', windowsHost().host), undefined)
})
test('Windows absolute Unicode paths and UNC shares are accepted without file I/O', async () => {
    for (const path of ['C:\\合成 文件夹\\🌸', 'd:/synthetic folder', '\\\\fixture-server\\share\\合成', '/tmp/合成 文件夹']) {
        assert.equal(absoluteDirectory(path), true, path)
        const picker = new DirectoryPicker(() => ({ postMessage: async () => ({ status: 'selected', path }) }))
        assert.deepEqual(await picker.pick(), { status: 'selected', path })
    }
    for (const path of ['C:relative', '\\\\server', '\\\\?\\C:\\fixture', '\\relative', 'https://sample.invalid/', '/tmp/a\0b']) assert.equal(absoluteDirectory(path), false, path)
})
test('bootstrap is limited to its exact own origin and top frame', () => {
    for (const options of [{ origin: 'https://sample.invalid' }, { origin: 'http://127.0.0.1:53124' }, { main: false }]) {
        assert.equal(windowsHost(options).host.kamiyadownDesktopBridge, undefined)
    }
    const property = Object.getOwnPropertyDescriptor(windowsHost().host, 'kamiyadownDesktopBridge')
    assert.equal(property.writable, false); assert.equal(property.configurable, false)
})
test('actual Windows bootstrap drives the same native DirectoryPicker contract', async () => {
    const w = windowsHost(); const picker = new DirectoryPicker(() => nativeDirectoryIPC(w.host))
    const pending = picker.pick(); assert.equal(w.requests.length, 1)
    const request = w.requests[0]
    assert.equal(request.channel, 'directoryPicker'); assert.equal(request.body.action, 'chooseDirectory')
    assert.match(request.id, /^[a-f0-9]{32}-[0-9]+$/)
    let completed = false; pending.then(() => completed = true)
    w.reply(request, { status: 'selected', path: 'C:\\wrong' }, 'foreign-nonce'); await flush(); assert.equal(completed, false)
    w.reply(request, { status: 'selected', path: 'C:\\合成 文件夹' })
    assert.deepEqual(await pending, { status: 'selected', path: 'C:\\合成 文件夹' })
})
test('Windows navigation readiness and invocation reuse the production command controller', async () => {
    const w = windowsHost(); const calls = []
    const controller = new DesktopNavigator({ current: () => 'work', loggedIn: () => true, blocked: () => false, navigate: async (...args) => { calls.push(args); return true }, notify() {} })
    const installed = installDesktopNavigation(controller, w.host)
    assert.equal(w.requests[0].channel, 'desktopNavigation'); w.reply(w.requests[0], { status: 'ready' }); assert.equal(await installed, true)
    assert.equal(await w.host.kamiyadownNavigate('newDownload'), 'done')
    assert.deepEqual(calls, [['work', '#video-url']])
})
test('old document responses cannot fill a new document request; closed document rejects new work', async () => {
    const old = windowsHost({ seed: 1 }); const fresh = windowsHost({ seed: 100 })
    const oldRequest = old.host.kamiyadownDesktopBridge.request('directoryPicker', { action: 'chooseDirectory' })
    const rejected = assert.rejects(oldRequest, /Document closed/); old.hide(); await rejected
    await assert.rejects(old.host.kamiyadownDesktopBridge.request('directoryPicker', { action: 'chooseDirectory' }), /Document closed/)
    const current = fresh.host.kamiyadownDesktopBridge.request('directoryPicker', { action: 'chooseDirectory' }); let completed = false
    current.then(() => completed = true)
    fresh.reply(old.requests[0], { status: 'selected', path: 'C:\\stale' }); await flush(); assert.equal(completed, false)
    fresh.reply(fresh.requests[0], { status: 'cancelled' }); assert.equal((await current).status, 'cancelled')
})
test('unrelated IPC, caller path and concurrent request flood do not cross the bridge', async () => {
    const w = windowsHost(); const bridge = w.host.kamiyadownDesktopBridge
    await assert.rejects(bridge.request('readClipboard', { action: 'read' }))
    await assert.rejects(bridge.request('directoryPicker', { action: 'chooseDirectory', path: 'C:\\unrequested' }))
    assert.equal(w.requests.length, 0)
    const a = bridge.request('directoryPicker', { action: 'chooseDirectory' }), b = bridge.request('desktopNavigation', { action: 'ready' })
    assert.equal((await bridge.request('directoryPicker', { action: 'chooseDirectory' })).status, 'busy')
    assert.equal(w.requests.length, 2); w.reply(w.requests[0], { status: 'cancelled' }); w.reply(w.requests[1], { status: 'ready' }); await Promise.all([a,b])
})
test('history restoration reopens the native bridge and re-announces readiness', async () => {
    const w = windowsHost(); const controller = new DesktopNavigator({ current: () => 'work', loggedIn: () => true, blocked: () => false, navigate: async () => true, notify() {} })
    const ready = installDesktopNavigation(controller, w.host); w.reply(w.requests[0], { status: 'ready' }); await ready
    const initial = w.requests[0].id
    w.hide(); w.show(); await flush()
    assert.equal(w.requests.length, 2); assert.notEqual(w.requests[1].id, initial); assert.equal(w.requests[1].channel, 'desktopNavigation')
    w.reply(w.requests[1], { status: 'ready' }); await flush()
    assert.equal(await w.host.kamiyadownNavigate('settings'), 'done')
})
test('Windows bootstrap only accepts bounded appearance values', async () => {
    const w = windowsHost(); assert.equal(w.host.kamiyadownAppearance, 'system')
    await assert.rejects(w.host.kamiyadownDesktopBridge.request('appearance', { action: 'set', value: 'invalid' }))
    const saved = w.host.kamiyadownDesktopBridge.request('appearance', { action: 'set', value: 'dark' })
    assert.equal(w.requests.length, 1); w.reply(w.requests[0], { status: 'saved' }); assert.equal((await saved).status, 'saved')
})
const themeSource = (await sourceText('theme.ts')).replace(/^import .*$/gm, '').replace(/\bexport /g, '')
function themeContext(platform, preference, local = new Map(), fail = false) {
    const notices = [], writes = []
    const save = async body => { writes.push(body.value); if (fail) return { status: 'error' }; preference.value = body.value; return { status: 'saved' } }
    const native = platform === 'windows' ? { kamiyadownDesktopBridge: { platform, version: 1, request: async (channel, body) => { assert.equal(channel, 'appearance'); return save(body) } } }
        : platform === 'mac' ? { webkit: { messageHandlers: { appearance: { postMessage: save } } } } : {}
    const context = { van: { state: val => ({ val }) }, notify: text => notices.push(text), desktopChannel: channel => desktopChannel(channel, native),
        window: { matchMedia: () => ({ matches: false, addEventListener() {} }), addEventListener() {} },
        localStorage: { getItem: key => local.get(key) ?? null, setItem: (key, value) => local.set(key, value) },
        document: { documentElement: { dataset: {}, style: {} }, querySelector: () => null } }
    if (platform) context.kamiyadownAppearance = preference.value
    vm.runInNewContext(themeSource + '\nglobalThis.themeResult = { appearance, setAppearance };', context)
    return { ...context.themeResult, local, writes, notices, document: context.document }
}
test('both native platforms restore appearance across new origins and serialize writes', async () => {
    for (const platform of ['windows', 'mac']) {
        const preference = { value: 'system' }; const first = themeContext(platform, preference)
        first.setAppearance('light'); first.setAppearance('dark'); await flush()
        assert.deepEqual(first.writes, ['light', 'dark']); assert.equal(preference.value, 'dark')
        const nextOrigin = themeContext(platform, preference, new Map())
        assert.equal(nextOrigin.appearance.val, 'dark'); assert.equal(nextOrigin.document.documentElement.dataset.bsTheme, 'dark')
    }
})
test('native preference errors retain applied appearance and browser storage remains unchanged', async () => {
    const preference = { value: 'system' }; const native = themeContext('windows', preference, new Map(), true)
    native.setAppearance('dark'); await flush(); assert.equal(native.appearance.val, 'dark'); assert.equal(preference.value, 'system'); assert.equal(native.notices.length, 1)
    const browser = themeContext(null, preference, new Map([['kamiyadown.appearance', 'dark']]))
    assert.equal(browser.appearance.val, 'dark'); browser.setAppearance('light'); await flush()
    assert.equal(browser.local.get('kamiyadown.appearance'), 'light'); assert.deepEqual(browser.writes, [])
})
