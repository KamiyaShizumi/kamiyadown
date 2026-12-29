import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import assert from 'node:assert/strict'
import vm from 'node:vm'
import { sourceText, moduleURL } from './source-loader.mjs'
const { desktopChannel } = await import(moduleURL(await sourceText('desktopTransport.ts')))
const theme = (await sourceText('theme.ts')).replace(/^import .*$/gm, '').replace(/\bexport /g, '')
const html = await readFile(new URL('../source/client/index.html', import.meta.url), 'utf8')
const startup = html.match(/<script>\s*([\s\S]*?)<\/script>/)[1]
const storage = map => ({ getItem: key => map.get(key) ?? null, setItem: (key, value) => map.set(key, value) })
const flush = () => new Promise(resolve => setImmediate(resolve))
function page({ platform = 'windows', snapshot = 'system', session = new Map(), local = new Map(), fail = false, blocked = false } = {}) {
    const writes = [], notices = []
    const save = async body => { writes.push(body.value); return { status: fail ? 'error' : 'saved' } }
    const native = platform === 'windows' ? { kamiyadownDesktopBridge: { platform, version: 1, request: (_, body) => save(body) } }
        : platform === 'mac' ? { webkit: { messageHandlers: { appearance: { postMessage: save } } } } : {}
    const media = () => ({ matches: false, addEventListener() {} })
    const context = { van: { state: val => ({ val }) }, notify: value => notices.push(value), desktopChannel: name => desktopChannel(name, native),
        window: { matchMedia: media, addEventListener() {} }, matchMedia: media,
        sessionStorage: blocked ? { getItem() { throw Error('blocked') }, setItem() { throw Error('blocked') } } : storage(session),
        localStorage: storage(local), document: { documentElement: { dataset: {}, style: {} }, querySelector: () => null } }
    if (platform) context.kamiyadownAppearance = context.window.kamiyadownAppearance = snapshot
    vm.runInNewContext(startup, context)
    const firstPaint = context.document.documentElement.dataset.bsTheme
    vm.runInNewContext(theme + '\nglobalThis.result = { appearance, setAppearance };', context)
    return { ...context.result, session, local, firstPaint, writes, notices, resolved: context.document.documentElement.dataset.bsTheme }
}
test('native reload retains a changed selection despite the unchanged launcher snapshot', async () => {
    for (const platform of ['windows', 'mac']) {
        const initial = page({ platform }); initial.setAppearance('dark'); await flush()
        assert.deepEqual(initial.writes, ['dark'])
        const reloaded = page({ platform, session: initial.session, local: initial.local })
        assert.equal(reloaded.appearance.val, 'dark'); assert.equal(reloaded.firstPaint, 'dark'); assert.equal(reloaded.resolved, 'dark')
    }
})
test('new native preference overrides stale browser and mismatched session values before first paint', () => {
    const session = new Map([['kamiyadown.appearance.session', JSON.stringify({ baseline: 'system', value: 'light' })]])
    const next = page({ snapshot: 'dark', session, local: new Map([['kamiyadown.appearance', 'light']]) })
    assert.equal(next.appearance.val, 'dark'); assert.equal(next.firstPaint, 'dark')
})
test('malformed and unavailable session storage fall back to the validated native preference', async () => {
    for (const value of ['{invalid', 'null', '{"baseline":"dark","value":"invalid"}']) {
        const current = page({ snapshot: 'dark', session: new Map([['kamiyadown.appearance.session', value]]) })
        assert.equal(current.appearance.val, 'dark'); assert.equal(current.firstPaint, 'dark')
    }
    const current = page({ snapshot: 'dark', blocked: true }); current.setAppearance('light'); await flush()
    assert.deepEqual(current.writes, ['light']); assert.equal(current.appearance.val, 'light')
})
test('ordinary browsers keep their original local preference and ignore native session data', async () => {
    const session = new Map([['kamiyadown.appearance.session', JSON.stringify({ baseline: 'system', value: 'dark' })]])
    const current = page({ platform: null, session, local: new Map([['kamiyadown.appearance', 'light']]) })
    assert.equal(current.appearance.val, 'light'); assert.equal(current.firstPaint, 'light')
    current.setAppearance('dark'); await flush(); assert.deepEqual(current.writes, [])
    assert.equal(current.local.get('kamiyadown.appearance'), 'dark'); assert.equal(session.size, 1)
})
test('failed native persistence retains the applied selection on reload and reports failure', async () => {
    const current = page({ fail: true }); current.setAppearance('dark'); await flush()
    assert.equal(current.notices.length, 1)
    assert.equal(page({ session: current.session, local: current.local }).appearance.val, 'dark')
})
