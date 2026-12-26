// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

import { defineConfig } from 'vite'

export default defineConfig({
    clearScreen: false,
    server: {
        proxy: {
            '/api': 'http://127.0.0.1:8098'
        },
        host: '127.0.0.1'
    },
    build: {
        outDir: '../server/static',
        emptyOutDir: true,
    },
    css: {
        preprocessorOptions: {
            scss: {

            }
        }
    }
})