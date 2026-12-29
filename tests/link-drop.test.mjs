import { readFile } from 'node:fs/promises'
import { stripTypeScriptTypes } from 'node:module'
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { sourceText } from './source-loader.mjs'
const base = new URL('../source/client/src/', import.meta.url)
const ts = sourceText
const moduleURL = text => 'data:text/javascript;base64,' + Buffer.from(text).toString('base64')
const drop = await import(moduleURL(await ts('desktopLinkDrop.ts')))
const { desktopDestinations, nativeNavigationIPC: probeNavigation } = await import(moduleURL(await ts('desktopNavigation.ts')))
const flush = () => new Promise(resolve => setImmediate(resolve))
function deferred() { let resolve; const promise = new Promise(r => { resolve = r }); return { resolve, promise } }
function transfer(text, uri = '', extra = {}) {
    return { types: uri ? ['text/uri-list', 'text/plain'] : ['text/plain'], items: [], files: { length: 0 },
        reads: [], dropEffect: '', getData(type) { this.reads.push(type); assert.notEqual(type, 'text/html'); return type === 'text/uri-list' ? uri : text }, ...extra }
}
function event(data, trusted = true) {
    return { dataTransfer: data, isTrusted: trusted, prevented: false, stopped: false,
        preventDefault() { this.prevented = true }, stopPropagation() { this.stopped = true } }
}

test('single URL or plain text is preserved exactly after trimming; URI comments are metadata', () => {
    for (const text of ['https://sample.invalid/video?a=1#part', 'http://sample.invalid/video', 'HTTPS://sample.invalid/合成🌸']) {
        assert.equal(drop.droppedLink(transfer('  ' + text + '\n')), text)
        assert.equal(drop.droppedLink(transfer('unrelated label', '# label\r\n' + text + '\r\n')), text)
    }
})
test('files and mixed file/text drops are rejected before reading any payload', () => {
    for (const extra of [{ types: ['Files', 'text/plain'] }, { files: { length: 1 } }, { items: [{ kind: 'file' }] }, { types: ['public.file-url', 'text/plain'] }]) {
        const data = transfer('https://sample.invalid/video', '', extra)
        assert.equal(drop.droppedLink(data), null); assert.deepEqual(data.reads, [])
    }
})
test('abnormal protocols, credentials, controls, multiple links and oversized payloads are rejected', () => {
    for (const text of ['file:///synthetic/file', 'javascript:alert(1)', 'data:text/plain,fixture', 'blob:https://sample.invalid/id', 'ftp://sample.invalid/v', 'mailto:fixture@sample.invalid', '//sample.invalid/v', 'https:/sample.invalid/v', 'https://', 'https://u:p@sample.invalid/v', 'https://sample.invalid/a b', 'https://sample.invalid/a\0b', 'https://sample.invalid/a\\b', 'https://a.invalid/\nhttps://b.invalid/', 'https://sample.invalid/' + 'a'.repeat(8192)]) {
        assert.equal(drop.droppedLink(transfer(text)), null, text.slice(0, 40))
    }
    assert.equal(drop.droppedLink(transfer('https://fallback.invalid/', 'https://a.invalid/\r\nhttps://b.invalid/')), null)
    assert.equal(drop.droppedLink(transfer('https://fallback.invalid/', '# comments only')), null)
})
test('HTML-only or inaccessible transfer data is rejected without reading HTML', () => {
    const html = transfer('https://sample.invalid/', '', { types: ['text/html'] })
    assert.equal(drop.droppedLink(html), null); assert.deepEqual(html.reads, [])
    assert.equal(drop.droppedLink(null), null)
    assert.equal(drop.droppedLink({ get types() { throw Error('synthetic inaccessible') } }), null)
    assert.equal(drop.droppedLink(transfer('', '', { getData() { throw Error('synthetic expired drop') } })), null)
})

