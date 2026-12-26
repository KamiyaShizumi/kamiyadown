# 本地修改说明

本发行包基于 iuroc/bilidown v2.1.1，源码提交为 feeba0d1aa0e831bdb31d9ae6f201e5117e4e657，修改日期为 2026-10-21 至 2026-10-23。

## 界面和交互

增加浅色、深色和系统外观，重构响应式布局、解析及下载交互、设置、自启管理和错误反馈。下载列表显示每项任务及所有任务的实时下载速度、已接收大小、下载和媒体处理阶段。完善未知大小进度条的无障碍属性，修复缺少媒体轨道时无法继续操作的问题。

## 下载与后端

重构任务状态同步、HTTP 下载、超时与取消处理，使用复用缓冲区、HTTP 连接和 SQLite 连接池。FFmpeg 在一次处理中写入媒体和元数据，完成后清理临时文件。补齐资源关闭、事务错误、批量校验、历史状态上限和退出清理。

限制文件访问为已完成的下载记录，增加 API 来源和访问地址检查，默认仅监听本机。资源相对程序目录定位，启动时先占用端口再初始化数据库。支持 `--background`、`--headless`、`--port` 和 `--host`。

## 测试和依赖

将依赖真实账号、扫码及固定机器路径的旧测试替换为隔离测试，补充 HTTP、下载速度、并发、数据库、媒体和浏览器回归检查。升级 Vite 与 golang.org/x/sys，修复扫描发现的已知漏洞。完整结果见 `docs/development/AUDIT_REPORT.md`。

原有 SQLite 数据结构、下载文件命名与许可证署名保持兼容。播放器图标沿用 Plyr 的 MIT 许可资源。原版许可证与署名见 LICENSE，源码恢复记录见 UPSTREAM.md。

## 前端重新设计

2026-10-22 按 frontend-design 技能全面重新设计前端。采用梅紫配色、等线和 Bahnschrift 字体、顶部导航与手机底部导航。重新组织链接输入、封面信息、分集、下载速度、登录、设置、下载选项、播放器与确认反馈。移除 Bootstrap 全局 CSS 和布局工具类，保留对话框行为。完善错误页重新连接、播放器媒体释放、中文播放控件和键盘焦点返回。设计依据与最新验证记录见 `docs/design/FRONTEND_DESIGN.md`。

## UX 与动画

2026-10-23 按 frontend-design 技能与 Apple HIG Motion 优化动效。页面整体淡入、下载结果出现、按钮按压、选中状态、弹窗与提示采用统一节奏。弹窗开关支持中断；关闭时保留键盘焦点返回，切页时清除遮罩。下载进度在真实采样值之间平滑变化，阶段切换直接重置，速度数值保持真实采样。筛选与搜索保留已加载的任务元素，减少列表重建和焦点变化。系统开启减少动态效果时立即停止自定义动画，取消重复旋转与位移。具体设计与验证见 `docs/design/MOTION_DESIGN.md`。


## 软件图标

2026-10-23 重新设计软件图标，以播放三角融入下载箭头，采用梅紫与白色。统一网页品牌、浏览器标签图标、托盘图标，并首次在 Windows EXE 中嵌入完整多尺寸图标。矢量源文件、1024 像素 PNG、ICO、导出与校验脚本均保留。见 `docs/design/ICON_DESIGN.md`。

## 全规格流媒体、并发加速与详细进度（2026-11-26）

