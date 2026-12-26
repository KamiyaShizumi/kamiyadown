# kdown — kamiyadown 命令行工具

`kdown` 是 kamiyadown 的官方命令行客户端，与桌面/局域网工作台共享同一套后端路由、任务队列、登录态、权限边界与下载引擎。面向两类使用者设计：

- **人类终端用户**：交互终端直接运行 `kdown` 进入引导菜单；未登录时直接在终端渲染高对比度黑白半块 Unicode 二维码，手机哔哩哔哩 App 扫码后自动与 GUI 共享登录状态。
- **脚本与 AI 代理**：所有直接命令在 `stdout` 输出严格 UTF-8 的单条 JSON 响应（`schema_version` / `command` / `exit_code` / `ok` / `data` 或 `error`）；进度提示、交互说明与二维码统一输出到 `stderr`；支持长连接 JSONL 会话 `kdown session`。

---

## 1. 连接后端与共享状态

`kdown` 不会另建下载引擎或绕过登录/地区/付费/权限限制，默认按以下顺序解析后端地址：

1. 全局参数 `--server URL`
2. 环境变量 `KAMIYADOWN_SERVER`
3. `--data-dir DIR` 下的 `service-config.json` 中的 `port`（`http://127.0.0.1:<port>`）
4. 默认值 `http://127.0.0.1:8098`

局域网工作台或独立领取码命令通过 `--lan-server URL` 显式指定目标私网/回环地址。
- 当仅指定 `--lan-server`（未显式指定 `--server` 与 `KAMIYADOWN_SERVER`）时，所有工作台命令（`health`、`auth status`、`parse`、`inspect`、`plan`、`download`、`queue *`、`lan space-check`、`lan claim *`、`lan workbench *`、`lan recovery *`）**严格路由到已授权的 LAN 工作台**，绝不会静默回退到本机管理员后端；受保护写操作统一发送 `X-Kamiya-CSRF` 令牌。
- 仅限主机本机管理员的命令（`config`、`startup`、`auth login/logout`、`popular`、`queue reveal`、`lan status/config/devices/handoff/stage/sessions`、`server quit`）在纯 `--lan-server` 模式下直接返回退出码 `3`（`HOST_ADMIN_REQUIRED`）。

---

## 2. 快速开始

```text
kdown health
kdown auth status
kdown auth login
kdown inspect BV1xx411c7mD
kdown plan BV1xx411c7mD --quality 80 --audio hires --container mkv --danmaku --delivery staged
kdown download BV1xx411c7mD --quality 80 --container mkv --danmaku --wait
kdown queue list --status active
kdown queue save 12 --out "./导出目录/示例 视频.mp4"
kdown queue export-csv --status done --out "./history.csv"
```

批量下载（每行一个链接/编号，或 JSON 字符串数组）：

```text
kdown download --batch batch.txt --quality 80 --delivery local --max-parallel 2 --wait
```

---

## 3. 严格 JSON 输出与退出码

直接命令在 `stdout` 输出一条 UTF-8 JSON 对象（`--pretty` 可美化，`help` 输出纯文本）：

```json
{
  "schema_version": 1,
  "command": "auth status",
  "exit_code": 0,
  "ok": true,
  "data": { "logged_in": true }
}
```

出错时返回 `ok: false` 与结构化 `error`：

```json
{
  "schema_version": 1,
  "command": "parse",
  "exit_code": 3,
  "ok": false,
  "error": {
    "code": "AUTH_REQUIRED",
    "message": "需要登录哔哩哔哩账号；请在交互终端运行 kdown auth login 扫码登录，或通过 GUI 登录后重试",
    "hint": "运行 kdown auth login 或在 GUI 中登录"
  }
}
```

| 退出码 | 含义 |
| --- | --- |
| `0` | 成功（若含显式回退提示，见 `data.warnings`） |
| `1` | 操作失败、批次部分失败、目标文件已存在（`FILE_EXISTS`）或源站不提供所选规格（`STREAM_UNAVAILABLE`） |
| `2` | 命令参数、链接/编号格式、嵌套 `session`/`interactive` 或 JSON 输入错误 |
| `3` | 需要登录/授权（`AUTH_REQUIRED`）、纯 LAN 模式拒访问本机管理（`HOST_ADMIN_REQUIRED`）或危险/系统变更未传 `--yes`（`CONFIRMATION_REQUIRED`） |
| `4` | 后端不可达或环境错误（`BACKEND_UNREACHABLE`） |
| `5` | 用户取消（`Ctrl-C` / `SIGINT`）、任务已取消（`TASK_CANCELED`）或请求超时 |

