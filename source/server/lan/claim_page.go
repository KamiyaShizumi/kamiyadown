package lan

const claimPageHTML = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>局域网文件领取 - kamiyadown</title>
<style>
  :root { color-scheme: light dark; --bg: #f3f4f7; --card: #ffffff; --ink: #25253a; --muted: #666677; --line: #dcdce5; --accent: #844b73; --on-accent: #ffffff; --ok: #2e7262; --ok-bg: #e7f1ec; --err: #b33147; --err-bg: #faebed; }
  @media (prefers-color-scheme: dark) {
    :root { --bg: #181a24; --card: #222532; --ink: #f2f2f7; --muted: #b3b5c8; --line: #3d4052; --accent: #dba5c6; --on-accent: #261e2a; --ok: #92d3bb; --ok-bg: #283e39; --err: #ffacb8; --err-bg: #492f3b; }
  }
  * { box-sizing: border-box; }
  body { margin: 0; padding: 24px 16px; background: var(--bg); color: var(--ink); font: 400 16px/1.6 system-ui, -apple-system, 'Microsoft YaHei UI', sans-serif; }
  .wrap { max-width: 640px; margin: 24px auto; background: var(--card); border: 1px solid var(--line); border-radius: 18px; padding: 28px; display: grid; gap: 18px; }
  h1 { margin: 0; font-size: 1.5rem; }
  .sub { margin: 0; color: var(--muted); font-size: .9rem; }
  .row { display: flex; gap: 10px; flex-wrap: wrap; }
  input { flex: 1; min-width: 180px; min-height: 44px; padding: 10px 14px; border: 1px solid var(--line); border-radius: 10px; background: var(--bg); color: var(--ink); font: inherit; text-transform: uppercase; letter-spacing: .06em; }
  button, a.btn { display: inline-flex; align-items: center; justify-content: center; min-height: 44px; padding: 10px 18px; border-radius: 10px; border: 1px solid var(--line); background: var(--card); color: var(--ink); font: 600 .95rem/1.3 inherit; cursor: pointer; text-decoration: none; }
  button.primary, a.btn.primary { background: var(--accent); border-color: var(--accent); color: var(--on-accent); }
  button:disabled { opacity: .55; cursor: default; }
  .box { padding: 14px 16px; border-radius: 12px; border: 1px solid var(--line); display: grid; gap: 8px; }
  .meta { font-size: .875rem; color: var(--muted); margin: 0; }
  .badge { display: inline-block; padding: 2px 9px; border-radius: 999px; font-size: .78rem; font-weight: 700; border: 1px solid var(--line); width: fit-content; }
  .alert { padding: 12px 14px; border-radius: 10px; font-size: .9rem; }
  .alert.err { background: var(--err-bg); color: var(--err); }
  .alert.ok { background: var(--ok-bg); color: var(--ok); }
  .presence-card { padding: 14px 16px; border-radius: 12px; border: 1px solid var(--line); display: grid; gap: 10px; background: color-mix(in srgb, var(--bg) 55%, var(--card)); }
  .presence-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; flex-wrap: wrap; }
  .presence-status { font-size: .82rem; font-weight: 600; color: var(--muted); }
  .presence-status.is-online { color: var(--ok); }
  .presence-row { display: flex; gap: 10px; align-items: center; flex-wrap: wrap; }
  .presence-row input[type="text"] { text-transform: none; letter-spacing: normal; min-height: 40px; padding: 8px 12px; }
  .presence-toggle { display: inline-flex; align-items: center; gap: 8px; font-size: .9rem; cursor: pointer; user-select: none; }
  .presence-toggle input[type="checkbox"] { width: 18px; height: 18px; min-width: 18px; min-height: 18px; margin: 0; accent-color: var(--accent); }
  .presence-note { margin: 0; font-size: .78rem; color: var(--muted); }
  [hidden] { display: none !important; }
</style>
</head>
<body>
<main class="wrap">
  <div>
    <h1>kamiyadown 跨设备领取</h1>
    <p class="sub">用于从另一台设备凭领取码或二维码领取任务；若要直接发起下载，请<a href="/" style="color:var(--accent);font-weight:600;text-decoration:none">打开完整工作台</a>。</p>
  </div>
  <section class="presence-card" aria-label="本页在线状态">
    <div class="presence-head">
      <strong style="font-size:.95rem">接收页在线状态</strong>
      <span id="presence-status" class="presence-status">正在连接…</span>
    </div>
    <div class="presence-row">
      <input id="presence-label" type="text" maxlength="32" placeholder="设备备注名（如 iPhone 浏览器）" aria-label="设备备注名">
      <label class="presence-toggle" for="presence-willing">
        <input id="presence-willing" type="checkbox" checked>
        <span>愿意接收（向主机显示在线）</span>
      </label>
    </div>
    <p class="presence-note">仅表示本页在线可达，不代表已配对、已授权或自动保存；每次文件传输仍需您手动点击「确认领取并下载」。</p>
  </section>
  <div id="handoff-banner" class="alert ok" role="status" hidden></div>
  <form id="lookup-form" class="row">
    <input id="code-input" type="text" placeholder="输入领取码（例如 ABCD-EFGH-JKLM-NPQR）" autocomplete="off" spellcheck="false" aria-label="领取码">
    <button type="submit">查询</button>
  </form>
  <div id="error-box" class="alert err" role="alert" hidden></div>
  <section id="info-card" class="box" hidden>
    <span id="mode-badge" class="badge"></span>
    <strong id="file-title"></strong>
    <p id="file-meta" class="meta"></p>
    <p id="status-reason" class="meta"></p>
    <p id="recovery-hint" class="meta" hidden></p>
    <div class="row">
      <button id="confirm-btn" type="button" class="primary">确认领取并下载</button>
      <button id="refresh-btn" type="button">刷新状态</button>
    </div>
  </section>
  <div id="transfer-box" class="alert ok" role="status" hidden></div>
</main>
<script>
(() => {
  const params = new URLSearchParams(location.search);
  const input = document.getElementById('code-input');
  const errBox = document.getElementById('error-box');
  const infoCard = document.getElementById('info-card');
  const modeBadge = document.getElementById('mode-badge');
  const fileTitle = document.getElementById('file-title');
  const fileMeta = document.getElementById('file-meta');
  const statusReason = document.getElementById('status-reason');
  const recoveryHint = document.getElementById('recovery-hint');
  const confirmBtn = document.getElementById('confirm-btn');
  const refreshBtn = document.getElementById('refresh-btn');
  const transferBox = document.getElementById('transfer-box');
  const presenceLabel = document.getElementById('presence-label');
  const presenceWilling = document.getElementById('presence-willing');
  const presenceStatus = document.getElementById('presence-status');
  const handoffBanner = document.getElementById('handoff-banner');
  let currentCode = '';
  let pollTimer = null;
  let pollFailures = 0;
  let presenceES = null;
  let presenceTimer = null;
  let presenceFails = 0;

  const SID_KEY = 'kamiyadown_lan_sid';
  function getSessionId() {
    let sid = '';
    try { sid = sessionStorage.getItem(SID_KEY) || ''; } catch {}
    if (!sid || sid.length < 16) {
      const bytes = new Uint8Array(12);
      if (window.crypto && crypto.getRandomValues) crypto.getRandomValues(bytes);
      else for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
      sid = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('');
      try { sessionStorage.setItem(SID_KEY, sid); } catch {}
    }
    return sid;
  }
  function inferDevice() {
    const ua = navigator.userAgent || '';
    const touchPoints = navigator.maxTouchPoints || 0;
    const coarse = typeof window.matchMedia === 'function' && window.matchMedia('(pointer: coarse)').matches;
    const minDim = Math.min(window.innerWidth || 0, window.innerHeight || 0);
    // Prefer viewport & touch capabilities over UA alone (iPadOS Safari reports Macintosh UA).
    if (/iPad/i.test(ua) || (/Macintosh/i.test(ua) && touchPoints > 1)) return { label: 'iPad 浏览器', deviceType: 'tablet' };
    if (/iPhone/i.test(ua)) return { label: 'iPhone 浏览器', deviceType: 'mobile' };
    if (/Android/i.test(ua)) return { label: (minDim >= 600 || !/Mobile/i.test(ua)) ? 'Android 平板' : 'Android 手机', deviceType: (minDim >= 600 || !/Mobile/i.test(ua)) ? 'tablet' : 'mobile' };
    if (coarse || touchPoints > 0) {
      if (minDim >= 600) return { label: '平板触控浏览器', deviceType: 'tablet' };
      return { label: '手机触控浏览器', deviceType: 'mobile' };
    }
    if (/Windows/i.test(ua)) return { label: 'Windows 浏览器', deviceType: 'desktop' };
    if (/Macintosh|Mac OS X/i.test(ua)) return { label: 'macOS 浏览器', deviceType: 'desktop' };
    if (/Linux/i.test(ua)) return { label: 'Linux 浏览器', deviceType: 'desktop' };
    return { label: '浏览器设备', deviceType: 'browser' };
  }
  const sessionId = getSessionId();
  const inferred = inferDevice();
  presenceLabel.value = inferred.label;

  function setPresenceUI(text, online) {
    presenceStatus.textContent = text;
    presenceStatus.className = online ? 'presence-status is-online' : 'presence-status';
  }
  function closePresenceStream() {
    if (presenceES) { try { presenceES.close(); } catch {} presenceES = null; }
  }
  function stopHeartbeat() {
    if (presenceTimer) { clearTimeout(presenceTimer); presenceTimer = null; }
  }
  function handleHandoffOffer(offer) {
    if (!offer || !offer.code) return;
    handoffBanner.textContent = '主机已向本页发送单次领取提示，请核对文件信息后手动确认下载。';
    handoffBanner.hidden = false;
    input.value = offer.code;
    loadInfo(offer.code);
  }
  function scheduleHeartbeat() {
    stopHeartbeat();
    if (!presenceWilling.checked || document.hidden) return;
    const delay = Math.min(36000, 12000 * (1 + presenceFails));
    presenceTimer = setTimeout(sendHeartbeat, delay);
  }
  async function sendHeartbeat() {
    if (!presenceWilling.checked || document.hidden) return;
    try {
      const res = await fetch('/claim/api/presence/heartbeat', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sessionId, willing: true }),
      });
      const json = await res.json();
      if (!json.success) {
        presenceFails = 0;
        await announcePresence();
        return;
      }
      presenceFails = 0;
      setPresenceUI('在线（等待主机交接或手动输入）', true);
      if (json.data && json.data.handoff) handleHandoffOffer(json.data.handoff);
    } catch {
      presenceFails = Math.min(2, presenceFails + 1);
      setPresenceUI('连接波动，稍后自动重连', false);
    }
    scheduleHeartbeat();
  }
  function connectPresenceSSE() {
    closePresenceStream();
    if (!presenceWilling.checked || typeof EventSource === 'undefined') return;
    try {
      const es = new EventSource('/claim/api/presence/events?sessionId=' + encodeURIComponent(sessionId));
      presenceES = es;
      es.addEventListener('handoff', ev => {
        try { handleHandoffOffer(JSON.parse(ev.data)); } catch {}
      });
      es.onerror = () => {
        if (presenceES !== es) return;
        closePresenceStream();
      };
    } catch {}
  }
  async function announcePresence() {
    const willing = Boolean(presenceWilling.checked);
    const label = (presenceLabel.value || '').trim() || inferred.label;
    closePresenceStream();
    stopHeartbeat();
    try {
      const res = await fetch('/claim/api/presence/announce', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sessionId, label, deviceType: inferred.deviceType, willing }),
      });
      const json = await res.json();
      if (!json.success) {
        setPresenceUI(json.message || '在线状态登记失败（仍可手动输入领取码）', false);
        return;
      }
      presenceFails = 0;
      if (willing) {
        setPresenceUI('在线（等待主机交接或手动输入）', true);
        connectPresenceSSE();
        scheduleHeartbeat();
      } else {
        setPresenceUI('已暂停向主机显示在线，仍可手动输入领取码', false);
      }
    } catch {
      setPresenceUI('暂无法联系主机（仍可手动输入领取码）', false);
    }
  }
  function leavePresence() {
    closePresenceStream();
    stopHeartbeat();
    const url = '/claim/api/presence/leave?sessionId=' + encodeURIComponent(sessionId);
    try {
      if (navigator.sendBeacon && navigator.sendBeacon(url)) return;
    } catch {}
    try { fetch(url, { method: 'POST', keepalive: true }); } catch {}
  }

  presenceWilling.addEventListener('change', () => announcePresence());
  presenceLabel.addEventListener('change', () => announcePresence());
  window.addEventListener('pagehide', leavePresence);
  window.addEventListener('beforeunload', leavePresence);

  function showErr(msg) {
    errBox.textContent = msg;
    errBox.hidden = !msg;
  }

  function formatSize(n) {
    if (!n || n <= 0) return '未知大小';
    if (n < 1024) return n + ' B';
    if (n < 1048576) return (n / 1024).toFixed(1).replace(/\.0$/, '') + ' KiB';
    if (n < 1073741824) return (n / 1048576).toFixed(1).replace(/\.0$/, '') + ' MiB';
    return (n / 1073741824).toFixed(2).replace(/\.00$/, '') + ' GiB';
  }

  function renderInfo(c) {
    currentCode = c.code;
    input.value = c.code;
    infoCard.hidden = false;
    if (c.mode === 'direct') {
      modeBadge.textContent = c.streamingMux
        ? '直传流式封装（主机不留副本 · 不支持断点续传）'
        : '直传模式（主机不留副本）';
    } else {
      modeBadge.textContent = '主机暂存模式（支持断点续传）';
    }
    fileTitle.textContent = c.title || ('任务 #' + c.taskId);
    const parts = [
      c.outputExt ? c.outputExt.toUpperCase() : '',
      c.streamInfo || '',
      c.stageBytes > 0 ? formatSize(c.stageBytes) : (c.totalBytes > 0 ? formatSize(c.totalBytes) : ''),
      '有效期至 ' + (c.expiresAt || '-')
    ].filter(Boolean);
    fileMeta.textContent = parts.join(' · ');
    statusReason.textContent = c.statusReason || '';
    if (c.recoveryHint) {
      recoveryHint.textContent = c.recoveryHint;
      recoveryHint.hidden = false;
    } else {
      recoveryHint.hidden = true;
    }
    confirmBtn.disabled = !c.canDownload;
    confirmBtn.textContent = (c.status === 'interrupted' && c.recoverable) ? '重试下载' : '确认领取并下载';
    if (c.status === 'interrupted' || c.status === 'revoked' || c.status === 'expired') {
      showErr(c.lastError || c.statusReason || '领取状态已变更');
    } else {
      showErr('');
    }
  }

  async function loadInfo(code) {
    if (!code) return;
    clearInterval(pollTimer);
    pollTimer = null;
    pollFailures = 0;
    transferBox.hidden = true;
    showErr('');
    try {
      const res = await fetch('/claim/api/info?code=' + encodeURIComponent(code));
      const json = await res.json();
      if (!json.success) {
        infoCard.hidden = true;
        showErr(json.message || '无法读取领取信息');
        return;
      }
      renderInfo(json.data);
    } catch {
      showErr('无法连接局域网主机，请检查网络或确认主机已开启局域网托管。');
    }
  }

  async function pollStatus() {
    if (!currentCode || document.hidden) return;
    try {
      const res = await fetch('/claim/api/status?code=' + encodeURIComponent(currentCode));
      const json = await res.json();
      if (!json.success || !json.data) return;
      pollFailures = 0;
      const c = json.data;
      if (c.status === 'completed') {
        transferBox.hidden = false;
        transferBox.textContent = '传输完成（共 ' + formatSize(c.transferredBytes || c.stageBytes || c.totalBytes) + '）。';
        clearInterval(pollTimer);
        pollTimer = null;
      } else if (c.status === 'interrupted' || c.status === 'revoked' || c.status === 'expired') {
        transferBox.hidden = true;
        showErr(c.lastError || c.statusReason || '传输已中断');
        renderInfo(c);
        clearInterval(pollTimer);
        pollTimer = null;
      } else if (c.status === 'streaming') {
        transferBox.hidden = false;
        const progress = c.totalBytes > 0
          ? formatSize(c.transferredBytes) + ' / ' + formatSize(c.totalBytes)
          : formatSize(c.transferredBytes);
        transferBox.textContent = c.transferredBytes > 0 ? ('正在传输…（已发送 ' + progress + '）') : '正在传输…';
      }
    } catch {
      pollFailures++;
      if (pollFailures >= 5) {
        transferBox.hidden = true;
        showErr('与主机连接多次中断，请点击「刷新状态」确认是否可恢复。');
        clearInterval(pollTimer);
        pollTimer = null;
      } else {
        transferBox.hidden = false;
        transferBox.textContent = '与主机连接暂时波动，正在重试检查状态…（' + pollFailures + '/5）';
      }
    }
  }

  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) {
      if (currentCode && pollTimer) pollStatus();
      if (presenceWilling.checked) announcePresence();
    } else {
      stopHeartbeat();
    }
  });

  document.getElementById('lookup-form').addEventListener('submit', e => {
    e.preventDefault();
    loadInfo(input.value.trim());
  });
  refreshBtn.addEventListener('click', () => loadInfo(currentCode || input.value.trim()));
  confirmBtn.addEventListener('click', async () => {
    if (!currentCode) return;
    confirmBtn.disabled = true;
    showErr('');
    try {
      const res = await fetch('/claim/api/confirm', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ code: currentCode }),
      });
      const json = await res.json();
      if (!json.success || !json.data || !json.data.downloadUrl) {
        showErr(json.message || '确认领取失败');
        confirmBtn.disabled = false;
        return;
      }
      transferBox.hidden = false;
      transferBox.innerHTML = '';
      const msg = document.createElement('span');
      msg.textContent = '已确认领取，正在开始下载… ';
      const link = document.createElement('a');
      link.href = json.data.downloadUrl;
      link.textContent = '如未自动开始，点击手动下载';
      transferBox.append(msg, link);
      const a = document.createElement('a');
      a.href = json.data.downloadUrl;
      a.download = '';
      document.body.appendChild(a);
      a.click();
      a.remove();
      clearInterval(pollTimer);
      pollFailures = 0;
      pollTimer = setInterval(pollStatus, 1000);
    } catch {
      showErr('确认请求失败，请重试');
      confirmBtn.disabled = false;
    }
  });

  announcePresence();
  const initCode = params.get('code');
  if (initCode) {
    input.value = initCode;
    loadInfo(initCode);
  }
})();
</script>
</body>
</html>
`
