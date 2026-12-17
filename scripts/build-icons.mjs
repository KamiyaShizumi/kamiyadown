import { chromium } from '../source/client/node_modules/playwright/index.mjs'
import { readFile, writeFile, mkdir } from 'node:fs/promises'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const root = resolve(fileURLToPath(new URL('..', import.meta.url)))
const svg = await readFile(resolve(root, 'source/branding/app-icon.svg'), 'utf8')
const output = resolve(root, '.validation/icon')
const publicDir = resolve(root, 'source/client/public')
await mkdir(resolve(output, 'png'), { recursive: true })
const browser = await chromium.launch({ channel: 'chrome', headless: true })
try {
    const page = await browser.newPage({ viewport: { width: 1120, height: 800 }, deviceScaleFactor: 1 })
    const sizes = [16, 20, 24, 32, 40, 48, 64, 128, 256, 512, 1024]
    const images = new Map()
    for (const size of sizes) {
        const raster = await page.evaluate(async ({ svg, size }) => {
            const image = new Image()
            image.src = 'data:image/svg+xml;charset=utf-8,' + encodeURIComponent(svg)
            await image.decode()
            const canvas = document.createElement('canvas')
            canvas.width = canvas.height = size
            const context = canvas.getContext('2d')
            context.drawImage(image, 0, 0, size, size)
            return { png: canvas.toDataURL('image/png').split(',')[1], rgba: size <= 128 ? [...context.getImageData(0, 0, size, size).data] : [] }
        }, { svg, size })
        const png = Buffer.from(raster.png, 'base64')
        images.set(size, { ...raster, png })
        await writeFile(resolve(output, `png/icon-${size}.png`), png)
    }
    // Small frames use 32-bit DIB with an AND mask; the 256px frame uses PNG.
    const frames = sizes.filter(size => size <= 256).map(size => {
        if (size === 256) return { size, body: images.get(size).png }
        const rgba = images.get(size).rgba
        const maskStride = Math.ceil(size / 32) * 4
        const body = Buffer.alloc(40 + size * size * 4 + maskStride * size)
        body.writeUInt32LE(40, 0)
        body.writeInt32LE(size, 4)
        body.writeInt32LE(size * 2, 8)
        body.writeUInt16LE(1, 12)
        body.writeUInt16LE(32, 14)
        body.writeUInt32LE(size * size * 4, 20)
        for (let y = 0; y < size; y++) for (let x = 0; x < size; x++) {
            const source = ((size - y - 1) * size + x) * 4
            const target = 40 + (y * size + x) * 4
            body[target] = rgba[source + 2]
            body[target + 1] = rgba[source + 1]
            body[target + 2] = rgba[source]
            body[target + 3] = rgba[source + 3]
            if (!rgba[source + 3]) body[40 + size * size * 4 + y * maskStride + (x >> 3)] |= 0x80 >> (x % 8)
        }
        return { size, body }
    })
    const header = Buffer.alloc(6 + frames.length * 16)
    header.writeUInt16LE(1, 2)
    header.writeUInt16LE(frames.length, 4)
    let offset = header.length
    frames.forEach(({ size, body }, index) => {
        const start = 6 + index * 16
        header[start] = header[start + 1] = size === 256 ? 0 : size
        header.writeUInt16LE(1, start + 4)
        header.writeUInt16LE(32, start + 6)
        header.writeUInt32LE(body.length, start + 8)
        header.writeUInt32LE(offset, start + 12)
        offset += body.length
    })
    await writeFile(resolve(publicDir, 'favicon.ico'), Buffer.concat([header, ...frames.map(frame => frame.body)]))
    await writeFile(resolve(publicDir, 'favicon.svg'), svg)
    await writeFile(resolve(publicDir, 'favicon-32x32.png'), images.get(32).png)
    await writeFile(resolve(publicDir, 'app-icon-512.png'), images.get(512).png)
    await writeFile(resolve(root, 'source/branding/app-icon.png'), images.get(1024).png)
    const small = [16, 20, 24, 32, 40, 48, 64, 128]
    const cells = small.map(size => `<div class="sample"><div class="image"><img width="${size}" height="${size}" src="data:image/png;base64,${images.get(size).png.toString('base64')}"></div><span>${size} px</span></div>`).join('')
    await page.setContent(`<html lang="zh-CN"><meta charset="utf-8"><style>
        *{box-sizing:border-box}body{margin:0;background:#f3f4f7;color:#25253a;font-family:'Noto Sans SC','Microsoft YaHei UI',sans-serif}
        .heading{display:flex;align-items:center;gap:40px;padding:28px 60px}.heading img{width:224px;height:224px}h1{font-size:36px;margin:0 0 14px}p{font-size:19px;margin:8px 0;color:#666677}
        .row{display:grid;grid-template-columns:repeat(8,1fr);padding:18px 36px;gap:12px}.light{background:#fff}.dark{background:#181a24;color:#f2f2f7}.sample{text-align:center}.image{height:142px;display:grid;place-items:center}.sample span{font-size:14px}
        </style><div class="heading"><img src="data:image/png;base64,${images.get(512).png.toString('base64')}"><div><h1>kamiyadown</h1><p>播放与保存，融入同一个图形。</p><p>梅紫实色，透明外角，多尺寸图标。</p></div></div><div class="row light">${cells}</div><div class="row dark">${cells}</div></html>`)
    await page.screenshot({ path: resolve(output, 'preview.png'), fullPage: true })
    console.log('Exported SVG, PNG and ICO with sizes:', frames.map(frame => frame.size).join(', '))
} finally { await browser.close() }
