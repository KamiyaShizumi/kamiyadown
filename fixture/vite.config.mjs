import { fileURLToPath } from 'node:url'
export default {
    root: fileURLToPath(new URL('../source/client', import.meta.url)),
    publicDir: false,
    build: {
        outDir: fileURLToPath(new URL('../artifacts/gui-fixture', import.meta.url)),
        emptyOutDir: false,
        lib: { entry: fileURLToPath(new URL('./main.ts', import.meta.url)), name: 'KamiyaDownAcceptance', formats: ['iife'], fileName: () => 'fixture.js', cssFileName: 'fixture' },
    },
}