- **全规格流媒体拉取**：后端升级 `x/player/wbi/playurl`（WBI 签名进程缓存）与 `pgc/player/web/v2/playurl`（番剧/影视 v2 接口），完整支持 **8K (127)**、**杜比视界 (126, `dvh1`/`hvc1`)**、**真彩 HDR / HDR Vivid (125/129)**、**Hi-Res 无损音频 (30251, `fLaC`)**、**杜比全景声 (30250, `ec-3`)** 及 **AV1/HEVC/AVC**。前端支持探测徽章、音轨偏好（Hi-Res / 杜比全景声 / AAC）、批量统一画质、容器选择（自动/MP4/MKV/FLAC）与分享文本链接提取。
- **FFmpeg 7.1 与编解码封装优化**：将随包 `bilidown/bin/ffmpeg.exe` 从 2019 版升级至 **FFmpeg 7.1 (64-bit)**（原文件备份于 `.backups/ffmpeg-2019-backup`），支持杜比视界 `DOVI configuration record` 保留、MP4 `+faststart`、MKV 无损混流与原生 `.flac` 封装。
- **传输与运行效率优化**：新增 `mediaTransport`（256 KiB 缓冲、禁用无效压缩、增大连接池）、音视频双轨并发下载、HTTP `206 Range` 多连接工作窃取分段加速（默认 6 线程，设置页支持 1–16 线程及 1–8 并发任务调整）、CDN 节点智能排序（优先 `upos` 镜像，避开限速 `mcdn`/`pcdn`）与 SQLite WAL 模式。
- **详细进度展开显示**：下载列表新增每项详情展开抽屉与全局「全部展开/收起」，实时展示视频轨、音频轨与媒体封装三段子进度条、分片进度、并发线程数、CDN 节点、编码规格/码率、混流倍率、平均速度、预计剩余时间（ETA）、已用时间、失败原因及「取消任务」操作。

## 字体排版、署名与「银盘刻录机」美术资源及双平台安装包（2026-12-01）

- **字体排版与软件署名**：全局字体栈升级为 `Noto Sans SC` + `Segoe UI` + `Cascadia Mono`，启用抗锯齿、字距微调与等宽数字；软件署名统一更新为 `KamiyaShizumi`（涵盖设置页、系统托盘、Windows `VERSIONINFO` 及 macOS `Info.plist` / `LaunchAgent`），并在 `docs/design/COMMON-TEXTS.md` 汇总全部通用文案供审计。
- **「银盘刻录机」美术资源接入**：接入 Codex 提供的千禧年拟物风格 B「银盘刻录机」图标与空状态插画（`source/branding/app-icon.svg`、1024px `app-icon.png`、9 档位 `favicon.ico`、macOS `AppIcon.icns` 及 `empty-parse.svg` / `empty-download.svg`），详见 `docs/design/ART-HANDOFF.md`。
- **双平台纯英文 Setup 安装包**：提供 `Release/Bilidown-Setup-win-x64.exe`（Windows 原生 GUI 安装包，支持自动解压、桌面快捷方式与默认开机自启）与 `Release/Bilidown-Setup-macos.dmg`（macOS Universal Mach-O 镜像），安装文件名与内部路径均保持纯 ASCII 字符。

## 统一更名为 kamiyadown 与规范化版本发布（v2.2.0，2026-12-01）

- **全端统一命名**：前端界面、Go 模块与二进制、系统托盘、Windows PE `VERSIONINFO`、自启注册表与 macOS `Info.plist` / `LaunchAgent`（`com.kamiyashizumi.kamiyadown`）、本地便携目录（`kamiyadown/`）与安装包均统一更名为 `kamiyadown`，版本号升级为 `v2.2.0`（保留 `KamiyaShizumi` 软件署名与 `iuroc/bilidown` 上游来源说明）。
- **规范化版本发布目录（`releases/`）**：所有构建产物统一归档于 `releases/v2.2.0/`（含 `kamiyadown-v2.2.0-setup-win-x64.exe`、`kamiyadown-v2.2.0-setup-macos-universal.dmg`、`kamiyadown-v2.2.0-portable-win-x64.zip`、`SHA256SUMS.txt` 与 `RELEASE-MANIFEST.json`），并通过 `releases/LATEST.txt` 标记当前最新版本。

## 新增「包含弹幕」与高级弹幕 ASS 封装支持（v2.3.0，2026-12-03）

