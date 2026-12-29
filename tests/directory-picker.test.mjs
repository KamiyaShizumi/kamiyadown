import { readFile } from 'node:fs/promises'
import { stripTypeScriptTypes } from 'node:module'
import { test } from 'node:test'
import assert from 'node:assert/strict'

const root = new URL('../', import.meta.url)
const ts = await readFile(new URL('source/client/src/desktopDirectory.ts', root), 'utf8')
const { DirectoryPicker, nativeDirectoryIPC } = await import('data:text/javascript;base64,' + Buffer.from(stripTypeScriptTypes(ts, { mode: 'transform' })).toString('base64'))
const settings = await readFile(new URL('source/client/src/setting/index.ts', root), 'utf8')
const AsyncFunction = Object.getPrototypeOf(async function () {}).constructor
// Run the production methods, with only Van state and the IPC/API boundaries replaced.
const chooseBody = settings.match(/async chooseDownloadFolder\(\) \{([\s\S]*?)\n    \}\n    DownloadSection/)[1]
const submitBody = settings.match(/onsubmit: async event => \{([\s\S]*?)\n            \} \},\n                label/)[1]
function state() {
    return Object.fromEntries(Object.entries({ folder: '/tmp/old', savedFolder: '/tmp/old', folderBusy: false, folderChoosing: false, folderLoading: false, folderMessage: '原提示', folderError: true }).map(([k, val]) => [k, { val }]))
}
function deferred() { let resolve; const promise = new Promise(r => { resolve = r }); return { promise, resolve } }
function pick(result) { return new DirectoryPicker(() => ({ postMessage: async () => result })) }
function choose(s, picker, route = () => 'setting') { return new AsyncFunction('desktopDirectoryPicker', 'nowHash', chooseBody).call(s, picker, route) }
function save(s, api) { return new AsyncFunction('saveFields', 'event', submitBody).call(s, api, { preventDefault() {} }) }

