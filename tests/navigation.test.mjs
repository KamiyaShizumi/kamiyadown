import { readFile } from 'node:fs/promises'
import { stripTypeScriptTypes } from 'node:module'
import { test } from 'node:test'
import assert from 'node:assert/strict'

const base = new URL('../source/client/src/', import.meta.url)
const loadTS = async name => stripTypeScriptTypes(await readFile(new URL(name, base), 'utf8'), { mode: 'transform' })
const dataURL = source => 'data:text/javascript;base64,' + Buffer.from(source).toString('base64')
const { DesktopNavigator, desktopDestinations, installDesktopNavigation, nativeNavigationIPC, registerDesktopGuard } = await import(dataURL(await loadTS('desktopNavigation.ts')))
const flush = () => new Promise(resolve => setImmediate(resolve))
function deferred() { let resolve; const promise = new Promise(r => { resolve = r }); return { promise, resolve } }
function environment(overrides = {}) {
    const calls = [], messages = []
    return { calls, messages, current: () => 'work', loggedIn: () => true, blocked: () => false,
        navigate: async (...args) => { calls.push(args); return true }, notify: text => messages.push(text), ...overrides }
}

test('finite commands use the existing route IDs and never accept URLs or prototype keys', async () => {
    const env = environment(); const nav = new DesktopNavigator(env)
    for (const command of ['newDownload', 'tasks', 'settings']) assert.equal(await nav.perform(command), 'done')
    assert.deepEqual(env.calls, [['work', '#video-url'], ['task', '.task-search'], ['setting', '#download-folder']])
    for (const command of ['https://fixture.invalid/private', 'work/bv/SYNTHETIC', '__proto__', 'constructor', {}, null]) assert.equal(await nav.perform(command), 'unavailable')
    assert.equal(env.calls.length, 3)
})
test('simulated Command keys match the actual native enum and menu bindings', async () => {
    const swift = await readFile(new URL('../source/desktop-macos/Main.swift', import.meta.url), 'utf8')
    const keys = Object.fromEntries([...swift.matchAll(/case \.(newDownload|tasks|settings): return "([^"]+)"/g)].map(m => [m[2], m[1]]))
    assert.deepEqual(keys, { n: 'newDownload', 2: 'tasks', ',': 'settings' })
    for (const command of Object.values(keys)) assert.match(swift, new RegExp('keyEquivalent: DesktopCommand\\.' + command + '\\.keyEquivalent'))
    assert.match(swift, /create\.keyEquivalentModifierMask = \[\.command\]/)
    assert.match(swift, /tasks\.keyEquivalentModifierMask = \[\.command\]/)
    assert.match(swift, /settings\.keyEquivalentModifierMask = \[\.command\]/)
    const env = environment(); const nav = new DesktopNavigator(env)
    const keyboard = event => event.metaKey && !event.shiftKey && !event.altKey && !event.ctrlKey && keys[event.key]
        ? nav.perform(keys[event.key]) : Promise.resolve('ignored')
    assert.equal(await keyboard({ metaKey: false, key: 'n' }), 'ignored')
    assert.equal(await keyboard({ metaKey: true, key: 'v' }), 'ignored')
    for (const key of ['n', '2', ',']) assert.equal(await keyboard({ metaKey: true, key }), 'done')
    assert.equal(env.calls.length, 3)
    // Native event delivery and AppKit validation still require Mac GUI acceptance.
})
test('duplicate commands coalesce and the controller recovers after failure', async () => {
    const waiting = deferred(); let calls = 0
    const env = environment({ navigate: () => { calls++; return waiting.promise } })
    const nav = new DesktopNavigator(env); const pending = nav.perform('tasks')
    assert.equal(await nav.perform('settings'), 'busy'); assert.equal(calls, 1)
    waiting.resolve(false); assert.equal(await pending, 'blocked')
    env.navigate = async () => { throw Error('synthetic failure') }
    assert.equal(await nav.perform('tasks'), 'blocked')
    env.navigate = async () => true
    assert.equal(await nav.perform('tasks'), 'done')
})
test('dialogs, busy forms and logged-out commands do not start navigation', async () => {
    const env = environment({ blocked: () => true }); const nav = new DesktopNavigator(env)
    assert.equal(await nav.perform('newDownload'), 'busy')
    env.blocked = () => false
    registerDesktopGuard('work', () => false)
    assert.equal(await nav.perform('tasks'), 'busy')
    registerDesktopGuard('work', () => true)
    env.loggedIn = () => false
    assert.equal(await nav.perform('newDownload'), 'blocked')
    assert.equal(await nav.perform('tasks'), 'blocked')
    assert.equal(env.calls.length, 0)
    assert.equal(await nav.perform('settings'), 'done')
})
test('readiness is exact, browser is unchanged, rejected bridge removes its handler', async () => {
    const env = environment(); const nav = new DesktopNavigator(env); const plain = {}
    assert.equal(nativeNavigationIPC(plain), undefined)
    assert.equal(await installDesktopNavigation(nav, plain), false)
    assert.equal(Object.hasOwn(plain, 'kamiyadownNavigate'), false)
    for (const reply of [undefined, {}, { status: 'unavailable' }]) {
        const host = { webkit: { messageHandlers: { desktopNavigation: { async postMessage(message) { assert.deepEqual(message, { action: 'ready' }); return reply } } } } }
        assert.equal(await installDesktopNavigation(nav, host), false)
        assert.equal(host.kamiyadownNavigate, undefined)
    }
    const host = { webkit: { messageHandlers: { desktopNavigation: { postMessage: async () => { throw Error('synthetic rejected frame') } } } } }
    assert.equal(await installDesktopNavigation(nav, host), false); assert.equal(host.kamiyadownNavigate, undefined)
})
test('verified installation invokes only a bounded command; no clipboard access or automatic parse', async () => {
    const env = environment(); const nav = new DesktopNavigator(env); let messages = 0
    const host = { webkit: { messageHandlers: { desktopNavigation: { async postMessage(message) { messages++; assert.deepEqual(message, { action: 'ready' }); return { status: 'ready' } } } } } }
    Object.defineProperty(host, 'navigator', { get() { assert.fail('must not read clipboard') } })
    assert.equal(await installDesktopNavigation(nav, host), true)
    assert.equal(await host.kamiyadownNavigate('newDownload'), 'done')
    assert.equal(messages, 1); assert.deepEqual(env.calls, [['work', '#video-url']])
    assert.deepEqual(Object.keys(desktopDestinations), ['newDownload', 'tasks', 'settings'])
})

// Minimal in-memory DOM boundaries; Route and navigateAndFocus are production code.
let generation = 0
async function routerEnvironment(start = 'work') {
    class FakeWindow extends EventTarget {
        listeners = new Map()
        addEventListener(name, callback, options) { super.addEventListener(name, callback, options); const group = this.listeners.get(name) || new Set(); group.add(callback); this.listeners.set(name, group) }
        removeEventListener(name, callback, options) { super.removeEventListener(name, callback, options); this.listeners.get(name)?.delete(callback) }
    }
    const window = new FakeWindow(); const pages = new Map(); const controls = new Map(); const doc = { activeElement: null }
    let hash = '#/' + start, changes = 0
    const loc = { get hash() { return hash }, set hash(value) { const next = value.startsWith('#') ? value : '#' + value; if (next !== hash) { hash = next; changes++; queueMicrotask(() => window.dispatchEvent(new Event('hashchange'))) } } }
    function element(parent) {
        return { hidden: false, disabled: false, focuses: 0, value: '', classList: { add() {} },
            getClientRects() { return this.hidden || parent?.hidden ? [] : [{}] },
            matches() { return this.disabled }, focus() { this.focuses++; doc.activeElement = this } }
    }
    function page(name, selector) { const p = element(); p.heading = element(p); pages.set(name, p); const input = element(p); input.value = '合成草稿 尚未粘贴'; controls.set(selector, input); return { element: p, input, heading: p.heading } }
    doc.querySelector = selector => selector.includes('.route-page:not([hidden])')
        ? [...pages.values()].find(p => !p.hidden)?.heading || null : controls.get(selector) || null
    globalThis.window = window; globalThis.location = loc; globalThis.document = doc
    globalThis.requestAnimationFrame = callback => { queueMicrotask(() => callback(0)); return 1 }
    globalThis.__testVan = { state: val => ({ val }), tags: { div: () => element() } }
    const source = (await loadTS('router.ts')).replace(/^import .*$/gm, '')
    const router = await import(dataURL('const van = globalThis.__testVan; const animate = async () => {}; const stopMotion = () => {};\n' + source + '\n// isolated ' + ++generation))
    return { ...router, window, loc, doc, page, changes: () => changes }
}
test('production route waits for hooks, focuses the real control, and same-page command preserves draft', async () => {
    const r = await routerEnvironment(); const work = r.page('work', '#video-url'); const settings = r.page('setting', '#download-folder')
    const waiting = deferred(); let loads = 0
    r.Route({ rule: 'work', Loader: () => work.element })
    r.Route({ rule: 'setting', Loader: () => settings.element, onLoad: async () => { loads++; await waiting.promise } })
    await flush()
    const pending = r.navigateAndFocus('setting', '#download-folder'); await flush()
    assert.equal(settings.input.focuses, 0); assert.equal(loads, 1)
    waiting.resolve(); assert.equal(await pending, true)
    assert.equal(r.doc.activeElement, settings.input)
    const before = r.changes(); assert.equal(await r.navigateAndFocus('setting', '#download-folder'), true)
    assert.equal(r.changes(), before); assert.equal(loads, 1)
    assert.equal(await r.navigateAndFocus('work', '#video-url'), true)
    assert.equal(work.input.value, '合成草稿 尚未粘贴'); assert.equal(r.doc.activeElement, work.input)
    assert.equal(r.window.listeners.get('kamiyadown:route-ready').size, 0)
})
test('production route discards late focus after user navigates elsewhere', async () => {
    const r = await routerEnvironment(); const work = r.page('work', '#video-url'); const settings = r.page('setting', '#download-folder'); const task = r.page('task', '.task-search')
    const waiting = deferred()
    r.Route({ rule: 'work', Loader: () => work.element })
    r.Route({ rule: 'setting', Loader: () => settings.element, onLoad: () => waiting.promise })
    r.Route({ rule: 'task', Loader: () => task.element }); await flush()
    const pending = r.navigateAndFocus('setting', '#download-folder'); await flush()
    r.goto('task'); assert.equal(await pending, false)
    waiting.resolve(); await flush()
    assert.equal(settings.input.focuses, 0); assert.equal(settings.element.hidden, true)
    assert.equal(r.window.listeners.get('kamiyadown:route-ready').size, 0)
})
test('production route falls back to the visible heading for a disabled control', async () => {
    const r = await routerEnvironment(); const work = r.page('work', '#video-url'); work.input.disabled = true
    r.Route({ rule: 'work', Loader: () => work.element }); await flush()
    assert.equal(await r.navigateAndFocus('work', '#video-url'), true)
    assert.equal(r.doc.activeElement, work.heading); assert.equal(work.input.focuses, 0)
})
test('production timeout releases listeners without moving focus', async () => {
    const r = await routerEnvironment(); const work = r.page('work', '#video-url'); r.page('setting', '#download-folder')
    r.Route({ rule: 'work', Loader: () => work.element }); await flush()
    const original = globalThis.setTimeout
    globalThis.setTimeout = callback => original(callback, 0)
    try { assert.equal(await r.navigateAndFocus('setting', '#download-folder'), false) }
    finally { globalThis.setTimeout = original }
    assert.equal(r.doc.activeElement, null); assert.equal(r.window.listeners.get('kamiyadown:route-ready').size, 0)
})
test('actual settings hook retains Mac pending paths and keeps browser reload behavior', async () => {
    const source = await readFile(new URL('setting/index.ts', base), 'utf8')
    const dirtyBody = source.match(/hasPendingEdits\(\) \{([\s\S]*?)\n    \}/)[1]
    const hookBody = source.match(/onLoad: \(\) => \{ ([^\n]+) \},/)[1]
    const s = { folder: { val: '/tmp/合成 草稿' }, savedFolder: { val: '/tmp/old' }, ffmpegPath: { val: '/tmp/合成 ffmpeg' }, savedFFmpegPath: { val: '' }, loads: 0, load() { this.loads++ }, hasPendingEdits: new Function(dirtyBody) }
    const hook = new Function('checkLogin', 'nativeNavigationIPC', hookBody)
    let loginChecks = 0
    hook.call(s, () => loginChecks++, () => ({})); assert.equal(s.loads, 0)
    assert.equal(s.folder.val, '/tmp/合成 草稿'); assert.equal(s.ffmpegPath.val, '/tmp/合成 ffmpeg')
    hook.call(s, () => loginChecks++, () => undefined); assert.equal(s.loads, 1)
    s.savedFolder.val = s.folder.val; s.savedFFmpegPath.val = s.ffmpegPath.val
    hook.call(s, () => loginChecks++, () => ({})); assert.equal(s.loads, 2); assert.equal(loginChecks, 3)
})
