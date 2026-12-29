// SPDX-License-Identifier: AGPL-3.0-only
(() => {
    if (window.top !== window || location.origin !== @@ORIGIN@@) return;
    const nonce = @@NONCE@@;
    let counter = 0;
    let closed = false;
    const newDocumentId = () => Array.from(crypto.getRandomValues(new Uint32Array(4)), n => n.toString(16).padStart(8, '0')).join('');
    let documentId = newDocumentId();
    Object.defineProperty(window, 'kamiyadownAppearance', { value: @@APPEARANCE@@, writable: false, configurable: false });
    const pending = new Map();
    window.chrome.webview.addEventListener('message', event => {
        const message = event.data;
        if (!message || message.nonce !== nonce || typeof message.id !== 'string') return;
        const request = pending.get(message.id);
        if (!request) return;
        pending.delete(message.id);
        request.resolve(message.result);
    });
    window.addEventListener('pagehide', () => {
        closed = true;
        for (const request of pending.values()) request.reject(new Error('Document closed'));
        pending.clear();
    });
    window.addEventListener('pageshow', event => {
        if (event.persisted) { closed = false; counter = 0; documentId = newDocumentId(); }
    });
    Object.defineProperty(window, 'kamiyadownDesktopBridge', { value: Object.freeze({
        platform: 'windows', version: 1,
        request(channel, body) {
            if (closed) return Promise.reject(new Error('Document closed'));
            const standard = ['desktopNavigation', 'directoryPicker'].includes(channel) && body && Object.keys(body).length === 1 && body.action === (channel === 'directoryPicker' ? 'chooseDirectory' : 'ready');
            const appearance = channel === 'appearance' && body && Object.keys(body).length === 2 && body.action === 'set' && ['system', 'light', 'dark'].includes(body.value);
            if (!standard && !appearance) return Promise.reject(new Error('Unavailable request'));
            if (pending.size >= 2) return Promise.resolve({ status: 'busy' });
            const id = documentId + '-' + String(++counter);
            return new Promise((resolve, reject) => {
                pending.set(id, { resolve, reject });
                try { window.chrome.webview.postMessage({ id, channel, body, nonce }); }
                catch (error) { pending.delete(id); reject(error); }
            });
        },
    }), writable: false, configurable: false });
})();
