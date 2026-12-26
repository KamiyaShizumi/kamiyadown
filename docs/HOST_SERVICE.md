# kamiyadown 跨平台后台托管与局域网工作台说明

本文说明 **macOS（Mac mini 24 小时常驻首选目标）** 与 **Windows（兼容实测平台，同等支持后台运行与显式自启）** 的服务生命周期、开机/登录自启边界与局域网安全模型。

## 1. 共享核心与后台生命周期

- Go 服务端 + Web 前端为跨平台共享核心，桌面窗口/托盘与 HTTP 服务及下载队列**完全解耦**；关闭浏览器标签页不会中断服务或正在进行的下载/合并任务。
- 常用启动参数：
  - `--background`：后台运行，不自动打开浏览器（Windows 仍提供托盘入口，无 CGO 的 macOS/Linux 以信号守护运行）。
  - `--headless --background --port <端口> --data-dir <数据目录>`：无桌面托盘模式，适合 Mac mini / Windows 独立后台托管与隔离验证；`data.db` 与滚动日志位于 `<数据目录>`，静态资源与 `bin/ffmpeg` 仍相对于可执行文件解析。
- **平台可写目录与配置继承**：
  - 显式 `--data-dir <目录>` 在所有平台均具有最高优先级（支持含空格/Unicode 路径）；服务端口 `--port` 会写入 `<数据目录>/service-config.json`，重启未传 `--port` 时自动沿用。
  - **macOS**：默认数据位于 `~/Library/Application Support/kamiyadown`，滚动日志位于 `~/Library/Logs/kamiyadown`，默认下载目录位于 `~/Downloads/kamiyadown`，静态资源兼容 `.app/Contents/Resources/static`，**绝不写入 `.app` 包内部**。若在 `.app` 外或旧可执行文件旁发现无歧义且无非空 WAL 的旧 `data.db` 而新目标库不存在，启动时仅做无损原子复制并保留原文件；若目标已存在或存在活跃 WAL 则跳过自动迁移并记录提示。
  - **Windows**：未传 `--data-dir` 时保持与可执行文件同目录的向后兼容；传入 `--data-dir` 后数据库、配置、日志与默认下载目录均落入该目录。
- **有限滚动日志**：`<日志目录>/kamiyadown-service.log`，单文件上限 `2 MiB`，最多保留 `3` 个轮转备份（总占用上限 `8 MiB`）。
- **优雅关机与重启恢复**：收到 `SIGINT` / `SIGTERM` 或本机 `/api/quit` 后，有序关闭 HTTP 服务、LAN 监听、mDNS、活动任务、SQLite 与日志句柄。重启后不会静默发起联网下载：
  - 已完成且文件仍存在的 `staged`（主机暂存）任务保持就绪，可继续保存到设备；
  - 暂存文件缺失的 `staged` 任务标记为 `expired`；
  - 中断的 `staged` / `local` 任务标记为可重试错误；
  - 中断的 `direct`（直传，不在主机留副本）任务明确标记为**不可续传**并撤销悬挂领取码，提示用户重新发起或改选暂存。

## 2. 严格按需（Opt-in）登录自启适配

程序与安装包**默认关闭自启（OFF）**，禁止隐式注册。仅当用户在本机「设置 → 启动」中主动打开开关时才注册，关闭即卸载。

| 平台 | 机制 | 作用域说明 |
| --- | --- | --- |
| **macOS**（Mac mini 主目标） | macOS 13+ 签名应用推荐 Apple [`SMAppService`](https://developer.apple.com/documentation/servicemanagement/smappservice)（`SMAppService.mainApp`）；当前跨平台无 CGO 构建提供用户级 `~/Library/LaunchAgents/com.kamiyashizumi.kamiyadown.plist` 适配器（继承当前 `--port`、`--data-dir` 与 `--headless`，含 XML 转义与 `KeepAlive.SuccessfulExit=false` 崩溃自动重启） | **仅在当前用户登录后生效**。不安装系统级 root `LaunchDaemon`，不冒充「开机未登录即常驻」。 |
| **Windows**（兼容主机） | 当前用户注册表 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 项 `kamiyadown`（`"路径" --background [--headless] [--port N] [--data-dir "目录"]`） | **仅在当前用户登录后生效**。不安装 Windows 系统服务或计划任务，测试期间严禁改动正式开机项。 |

## 3. 局域网根路径 `/` 工作台与安全边界

- 局域网托管默认关闭，仅在绑定受控私网 IPv4（RFC1918）或本机回环测试地址时启动；禁止全接口裸监听或公网默认暴露。
- 访问 `http://<私网IP>:<端口>/` 直接进入响应式完整工作台（移动端/iPad 按**视口宽度与触控能力 `pointer: coarse` / `maxTouchPoints`** 适配，不单靠 UA 字符串）：
  - 首次打开不要求输入取件码，而是通过清晰的人机同意页建立**有限时长会话**（`HttpOnly; SameSite=Strict` Cookie + `X-Kamiya-CSRF` + `Origin`/`Host`/RFC1918 校验 + 速率/会话数上限）。
  - 远端会话按 `owner_session` 严格隔离：仅可见与操作自己创建的任务，主存仅允许写入主机预设目录并隐藏绝对路径；远端无法读取或修改主机目录、网络、自启、Bilibili 账号凭据或执行关机等管理操作（对应接口一律返回 `403`）。
  - 默认交付方式为**主机暂存（`staged`：先下/合并后保存到当前设备，支持断点续传）**，也可主动切换**直传（`4/16/48 MiB` 纯内存缓冲，并发总上限 `96 MiB`，支持 FFmpeg 流式封装，主机不留完整副本）**或**保留在主机预设目录**。
  - **单任务可撤销恢复凭证**：远端会话默认闲置 2 小时或绝对 12 小时过期。用户可为单条任务生成独立恢复凭证（`crypto/rand` 160-bit CSPRNG，SQLite 仅存 SHA-256 哈希与尾号提示，绝不写入 URL、`Referrer` 或日志）；会话过期或更换浏览器后，凭该凭证经 `POST /api/workbench/task/recover` 仅找回对应的那**一条**任务，且支持随时撤销（`POST /api/workbench/task/recovery/revoke`）或随任务删除自动失效。禁止恢复主机本机任务（`owner_session == ""`）。
  - `/claim` 保留为明确的跨设备单次领取/转交辅助入口，不代替根路径工作台。
- **主机离线/休眠提示**：工作台页面通过轻量 `/api/health` 轮询与 `online`/`offline` 事件感知主机休眠、断网或关机，立即展示可操作的离线提示横幅与「立即重连」按钮。

## 4. 验证范围声明

- 已验证：共享 Go 核心、跨平台可写路径与端口配置持久化、非破坏性旧库迁移逻辑、单任务可撤销恢复凭证与会话隔离、滚动日志、重启恢复、跨平台隔离/mock 自启适配器（含 macOS `LaunchAgentAdapter` 与 Windows `commandForWithOptions` 含空格/Unicode/非默认端口测试）、`GOOS=darwin` (`arm64`/`amd64`) 交叉构建、Windows 隔离后台无桌面重启读回验证、回环桌面/触控视口端到端工作台与恢复流程。
- 尚未实机验证：真实 Mac mini 硬件运行、Apple 签名版 `SMAppService` 注册、真实 24 小时持续在线、以及无人登录冷启动场景。


受限容器：若操作系统不允许网卡枚举，程序只显示本机回环 127.0.0.1，并交由操作系统验证真实监听。无法枚举的 RFC1918 地址与所有公网地址始终不会被允许。该模式不能替代真实网卡、多设备或 mDNS 实机测试。
