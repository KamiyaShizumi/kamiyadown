# kamiyadown

> 由 **KamiyaShizumi** 维护的 Bilibili 本地下载与桌面工具，基于 [iuroc/bilidown](https://github.com/iuroc/bilidown) `v2.1.1` 重构并持续增强，仓库整体以 **GNU AGPL v3 (`AGPL-3.0`)** 协议发布，保留上游 **Apache License 2.0** 原始许可与第三方声明。

---

## 主要功能

- **界面与无障碍体验**：采用梅紫与冷灰语义化主题，支持浅色、深色与跟随系统外观；提供桌面顶部导航与移动端底部导航、可中断弹窗动效与 `prefers-reduced-motion` 支持、键盘焦点回退，以及「银盘刻录机」品牌图标与空状态插画。
- **全规格音视频解析**：支持普通视频、番剧、合集与收藏夹及分享文本链接提取；后端接入 WBI 与 PGC v2 接口，支持 **8K (127)**、**杜比视界 (126)**、**HDR / HDR Vivid (125/129)**、**Hi-Res 无损音频 (30251)**、**杜比全景声 (30250)** 及 AV1 / HEVC / AVC 编码与容器（自动 / MP4 / MKV / FLAC）选择。
- **并发传输与详细进度**：音视频双轨并发与 HTTP `206 Range` 多连接分段下载（设置页可调 1–16 线程与 1–8 并发任务）、CDN 节点优选、SQLite WAL 连接池、单次 FFmpeg 无损混流与元数据写入；下载列表支持展开分轨速度、分片进度、混流倍率与 ETA 详情，支持「仅重试失败项」与安全取消/清理。
- **原生弹幕与高级 ASS 封装**：内置纯 Go 弹幕拉取与 ASS 转换引擎（支持普通滚动/顶部/底部/逆向弹幕、Mode 7 高级定位/路径弹幕及 Mode 9 BAS 脚本弹幕），支持 MKV 无损内嵌 `danmaku` 默认字幕轨或 MP4 外挂同名 `.ass`，并提供弹幕样式设置与网页播放器 `.ass` 导出。
- **桌面运行、跨平台托管与安全边界**：支持系统托盘驻留与 Windows / macOS 用户级登录自启（默认关闭、严格按需开启，自动继承所选端口与数据目录）。本机管理 API 默认仅监听回环地址 `127.0.0.1:8098`，校验 `Host`、`Origin` 与跨站请求头；跨设备访问请在「设置 → 局域网托管」中显式启用**受限局域网根路径 `/` 工作台**（仅绑定所选 RFC1918 私网网卡，含同意会话、CSRF、按会话任务隔离与可撤销单任务恢复凭证；默认主机暂存，可选直传 `4/16/48 MiB` 纯内存缓冲，由主机执行传输；`/claim` 作为跨设备单次领取辅助入口）。

---

## 快速开始与使用

1. 运行构建产物目录中的 `kamiyadown/kamiyadown.exe`（或使用发布目录生成的安装包）。程序在系统托盘运行，默认自动在浏览器打开 `http://127.0.0.1:8098`。如果其他位置的旧版仍在运行，请先退出旧版再启动。
2. 常用启动参数：
   - `--background` / `--headless`：后台或无桌面托盘模式运行服务（关闭浏览器窗口不影响后台下载与合并）
   - `--port <端口>`：指定本机管理服务端口（默认 `8098`，会持久化并在显式开启登录自启时继承）
   - `--data-dir <目录>`：指定数据与日志目录（支持含空格/Unicode 路径，优先覆盖平台默认路径；macOS 默认位于 `~/Library/Application Support/kamiyadown` 与 `~/Library/Logs/kamiyadown`，不写入 `.app`；Windows 默认保持运行目录兼容）
3. 请勿使用 `--host 0.0.0.0` 将本机管理接口直接暴露到局域网。需要从 iPad / 手机 / 其他电脑访问时，请在本机 `http://127.0.0.1:8098` 的「设置 → 局域网托管」中启用受限局域网工作台，并访问所选私网地址的根路径 `/`。详情见 [doc/HOST_SERVICE.md](doc/HOST_SERVICE.md)。
4. 下载记录与配置保存在对应数据目录下的 `data.db` 与所选下载目录；关闭浏览器标签后后台任务会继续执行，可从设置页或托盘菜单安全退出（退出时自动取消进行中的任务）。

---

## 构建与验证入口

构建需要 **Node.js 22.12+**、**npm** 与 **Go 1.25+**（本地离线工具链可放置于 `.tools/go` 等目录，构建脚本会优先使用 `.tools/go/bin/go.exe`）。

### 构建便携版与安装包

```powershell
# 执行前端类型检查与构建、Go 静态检查与测试，并生成 kamiyadown/kamiyadown.exe
.\scripts\build.ps1

# 已有 node_modules 依赖时跳过 npm ci
.\scripts\build.ps1 -SkipInstall
```

> 若 Go 模块下载较慢，可临时设置：`$env:GOPROXY = 'https://goproxy.cn,https://proxy.golang.org,direct'`。

### 自动化验证与资源脚本

```powershell
.\scripts\check-ui.ps1                        # Playwright 界面与交互回归
python .\scripts\check-runtime.py             # 后端运行时与安全边界检查
python .\scripts\check-downloads.py           # 本地合成媒体下载集成检查
node .\scripts\check-frontend-design.mjs kamiyadown
node .\scripts\build-icons.mjs                # 重新导出网页与托盘图标资源
python .\scripts\check-icons.py kamiyadown    # 校验 Windows 内嵌图标资源
```

---

## 目录结构

```text
.
├── README.md                 # 项目说明与快速入口
├── LICENSE                   # 本仓库根许可证（GNU AGPL v3）
├── UPSTREAM.md               # 上游来源与恢复记录
├── MODIFICATIONS.md          # 本地功能演进与修改记录
├── INST.md                   # 初始项目目标备忘
├── doc/                      # 设计、审计、文案与交接文档
│   ├── AUDIT_REPORT.md       # 安全与效率审计报告
│   ├── FRONTEND_DESIGN.md    # 前端视觉与无障碍设计记录
│   ├── MOTION_DESIGN.md      # 动效规范与验证记录
│   ├── ICON_DESIGN.md        # 图标设计与验证记录
│   ├── ART-HANDOFF.md        # 「银盘刻录机」美术资源交接说明
│   ├── COMMON-TEXTS.md       # 通用界面文本审计清单
│   └── HOST_SERVICE.md       # 跨平台后台托管、登录自启与局域网工作台说明
├── scripts/                  # 构建、图标导出、打包与自动校验脚本
└── source/                   # 完整可维护源码
    ├── LICENSE               # 上游 Apache License 2.0 原始许可证
    ├── README.md             # 上游项目原始 README
    ├── branding/             # 图标母版（SVG/PNG）与 Windows 资源配置
    ├── client/               # TypeScript + VanJS + Vite 前端与 Playwright 测试
    ├── server/               # Go + SQLite + FFmpeg 后端与单元测试
    └── installer/            # Windows Setup 与 macOS DMG 打包器源码
```

> 本地运行与构建生成目录（如 `kamiyadown/`、`releases/`、`.tools/`、`.build/`、`.backups/`、`.validation/`、用户数据库 `*.db` 与下载媒体）均已通过 [`.gitignore`](.gitignore) 排除，不纳入版本控制。

---

## 文档索引

- [UPSTREAM.md](UPSTREAM.md) — 上游来源与源码恢复说明
- [MODIFICATIONS.md](MODIFICATIONS.md) — 版本演进与主要改动汇总
- [INST.md](INST.md) — 初始需求与目标说明
- [doc/AUDIT_REPORT.md](doc/AUDIT_REPORT.md) — 安全审计与性能测试记录
- [doc/FRONTEND_DESIGN.md](doc/FRONTEND_DESIGN.md) — 前端重构设计依据（参考 Apple HIG）
- [doc/MOTION_DESIGN.md](doc/MOTION_DESIGN.md) — 动效节奏、可中断性与无障碍验证
- [doc/ICON_DESIGN.md](doc/ICON_DESIGN.md) & [doc/ART-HANDOFF.md](doc/ART-HANDOFF.md) — 图标与美术资源说明
- [doc/COMMON-TEXTS.md](doc/COMMON-TEXTS.md) — 软件通用文案清单
- [doc/HOST_SERVICE.md](doc/HOST_SERVICE.md) — 跨平台后台托管、登录自启与受限局域网工作台说明

---

## 许可证与上游归属

- **本仓库许可**：整体代码与文档采用 **GNU Affero General Public License v3.0 (`AGPL-3.0`)**，全文见根目录 [LICENSE](LICENSE)。
- **上游归属**：衍生自 [iuroc/bilidown](https://github.com/iuroc/bilidown) `v2.1.1`（提交 `feeba0d1aa0e831bdb31d9ae6f201e5117e4e657`），原始 **Apache License 2.0** 文本（`Copyright 2025 iuroc`）完整保留于 [source/LICENSE](source/LICENSE) 及 [UPSTREAM.md](UPSTREAM.md)。
- **第三方组件**：前端与后端依赖的第三方开源组件（包括 Bootstrap、Plyr、VanJS、p-queue、systray、go-qrcode、modernc.org/sqlite、`golang.org/x/sys` 等）均按各自原许可（MIT / BSD-3-Clause / Apache-2.0）保留声明；自启实现参考 Microsoft [Run and RunOnce Registry Keys](https://learn.microsoft.com/en-us/windows/win32/setupapi/run-and-runonce-registry-keys)。