let instance = 0
// Mount the production InputBox using in-memory Van/DOM boundaries. Drop callbacks
// and route-focus implementation are real; parse/network dependencies fail if used.
async function inputEntry(native = true) {
    const doc = { activeElement: null }; let input
    const window = new EventTarget()
    globalThis.window = window; globalThis.location = { hash: '#/work' }; globalThis.document = doc
    globalThis.requestAnimationFrame = callback => { queueMicrotask(() => callback(0)); return 1 }
    const tag = name => (...args) => {
        const props = args[0] && typeof args[0] === 'object' && !args[0].tag ? args.shift() : {}
        return { tag: name, props, children: args, visible: true,
            getClientRects() { return this.visible ? [{}] : [] },
            matches() { return !!this.props.disabled?.val },
            focus() { doc.activeElement = this } }
    }
    const van = { tags: new Proxy({}, { get: (_, name) => tag(name) }), state: val => ({ val }) }
    globalThis.__r4Van = van
    const routerText = (await ts('router.ts')).replace(/^import .*$/gm, '')
    const router = await import(moduleURL('const van = globalThis.__r4Van; const animate = async () => {}; const stopMotion = () => {};\n' + routerText + '\n// router ' + ++instance))
    const route = { btnLoading: { val: false }, initLoading: { val: false }, urlValue: { val: '' }, urlError: { val: '原有提示' }, urlInvalid: { val: true }, urlInvalidClass: { val: 'is-invalid' }, videoInfoCardMode: { val: 'video' }, selectedPages: { val: ['synthetic-selection'] } }
    const messages = [], focuses = [], confirmations = []; let answer = async () => true; let parseCalls = 0
    const forbidden = () => { parseCalls++; assert.fail('drop must not parse, fetch or download') }
    const host = native === 'windows' ? { kamiyadownDesktopBridge: { platform: 'windows', version: 1, request: async () => ({ status: 'ready' }) } }
        : native ? { webkit: { messageHandlers: { desktopNavigation: { postMessage: async () => ({ status: 'ready' }) } } } } : {}
    globalThis.__r4Deps = { van, Icon: () => '', checkURL: forbidden, handleB23: forbidden, handleSeasonsArchivesList: forbidden, start: forbidden,
        nativeNavigationIPC: () => probeNavigation(host), desktopDestinations, desktopLinkDropHandlers: drop.desktopLinkDropHandlers,
        nowHash: router.nowHash, navigateAndFocus: (...args) => { focuses.push(args); return router.navigateAndFocus(...args) },
        confirmAction: (...args) => { confirmations.push(args); return answer() }, notify: text => messages.push(text) }
    const inputText = (await ts('work/view/inputBox.ts')).replace(/^import .*$/gm, '')
    const deps = Object.keys(globalThis.__r4Deps).join(',')
    const { default: InputBox } = await import(moduleURL('const {' + deps + '} = globalThis.__r4Deps;\n' + inputText + '\n// input ' + instance))
    const tree = InputBox(route)
    function find(node) { if (node?.props?.id === 'video-url') return node; for (const child of node?.children || []) { const found = find(child); if (found) return found } }
    input = find(tree); assert.ok(input)
    doc.getElementById = id => id === 'video-url' ? input : null
    doc.querySelector = selector => selector === '#video-url' ? input : null
    return { input, route, doc, messages, focuses, confirmations, parses: () => parseCalls, answer: fn => { answer = fn },
        drop: (data, trusted = true) => input.props.ondrop(event(data, trusted)), hash: value => { location.hash = '#/' + value } }
}
test('actual input drop fills an empty draft and uses the production route focus; no parse', async () => {
    const app = await inputEntry(); const data = transfer('https://sample.invalid/合成')
    const e = event(data); await app.input.props.ondrop(e)
    assert.equal(e.prevented, true); assert.equal(e.stopped, true); assert.equal(data.dropEffect, 'copy')
    assert.equal(app.route.urlValue.val, 'https://sample.invalid/合成'); assert.equal(app.route.urlError.val, ''); assert.equal(app.route.urlInvalid.val, false)
    assert.equal(app.doc.activeElement, app.input); assert.deepEqual(app.focuses, [['work', '#video-url']])
    assert.equal(app.confirmations.length, 0); assert.equal(app.parses(), 0)
    assert.equal(app.route.videoInfoCardMode.val, 'video'); assert.deepEqual(app.route.selectedPages.val, ['synthetic-selection'])
})
test('actual draft is untouched until explicit replace confirmation', async () => {
    const app = await inputEntry(); app.route.urlValue.val = '原有合成草稿'
    const wait = deferred(); app.answer(() => wait.promise)
    const pending = app.drop(transfer('', 'https://sample.invalid/new'))
    await flush(); assert.equal(app.route.urlValue.val, '原有合成草稿'); assert.equal(app.confirmations.length, 1)
    assert.deepEqual(app.confirmations[0], ['替换视频链接？', '输入框已有内容，是否替换为拖入的链接？', '替换链接'])
    wait.resolve(true); await pending
    assert.equal(app.route.urlValue.val, 'https://sample.invalid/new'); assert.equal(app.parses(), 0)
})
test('cancel preserves value, errors, parsed result and selection without moving focus', async () => {
    for (const draft of ['原草稿', '  \n']) {
        const app = await inputEntry(); app.route.urlValue.val = draft; app.answer(async () => false)
        const before = structuredClone(app.route)
        await app.drop(transfer('https://sample.invalid/new'))
        assert.deepEqual(app.route, before); assert.equal(app.focuses.length, 0); assert.deepEqual(app.messages, [])
        assert.equal(app.confirmations.length, 1)
    }
})
test('repeat drops share one confirmation and changed or hidden drafts cannot be overwritten', async () => {
    for (const mode of ['edited', 'navigated', 'busy']) {
        const app = await inputEntry(); app.route.urlValue.val = '原草稿'
        const wait = deferred(); app.answer(() => wait.promise)
        const pending = app.drop(transfer('https://sample.invalid/first')); await flush()
        await app.drop(transfer('https://sample.invalid/second')); assert.equal(app.confirmations.length, 1)
        if (mode === 'edited') app.input.props.oninput({ target: { value: '用户后续编辑' } })
        if (mode === 'navigated') app.hash('setting')
        if (mode === 'busy') app.route.btnLoading.val = true
        const before = structuredClone(app.route)
        wait.resolve(true); await pending
        assert.deepEqual(app.route, before); assert.equal(app.focuses.length, 0); assert.equal(app.parses(), 0)
    }
})
test('actual input rejects files, invalid URLs and synthetic events; no draft mutation', async () => {
    const app = await inputEntry(); app.route.urlValue.val = '原草稿'; const before = structuredClone(app.route)
    const file = transfer('https://sample.invalid/', '', { types: ['Files','text/plain'] })
    await app.drop(file); assert.deepEqual(file.reads, []); assert.equal(file.dropEffect, 'none')
    await app.drop(transfer('javascript:alert(1)'))
    const synthetic = transfer('https://sample.invalid/synthetic'); await app.drop(synthetic, false); assert.deepEqual(synthetic.reads, [])
    assert.deepEqual(app.route, before); assert.equal(app.confirmations.length, 0); assert.equal(app.parses(), 0)
})
test('actual dragover shows copy only for permitted active text and never reads payload', async () => {
    const app = await inputEntry(); const valid = transfer('https://sample.invalid/')
    const e = event(valid); app.input.props.ondragover(e)
    assert.equal(e.prevented, true); assert.equal(valid.dropEffect, 'copy'); assert.deepEqual(valid.reads, [])
    app.route.btnLoading.val = true; app.input.props.ondragover(e); assert.equal(valid.dropEffect, 'none')
    app.route.btnLoading.val = false; app.input.visible = false; app.input.props.ondragover(e); assert.equal(valid.dropEffect, 'none')
    app.input.visible = true; const file = transfer('', '', { items: [{ kind: 'file' }] }); app.input.props.ondragover(event(file)); assert.equal(file.dropEffect, 'none')
})
test('same link preserves existing feedback; failed confirmation recovers for the next drag', async () => {
    const app = await inputEntry(); app.route.urlValue.val = 'https://sample.invalid/same'; const before = structuredClone(app.route)
    await app.drop(transfer('https://sample.invalid/same')); assert.deepEqual(app.route, before); assert.equal(app.confirmations.length, 0)
    app.answer(async () => { throw Error('synthetic modal failure') })
    await app.drop(transfer('https://sample.invalid/other')); assert.deepEqual(app.route, before)
    app.answer(async () => true); await app.drop(transfer('https://sample.invalid/retry'))
    assert.equal(app.route.urlValue.val, 'https://sample.invalid/retry'); assert.equal(app.parses(), 0)
})
test('ordinary browser entry retains its original placeholder and has no drop handlers', async () => {
    const app = await inputEntry(false)
    assert.equal(app.input.props.ondrop, undefined); assert.equal(app.input.props.ondragover, undefined)
    assert.equal(app.input.props.placeholder, '粘贴视频链接、分享文本，或输入 BV / EP / SS 号')
    app.input.props.oninput({ target: { value: '手动合成输入' } }); assert.equal(app.route.urlValue.val, '手动合成输入')
})
test('Windows and macOS native entry install the same drop behavior and draft confirmation', async () => {
    for (const platform of [true, 'windows']) {
        const app = await inputEntry(platform); app.route.urlValue.val = '合成草稿'; app.answer(async () => false)
        await app.drop(transfer('https://sample.invalid/parity'))
        assert.equal(app.route.urlValue.val, '合成草稿'); assert.equal(app.confirmations.length, 1)
        app.answer(async () => true); await app.drop(transfer('https://sample.invalid/parity'))
        assert.equal(app.route.urlValue.val, 'https://sample.invalid/parity'); assert.equal(app.parses(), 0)
        assert.equal(app.input.props.placeholder, '粘贴或拖入视频链接，或输入 BV / EP / SS 号')
    }
})
