import { readFile } from 'node:fs/promises'
import { stripTypeScriptTypes } from 'node:module'
const base = new URL('../source/client/src/', import.meta.url)
export const moduleURL = code => 'data:text/javascript;base64,' + Buffer.from(code).toString('base64')
let transport
export async function sourceText(name) {
    let code = stripTypeScriptTypes(await readFile(new URL(name, base), 'utf8'), { mode: 'transform' })
    if (code.includes("from './desktopTransport'")) {
        transport ??= moduleURL(await sourceText('desktopTransport.ts'))
        code = code.replace("from './desktopTransport'", 'from ' + JSON.stringify(transport))
    }
    return code
}
