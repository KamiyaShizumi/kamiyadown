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
  [hidden] { display: none !important; }
</style>
</head>
<body>
<main class="wrap">
  <div>
    <h1>kamiyadown 局域网领取</h1>
    <p class="sub">仅在您点击「确认领取并下载」后才会开始传输，不会自动写入本机目录。</p>
  </div>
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
  let currentCode = '';
  let pollTimer = null;
  let pollFailures = 0;

  function showErr(msg) {
    errBox.textContent = msg;
    errBox.hidden = !msg;
  }

  function formatSize(n) {
    if (!n || n <= 0) return '未知大小';
    if (n < 1024) return n + ' B';
    if (n < 1048576) return (n / 1024).toFixed(1) + ' KB';
    return (n / 1048576).toFixed(1) + ' MB';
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
    if (!document.hidden && currentCode && pollTimer) pollStatus();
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