test('browser has no native picker and unrelated WebKit handlers stay unavailable', async () => {
    assert.equal(nativeDirectoryIPC({}), undefined)
    assert.equal(nativeDirectoryIPC({ webkit: { messageHandlers: { other: {} } } }), undefined)
    assert.equal(nativeDirectoryIPC({ webkit: { messageHandlers: { directoryPicker: {} } } }), undefined)
    assert.equal(new DirectoryPicker(() => undefined).available, false)
    assert.deepEqual(await new DirectoryPicker(() => undefined).pick(), { status: 'unavailable' })
})
test('only the fixed request is sent and Unicode, spaces and quotes remain exact', async () => {
    const path = '/tmp/合成 文件夹/"引用"/emoji-🌸'
    let calls = 0
    const ipc = { async postMessage(message) { calls++; assert.deepEqual(message, { action: 'chooseDirectory' }); return { status: 'selected', path } } }
    const picker = new DirectoryPicker(() => ipc)
    assert.equal(nativeDirectoryIPC({ webkit: { messageHandlers: { directoryPicker: ipc } } }), ipc)
    assert.equal(picker.available, true)
    assert.deepEqual(await picker.pick(), { status: 'selected', path })
    assert.equal(calls, 1)
})
test('one request at a time and cancellation permits another attempt', async () => {
    const waiting = deferred(); let calls = 0
    const picker = new DirectoryPicker(() => ({ postMessage() { calls++; return waiting.promise } }))
    const pending = picker.pick()
    assert.deepEqual(await picker.pick(), { status: 'busy' })
    assert.equal(calls, 1)
    waiting.resolve({ status: 'cancelled' })
    assert.deepEqual(await pending, { status: 'cancelled' })
    assert.deepEqual(await picker.pick(), { status: 'cancelled' })
    assert.equal(calls, 2)
})
test('malformed native replies cannot change a path', async () => {
    for (const raw of [null, 1, 'selected', {}, { status: 'selected' }, { status: 'selected', path: 'relative' }, { status: 'selected', path: '/tmp/a\0b' }, { status: 'selected', path: 7 }, { status: 'unknown' }]) {
        assert.deepEqual(await pick(raw).pick(), { status: 'error' })
    }
    for (const status of ['cancelled', 'busy', 'unavailable']) assert.deepEqual(await pick({ status }).pick(), { status })
})
test('rejected IPC recovers for a later click', async () => {
    let calls = 0
    const picker = new DirectoryPicker(() => ({ async postMessage() { if (++calls === 1) throw Error('synthetic rejection'); return { status: 'selected', path: '/tmp/retry' } } }))
    assert.deepEqual(await picker.pick(), { status: 'error' })
    assert.deepEqual(await picker.pick(), { status: 'selected', path: '/tmp/retry' })
})
test('production settings updates only the unsaved field, then explicit Save uses existing API', async () => {
    const s = state(); let saves = []
    await choose(s, pick({ status: 'selected', path: '/tmp/合成 文件夹/🌸' }))
    assert.equal(s.folder.val, '/tmp/合成 文件夹/🌸')
    assert.equal(s.savedFolder.val, '/tmp/old')
    assert.equal(s.folderChoosing.val, false)
    assert.equal(s.folderError.val, false)
    assert.match(s.folderMessage.val, /保存/)
    assert.equal(saves.length, 0)
    await save(s, async fields => saves.push(fields))
    assert.deepEqual(saves, [[['download_folder', '/tmp/合成 文件夹/🌸']]])
    assert.equal(s.savedFolder.val, s.folder.val)
})
test('production cancellation preserves path, saved value and existing feedback', async () => {
    const s = state(); const before = structuredClone(s)
    await choose(s, pick({ status: 'cancelled' }))
    assert.deepEqual(s, before)
})
test('production settings serializes clicks and blocks saving during selection', async () => {
    const s = state(); const waiting = deferred(); let calls = 0; let saves = 0
    const picker = new DirectoryPicker(() => ({ postMessage() { calls++; return waiting.promise } }))
    const pending = choose(s, picker)
    assert.equal(s.folderChoosing.val, true)
    await choose(s, picker)
    await save(s, async () => saves++)
    assert.equal(calls, 1); assert.equal(saves, 0)
    waiting.resolve({ status: 'selected', path: '/tmp/new' }); await pending
    assert.equal(s.folderChoosing.val, false)
})
test('production ignores replies after leaving Settings or changing the field', async () => {
    for (const mode of ['navigate', 'edit']) {
        const s = state(); const waiting = deferred(); let route = 'setting'
        const pending = choose(s, new DirectoryPicker(() => ({ postMessage: () => waiting.promise })), () => route)
        if (mode === 'navigate') route = 'task'; else s.folder.val = '/tmp/manual'
        waiting.resolve({ status: 'selected', path: '/tmp/stale' }); await pending
        assert.equal(s.folder.val, mode === 'edit' ? '/tmp/manual' : '/tmp/old')
        assert.equal(s.savedFolder.val, '/tmp/old'); assert.equal(s.folderMessage.val, '原提示'); assert.equal(s.folderChoosing.val, false)
    }
})
test('production save failure keeps the pending selection and saved path', async () => {
    const s = state()
    await choose(s, pick({ status: 'selected', path: '/tmp/new' }))
    await save(s, async () => { throw Error('合成保存失败') })
    assert.equal(s.folder.val, '/tmp/new'); assert.equal(s.savedFolder.val, '/tmp/old')
    assert.equal(s.folderError.val, true); assert.equal(s.folderMessage.val, '合成保存失败'); assert.equal(s.folderBusy.val, false)
})
test('manual entry still saves and empty validation still prevents API calls', async () => {
    const s = state(); let calls = []
    s.folder.val = ' C:\\Synthetic Folder\\导出 '
    await save(s, async fields => calls.push(fields))
    assert.deepEqual(calls, [[['download_folder', 'C:\\Synthetic Folder\\导出']]])
    s.folder.val = ' '
    await save(s, async fields => calls.push(fields))
    assert.equal(calls.length, 1); assert.equal(s.folderError.val, true)
})
test('production loading and saving prevent selection; native error has recoverable feedback', async () => {
    for (const key of ['folderBusy', 'folderLoading']) {
        const s = state(); s[key].val = true
        await choose(s, { async pick() { assert.fail('must not open picker') } })
        assert.equal(s.folderChoosing.val, false)
    }
    for (const status of ['error', 'unavailable', 'busy']) {
        const s = state(); await choose(s, pick({ status }))
        assert.equal(s.folder.val, '/tmp/old'); assert.equal(s.savedFolder.val, '/tmp/old')
        assert.equal(s.folderChoosing.val, false); assert.notEqual(s.folderMessage.val, '原提示')
    }
})