---

## 4. 终端二维码登录与隐私边界

- **已登录时不重复扫码**：`kdown auth login` 会先查询 `/api/checkLogin`，若已登录直接返回 `already_logged_in: true`（`--force` 可强制重新扫码）。
- **交互终端**：调用 `/api/getQRInfo?matrix=1`，使用 Unicode 半块字符（`█` `▀` `▄` ` `）与黑白反色 ANSI 序列在 `stderr` 绘制二维码（保留 ≥2 模块浅色静默区），兼容深色与浅色终端。`--no-color` 或 `NO_COLOR` 自动去除 ANSI；`--invert-qr` 可反转极性。
- **状态轮询与刷新**：复用 `/api/getQRStatus?key=...`，按序提示 `等待扫码…` → `已扫码，请在手机哔哩哔哩 App 中点击确认…` → `登录成功`；遇到过期（`86038`）自动刷新（默认最多 `--max-refresh 2` 次）；`Ctrl-C` 返回退出码 `5`。
- **无人值守模式**：传入 `--non-interactive` 或 `stdin`/`stderr` 非 TTY 时，绝不阻塞、绝不向 JSON `stdout` 注入二维码字符，立即返回退出码 `3`（`AUTH_REQUIRED`）。
- **秘密脱敏**：CLI 与错误输出统一通过 `RedactSecrets` 过滤 `SESSDATA`、`bili_jct`、`refresh_token`、`qrcode_key`、`downloadToken`、`csrfToken`、`recoveryCode` 等字段，且后端 `/api/getQRInfo` 绝不回显或记录原始登录 URL。

---

## 5. 显式规格选择、精确任务追踪与安全写入

- `kdown inspect <input>` 真实列出源站提供的画质代码、分辨率、帧率、编码、音轨（Hi-Res FLAC / 杜比全景声 / AAC 各码率）、普通语言字幕（诚实标注 `subtitle_status: ok | empty | unavailable`）、高规格标签与镜像数量。全部探测失败返回退出码 `1`（`INSPECT_FAILED`），无可用流返回 `1`（`NO_STREAMS_AVAILABLE`），部分失败返回 `1`（`PARTIAL_FAILURE`）。
- `kdown plan` 与 `kdown download` 对显式指定的 `--quality`、`--codec`、`--audio`、`--mt-subtitles` **默认严格校验**：若源站未提供则返回退出码 `1`（`STREAM_UNAVAILABLE`）并列出可用选项，绝不静默降档。
  - `--audio` 支持家族名（`hires` / `dolby` / `aac`）、**精确音轨 ID**（如 `30280` / `30232` / `30216` / `30251`）以及 **`inspect` 输出的完整 key**（如 `a:30216:mp4a.40.2:aac`），可精准选取同一 AAC 家族内的 64K/132K/192K 任一音轨。
- **精确任务 ID 追踪（`--wait`）**：`/api/createTask` 返回向后兼容的 `taskIds` 与 `tasks` 回执；`kdown download --wait` 严格按本次返回的精确 `taskIds` 轮询（自动跨页查找），绝不按 `BV|CID` 猜测，避免同视频并发或历史成功任务遮盖失败/取消结果。全部成功退出 `0`，仅取消退出 `5`，存在失败退出 `1`。
- **严格重试与完整分页**：`queue retry` 默认 `AllowFallback: false`，拒绝重试非 `error`（如 `done`）任务（`NON_ERROR_TASK`，0 写入），重解析过期流时完整保留音轨 ID/编码、视频编码、容器、弹幕、多轨清单与直传缓冲档位。`queue retry --failed`、`queue export-csv` 与 `queue list --all` 均自动完整分页（不会漏掉第 201 条及后续任务）。
- **安全原子写文件**：`queue save`、`queue danmaku`、`queue export-csv`、`lan claim download` 默认**保留已有目标文件**（已存在直接返回退出码 `1` / `FILE_EXISTS`，不截断、不覆盖），仅在显式传入 `--overwrite` 时原子替换。所有下载/导出先写入同目录唯一临时文件并校验响应类型/非空/内容特征（媒体拒绝 HTML/JSON 错误体，弹幕校验 ASS 头部），`Sync` + `Close` 后提交；任何失败均清理临时文件并保留旧文件。
- **交互式引导下载**：在交互终端运行 `kdown` 选择 `[1]`，依次完成「输入链接→列出实际分集→选择分集→列出实际视频/音轨（含码率 kbps）→选择规格与去向→预览确认（`y/N`）→创建并按精确 ID 跟踪」，取消时创建 0 条任务。