- **纯 Go 原生弹幕拉取与 ASS 转换引擎（`source/server/danmaku/`）**：基于 B 站 Protobuf 接口（`x/v2/dm/web/view` + 并发 `seg.so` 分段 + `specialDms` `.bin` 专包）全量拉取并按 `dmid` 去重，完整支持普通滚动/顶部/底部/逆向弹幕、**Mode 7 高级定位与 SVG 路径动画弹幕**及 **Mode 9 BAS 脚本弹幕**（`def text` / `def path` / `set` 时间轴）。
- **无损软封装与外挂兼容**：下载选项新增「包含弹幕」开关；「自动适配」或 MKV 容器自动将 ASS 无损内嵌为默认字幕轨（`title=danmaku`、`language=chi`、`disposition=default`），保持单文件整洁；手动选择 MP4 时生成同名外挂 `.ass` 字幕（删除任务时联动清理）。
- **设置项、实时进度与播放器联动**：设置页新增「弹幕」分组（不透明度、显示区域、字号缩放、防重叠策略）；任务详情抽屉新增「弹幕轨」实时进度与高级弹幕统计；网页播放器支持本地播放器提示及 `/api/downloadDanmaku` 一键导出 `.ass`。

## 局域网工作台、界面重构与 kdown（R70–R72 开发候选）

- 当前后端默认仅绑定本机；局域网交付须显式启用，支持主机暂存、直传及主机本地保存，并按会话隔离任务。登录自启默认关闭（与部分历史构建的设置不同）。
- R71 更新桌面与移动端信息架构、导航、规格选择、队列及局域网页面。
- R72 增加独立 Go CLI `kdown`，共享现有后端、登录态与任务：交互式终端二维码、规格探测与预检、严格 JSON/JSONL、批量和精确任务 ID 跟踪、用户级 CLI 安装。命令及验证边界见 [docs/CLI.md](docs/CLI.md)。
- 公开准备候选统一文档目录、补充发行和安装说明、明确保留 AGPL 与上游 Apache 许可；发行脚本采用隔离 staging，加入独立 CLI 打包。此记录不代表已经发布或改变仓库可见性。

## 统一 GUI+CLI、彻底移除局域网功能与跨平台打包（v2.4.0 / R73，2026-12-26）

- **彻底移除局域网功能**：删除 `source/server/lan/`、`source/server/router/lan*.go`、`source/client/src/lan/`、`source/client/src/task/directThrottle.ts` 及全部局域网监听、领取码、暂存/直传、会话同意与设备发现代码与界面。旧版 `staged`/`direct`/`lan` 数据库行在迁移时非破坏冻结为 `error` / `legacy_removed`，历史本地 `done` 记录与文件完整保留。
- **统一本机回环 CLI（`kdown`）**：与桌面 GUI 同包发行，移除独立 CLI ZIP。新增受管本机回环后端按需自动拉起（`--headless --managed-local --host 127.0.0.1 --idle-timeout 120s`）与跨进程文件锁；严格拒绝非回环监听地址。`lan`、`--lan-server` 与 `--delivery staged|direct` 显式返回 `FEATURE_REMOVED`（退出码 `2`）。新增 `--public` 免登录公开视频模式与 `config set --ffmpeg` / `server status|start|stop|quit`。
- **外部 FFmpeg 动态检测与设置**：Windows 下修复 `%PATH%` 含未配对双引号导致 `exec.LookPath("ffmpeg")` 失效的问题，并补充 WinGet/Chocolatey/Scoop 常见外部路径探测；网页「设置 → 外部 FFmpeg」与 `/api/health` 显示可用状态、路径与平台安装提示。公开构建绝不捆绑 FFmpeg。
- **统一跨平台打包与合规**：Windows Setup（v2.4.0，默认勾选用户 PATH、登录自启默认关闭，支持 `--test-reg-root` 隔离测试与 `uninstall.exe` 默认卸载）、Linux `amd64` `.deb` 纯 Python 构建校验器、macOS `arm64` `.pkg` stage（`PENDING_NATIVE_MACOS`）与 `build-macos-pkg.sh`。`third_party/manifest.json` 新增 `go1.27.3` 工具链许可记录；对应源码归档 `kamiyadown-v2.4.0-corresponding-source.zip` 仅在安装包外部独立发布。
