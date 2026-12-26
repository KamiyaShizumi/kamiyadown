<p align="center">
  <img src="./source/branding/app-icon.svg" width="96" height="96" alt="kamiyadown">
</p>

<h1 align="center">kamiyadown</h1>

<p align="center"><strong>一个在本地运行的哔哩哔哩下载工作台</strong></p>

<p align="center">
  Windows x64 · Linux x64 · macOS arm64 · 统一 GUI + kdown CLI · v2.4.0
</p>

<p align="center">
  <a href="#开始使用">开始使用</a> ·
  <a href="#命令行-kdown">命令行</a> ·
  <a href="#画质音轨和弹幕">画质与弹幕</a> ·
  <a href="#从源码构建">源码构建</a> ·
  <a href="#许可证与致谢">许可证</a>
</p>

kamiyadown 是一个在本机回环地址运行的统一哔哩哔哩下载工作台，同时包含桌面网页界面与 `kdown` 命令行工具。它支持画质与音轨选择、多轨 MKV、可选弹幕与队列管理；所有文件直接保存到本机下载目录。

> **v2.4.0 变更说明**：产品已收束为统一 GUI+CLI 安装包（不再单独发布 CLI ZIP），并已**彻底移除局域网托管、跨设备领取码、暂存/直传及会话同意功能**。旧数据库中的历史本地记录保留，历史局域网记录安全冻结为只读 `legacy_removed`。

## 开始使用

1. **安装或运行。** Windows x64 使用 `kamiyadown-v2.4.0-setup-win-x64.exe`（默认勾选将 `kdown` 加入用户 PATH，仅按归属安全管理；登录自启默认关闭）；Linux x64 使用 `kamiyadown_2.4.0_amd64.deb`；macOS Apple Silicon（arm64）`.pkg` 目前提供 stage 归档与 `scripts/build-macos-pkg.sh`（最终 `.pkg` 打包、签名与公证待原生 macOS 环境完成）。请单独安装外部 FFmpeg（如 `winget install Gyan.FFmpeg` / `sudo apt install ffmpeg` / `brew install ffmpeg`），也可在「设置 → 外部 FFmpeg」中指定路径。默认地址为 <http://127.0.0.1:8098>（严格仅限本机回环）。
2. **登录或公开访问。** 用哔哩哔哩 App 扫码登录；`kdown` 亦支持 `--public` 免登录解析/下载公开许可视频。
3. **选内容和规格。** 在「新建下载」粘贴链接或 BV / EP / SS 号，勾选分集并选择画质、编码、音轨、容器与弹幕。
4. **开始下载。** 所有任务直接写入本机下载目录，在「任务队列」查看进度。

请下载你有权保存的内容。可用画质和音轨以视频及当前账户权限为准。

## 命令行 kdown

`kdown` 与桌面工作台在同一统一安装包内发行，共享下载引擎、登录态和任务队列。在全新终端中直接运行 `kdown` 时，若本机后端尚未启动，`kdown` 会通过跨进程文件锁自动按需拉起受管回环后端（`--managed-local --idle-timeout 120s`）：

```sh
kdown health
kdown auth status
kdown auth login
kdown config set --ffmpeg "路径/ffmpeg"
kdown --public inspect "<公开许可视频BV号>"
kdown --public download "<公开许可视频BV号>" --quality 16 --container mp4 --wait
kdown server status
kdown server stop --yes
```

旧版 `kdown lan ...`、`--lan-server` 与 `--delivery staged|direct` 已显式返回 `FEATURE_REMOVED`（退出码 `2`）。详情见 [docs/CLI.md](docs/CLI.md)。

## 画质、音轨和弹幕

- **音视频。** 视频可选 AVC、HEVC、AV1 等实际返回的编码；画质支持源端提供的 8K、HDR 和杜比视界。Hi-Res 或杜比音轨也须由源视频提供。音视频通常由 FFmpeg 直接封装，保留所选原始流。
- **封装。** 普通视频选自动、MP4 或 MKV。要在一个文件里保留可切换的视频、音频或字幕轨，使用多轨 MKV 和主机暂存或本机保存。仅导出音频时，自动模式按源轨使用 M4A 或 FLAC。
- **弹幕。** 默认关闭。开启后，MKV 可以内嵌 ASS 字幕轨；MP4 则额外保存同名 `.ass` 文件。需要干净画面时，保持关闭即可。

## 从源码构建

使用独立的源码目录。前端需要 Node.js 22.12+ 和 npm，后端需要 Go 1.25+（v2.4.0 发行构建使用 Go 1.27.3），运行时需要外部 [FFmpeg](https://ffmpeg.org/)（绝不随包分发）。

### Windows x64 / PowerShell

先把可用的 `ffmpeg.exe` 放在仓库的 `kamiyadown/bin/ffmpeg.exe`。在仓库根目录运行：

```powershell
.\scripts\build.ps1
.\kamiyadown\kamiyadown.exe
```

脚本安装前端依赖、检查 TypeScript、构建静态资源并运行 Go 检查与测试。首次请使用新目录，避免覆盖正在使用的便携版。修改过 Windows 图标资源时，还需要 LLVM MinGW 的 `x86_64-w64-mingw32-windres`。

### macOS / 原生后台服务

本例使用独立数据目录、18098 端口，以无托盘模式运行。在仓库根目录先确认 `ffmpeg -version` 可用；已安装 Homebrew 的机器可用 `brew install ffmpeg` 安装。然后运行：

```sh
(cd source/client && npm ci && npm run build) &&
mkdir -p .build/mac-dev/static &&
cp -R source/server/static/. .build/mac-dev/static/ &&
(cd source/server && CGO_ENABLED=0 go build -trimpath -o ../../.build/mac-dev/kamiyadown .) &&
.build/mac-dev/kamiyadown --headless --port 18098 --data-dir "$PWD/.build/mac-dev/data"
```

在浏览器打开 <http://127.0.0.1:18098>，回终端按 Ctrl+C 停止服务。仓库也有 [Universal DMG 打包流程](docs/RELEASE.md)，目标为 Apple Silicon 和 Intel。Windows 负责组装中间目录，最终 DMG 在 macOS 或 Linux 生成，以保留可执行权限。已有 macOS 双架构交叉构建记录；实机安装、签名与公证、登录自启和长期运行待单独验收。

## 文档与反馈

| 想了解什么 | 从这里开始 |
| --- | --- |
| 托管、自启、数据目录和中断恢复 | [主机服务说明](docs/HOST_SERVICE.md) |
| 改过什么、来自哪里 | [主要修改](MODIFICATIONS.md) · [上游来源](UPSTREAM.md) |
| 开发和测试 | [开发文档索引及目录说明](docs/README.md) · [前端](source/client/) · [Go 后端](source/server/) · [安装器](source/installer/) |
| 发行构建与校验 | [发行说明](docs/RELEASE.md) · [构建与验证脚本](scripts/) |

反馈问题时，给出版本、操作系统、选择的交付方式，以及屏幕上的错误提示即可。不要附上账号 Cookie、登录二维码、领取码或整份数据库。

## 许可证与致谢

由 **KamiyaShizumi** 维护。项目衍生自 [iuroc/bilidown](https://github.com/iuroc/bilidown) v2.1.1。根目录采用 [GNU AGPL v3](LICENSE)，并保留[上游 Apache License 2.0 原文](source/LICENSE)。FFmpeg 由使用者独立获取，公开候选不随包分发。其他第三方组件沿用各自许可；详情见 [第三方许可说明](THIRD-PARTY-NOTICES.md)。