---

## 6. JSONL 长连接会话（`kdown session`）

`kdown session` 从 `stdin` 逐行读取 JSON 请求，在同一进程内复用 HTTP 连接、LAN 会话 Cookie 与 `X-Kamiya-CSRF` 令牌，在 `stdout` 逐行返回带相同 `id` 与独立 `exit_code` 的严格 UTF-8 `Envelope`：

```json
{"id":1,"command":"health","args":[]}
{"id":2,"command":"help","args":[]}
{"id":3,"command":"lan workbench consent","args":["--label","agent-01"]}
{"id":4,"command":"exit","args":[]}
```

- `help` 在会话内返回纯 JSON 结构化帮助，绝不输出非 JSON 文本污染输出流。
- 会话内禁止嵌套 `session` 或 `interactive`，立即返回 `exit_code: 2`（`NESTED_SESSION_FORBIDDEN`）且不会偷读后续输入行。
- 全局 `--timeout` 在 `session` 中按**单条请求**生效，空闲等待输入不会被默认 60 秒超时强杀；等待输入时收到 `Ctrl-C`（`SIGINT`）立即返回退出码 `5`。
- 单行格式错误仅返回 `exit_code: 2`，不会中断会话；收到 `EOF` 或 `exit` 后输出唯一一行响应并优雅退出。

---

## 7. GUI → CLI → 后端路由 → 测试矩阵

| GUI 页面 / 能力 | CLI 入口 | 后端路由 | 测试覆盖 |
| --- | --- | --- | --- |
| 服务健康检查 / 优雅退出 | `health` / `server quit --yes` | `/api/health` / `/api/quit` | 单元 + Round B 实机端到端 |
| 登录状态 / 二维码扫码 / 退出登录 | `auth status` / `auth login` / `auth logout --yes` | `/api/checkLogin` / `/api/getQRInfo?matrix=1` / `/api/getQRStatus` / `/api/logout` | 二维码往返解码、多状态轮询、过期刷新、取消、无人值守 `AUTH_REQUIRED` |
| 链接/分享文本/短链/合集/番剧/收藏夹解析 | `parse` / `popular` | `/api/getVideoInfo` / `/api/getSeasonInfo` / `/api/getFavList` / `/api/getSeasonsArchivesListFirstBvid` / `/api/getRedirectedLocation` / `/api/getPopularVideos` | 单元 + Round B |
| 画质/分辨率/帧率/编码/音轨/字幕/高规格探测 | `inspect` | `/api/getPlayInfo` | 单元 + Round B |
| 预检、大小估算、文件去向与显式规格校验 | `plan` / `download --dry-run` | `/api/getPlayInfo` + `/api/getFields` | 单元（拒绝静默降档 vs `--allow-fallback`）+ Round B |
| 单条/批量/多轨 MKV/弹幕/暂存/直传下载 | `download`（含 `--batch` / `--multitrack` / `--danmaku` / `--delivery` / `--wait`） | `/api/createTask` / `/api/getTaskList` | Round B（`ffprobe` 验证视频/音频/`danmaku`/多轨与部分失败批次） |
| 队列筛选、详情（含 429 冷却）、实时进度 | `queue list` / `active` / `show` / `watch` | `/api/getTaskList` / `/api/getActiveTask` | Round B |
| 队列优先、暂缓、恢复、取消、重试、删除 | `queue prioritize` / `hold` / `resume` / `cancel` / `retry` / `delete --yes` | `/api/prioritizeTask` / `/api/holdTask` / `/api/resumeTask` / `/api/cancelTask` / `/api/createTask` / `/api/deleteTask` | Round B（含未传 `--yes` 返回 `3` 与重试回执） |
| 保存成品、导出弹幕、打开文件位置、脱敏 CSV | `queue save` / `danmaku` / `reveal` / `export-csv` | `/api/saveStaged` / `/api/downloadVideo` / `/api/downloadDanmaku` / `/api/showFile` | 单元（CSV 公式转义）+ Round B（中文与空格路径） |
| 默认目录、并发数、四档速度、弹幕样式 | `config get` / `config set` | `/api/getFields` / `/api/saveFields` | Round B |
| 登录后后台自启 | `startup status` / `enable --yes` / `disable --yes` | `/api/getStartup` / `/api/setStartup` | Round B（只读 `status`；变更仅单元模拟验证） |
| 局域网状态、配置、空间预检、设备与交接 | `lan status` / `config` / `space-check` / `devices` / `handoff` / `sessions revoke-all --yes` | `/api/lan/*` / `/api/workbench/staging/check` | Round B（严格 `127.0.0.1` 回环） |
| 领取码创建、查询、下载、撤销、暂存清理 | `lan claim create|list|info|download|revoke` / `lan stage clean --yes` | `/api/lan/claims/*` / `/claim/api/*` / `/api/lan/stage/clean` | Round B（SHA-256 校验） |
| 局域网工作台授权与单任务恢复凭证 | `lan workbench consent|logout` / `lan recovery create|status|recover|revoke` | `/api/workbench/session/*` / `/api/workbench/task/recovery*` | Round B |
| 仅视觉层 UI（浅/深色主题、动效、内置播放器、拖放） | 无直接业务副作用；CLI 用 `--no-color`/`--invert-qr`、`queue save`、`queue reveal` 提供终端替代 | — | — |

