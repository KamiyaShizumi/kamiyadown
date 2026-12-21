# kamiyadown 跨平台后台托管与局域网工作台说明

本文说明 **macOS（Mac mini 24 小时常驻首选目标）** 与 **Windows（兼容实测平台，同等支持后台运行与显式自启）** 的服务生命周期、开机/登录自启边界与局域网安全模型。

## 1. 共享核心与后台生命周期

- Go 服务端 + Web 前端为跨平台共享核心，桌面窗口/托盘与 HTTP 服务及下载队列**完全解耦**；关闭浏览器标签页不会中断服务或正在进行的下载/合并任务。
- 常用启动参数：
  - `--background`：后台运行，不自动打开浏览器（Windows 仍提供托盘入口，无 CGO 的 macOS/Linux 以信号守护运行）。
  - `--headless --background --port <端口> --data-dir <数据目录>`：无桌面托盘模式，适合 Mac mini / Windows 独立后台托管与隔离验证；`data.db` 与滚动日志位于 `<数据目录>`，静态资源与 `bin/ffmpeg` 仍相对于可执行文件解析。
- **有限滚动日志**：`<数据目录>/logs/kamiyadown-service.log`，单文件上限 `2 MiB`，最多保留 `3` 个轮转备份（总占用上限 `8 MiB`）。
- **优雅关机与重启恢复**：收到 `SIGINT` / `SIGTERM` 或本机 `/api/quit` 后，有序关闭 HTTP 服务、LAN 监听、mDNS、活动任务、SQLite 与日志句柄。重启后不会静默发起联网下载：
  - 已完成且文件仍存在的 `staged`（主机暂存）任务保持就绪，可继续保存到设备；
  - 暂存文件缺失的 `staged` 任务标记为 `expired`；
  - 中断的 `staged` / `local` 任务标记为可重试错误；
  - 中断的 `direct`（直传，不在主机留副本）任务明确标记为**不可续传**并撤销悬挂领取码，提示用户重新发起或改选暂存。

## 2. 严格按需（Opt-in）登录自启适配

程序与安装包**默认关闭自启（OFF）**，禁止隐式注册。仅当用户在本机「设置 → 启动」中主动打开开关时才注册，关闭即卸载。

| 平台 | 机制 | 作用域说明 |
| --- | --- | --- |
| **macOS**（Mac mini 主目标） | macOS 13+ 签名应用推荐 Apple [`SMAppService`](https://developer.apple.com/documentation/servicemanagement/smappservice)（`SMAppService.mainApp`）；当前跨平台无 CGO 构建提供用户级 `~/Library/LaunchAgents/com.kamiyashizumi.kamiyadown.plist` 适配器（含 `KeepAlive.SuccessfulExit=false` 崩溃自动重启） | **仅在当前用户登录后生效**。不安装系统级 root `LaunchDaemon`，不冒充「开机未登录即常驻」。 |
| **Windows**（兼容主机） | 当前用户注册表 `HKCU\Software\Microsoft\Windows\CurrentVersion\Run` 项 `kamiyadown`（`"路径" --background`） | **仅在当前用户登录后生效**。不安装 Windows 系统服务或计划任务，测试期间严禁改动正式开机项。 |

## 3. 局域网根路径 `/` 工作台与安全边界

- 局域网托管默认关闭，仅在绑定受控私网 IPv4（RFC1918）或本机回环测试地址时启动；禁止全接口裸监听或公网默认暴露。
- 访问 `http://<私网IP>:<端口>/` 直接进入响应式完整工作台（移动端/iPad 按**视口宽度与触控能力 `pointer: coarse` / `maxTouchPoints`** 适配，不单靠 UA 字符串）：
  - 首次打开不要求输入取件码，而是通过清晰的人机同意页建立**有限时长会话**（`HttpOnly; SameSite=Strict` Cookie + `X-Kamiya-CSRF` + `Origin`/`Host`/RFC1918 校验 + 速率/会话数上限）。
  - 远端会话按 `owner_session` 严格隔离：仅可见与操作自己创建的任务，主存仅允许写入主机预设目录并隐藏绝对路径；远端无法读取或修改主机目录、网络、自启、Bilibili 账号凭据或执行关机等管理操作（对应接口一律返回 `403`）。
  - 默认交付方式为**主机暂存（`staged`：先下/合并后保存到当前设备，支持断点续传）**，也可主动切换**直传（`4/16/48 MiB` 纯内存缓冲，并发总上限 `96 MiB`，支持 FFmpeg 流式封装，主机不留完整副本）**或**保留在主机预设目录**。
  - `/claim` 保留为明确的跨设备单次领取/转交辅助入口，不代替根路径工作台。
- **主机离线/休眠提示**：工作台页面通过轻量 `/api/health` 轮询与 `online`/`offline` 事件感知主机休眠、断网或关机，立即展示可操作的离线提示横幅与「立即重连」按钮。

## 4. 验证范围声明

- 已验证：共享 Go 核心、滚动日志、重启恢复、跨平台隔离/mock 自启适配器（含 macOS `LaunchAgentAdapter` 临时目录测试）、`GOOS=darwin` (`arm64`/`amd64`) 交叉构建、Windows 隔离后台无桌面运行、回环桌面/触控视口端到端工作台流程。
- 尚未实机验证：真实 Mac mini 硬件运行、Apple 签名版 `SMAppService` 注册、真实 24 小时持续在线、以及无人登录冷启动场景。