---

## 8. 免编译用户级安装、验证与撤回（不改动系统 PATH）

所有发布二进制均为纯 Go（`CGO_ENABLED=0`，无 `kamiyadown_qa` 标签）。仓库同时提供跨平台辅助脚本 `scripts/install-kdown.ps1` 与 `scripts/install-kdown.sh`（默认不改系统 PATH，按需显式操作用户级 PATH）。

### Windows (`amd64`)

发布产物为 `kdown-windows-amd64.exe`，安装时需**复制并重命名为 `kdown.exe`**：

```powershell
# 1) 用户级安装并验证（默认不修改 User PATH，可安全用于临时目录验证）
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\install-kdown.ps1 -Binary .\kdown-windows-amd64.exe -InstallDir "$env:LOCALAPPDATA\kamiyadown\bin" -Verify

# 2) 如需在任意终端直接运行 kdown，再显式加入 User PATH（绝不改 System PATH）
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\install-kdown.ps1 -InstallDir "$env:LOCALAPPDATA\kamiyadown\bin" -AddToUserPath -Verify

# 仅当前 PowerShell 会话临时启用：
$env:PATH = "$env:LOCALAPPDATA\kamiyadown\bin;$env:PATH"
kdown --version

# 撤回与卸载：
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\install-kdown.ps1 -InstallDir "$env:LOCALAPPDATA\kamiyadown\bin" -RemoveFromUserPath -Uninstall
```

手动等效命令（无需脚本）：

```powershell
New-Item -ItemType Directory -Force -Path "$env:LOCALAPPDATA\kamiyadown\bin" | Out-Null
Copy-Item -LiteralPath .\kdown-windows-amd64.exe -Destination "$env:LOCALAPPDATA\kamiyadown\bin\kdown.exe" -Force
& "$env:LOCALAPPDATA\kamiyadown\bin\kdown.exe" --version
```

### macOS Apple Silicon (`arm64`) & Linux (`amd64`)

发布产物为 `kdown-darwin-arm64` / `kdown-linux-amd64`，安装时需**复制并重命名为 `kdown` 且赋予可执行权限**：

```sh
# 1) 用户级安装并验证（默认安装到 ~/.local/bin/kdown）
sh ./scripts/install-kdown.sh --binary ./kdown-darwin-arm64 --verify

# 2) 如需持久加入 PATH（仅写入受标记保护的 rc 区块，macOS 默认 ~/.zshrc，Linux 默认 ~/.profile）
sh ./scripts/install-kdown.sh --update-shell-rc

# 仅当前会话临时启用：
export PATH="$HOME/.local/bin:$PATH"
kdown --version

# 撤回与卸载：
sh ./scripts/install-kdown.sh --update-shell-rc --uninstall
```

手动等效命令：

```sh
mkdir -p "$HOME/.local/bin"
install -m 755 ./kdown-darwin-arm64 "$HOME/.local/bin/kdown"
"$HOME/.local/bin/kdown" --version
```

- **验证状态**：冻结 R72 CLI 已在 Windows x64 和独立 Linux x64 环境完成测试。Apple Silicon arm64 已交叉编译，原生 Mac 安装、真实扫码及运行仍待设备验证。构建产物的发布状态以仓库发行说明为准。

### 自行构建命令

```sh
cd source/server
# Windows amd64
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -o kdown-windows-amd64.exe ./cmd/kdown
# macOS arm64
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o kdown-darwin-arm64 ./cmd/kdown
# Linux amd64
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o kdown-linux-amd64 ./cmd/kdown
```


## 对应源码与第三方许可

CLI 正式压缩包随附许可及 SOURCE-OFFER.txt。应从同一发行页取得所列对应源码 ZIP，并核对 SHA256。运行中的 kamiyadown 服务还提供 /source-offer.html（源码与许可）。
