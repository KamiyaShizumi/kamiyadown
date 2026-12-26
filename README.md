<p align="center">
  <img src="./source/branding/app-icon.svg" width="96" height="96" alt="kamiyadown">
</p>

<h1 align="center">kamiyadown</h1>

<p align="center"><strong>一个在本地运行的哔哩哔哩下载工作台</strong></p>

<p align="center">
  Windows · macOS · CLI · 局域网跨设备交付
</p>

<p align="center">
  <a href="#开始使用">开始使用</a> ·
  <a href="#命令行-kdown">命令行</a> ·
  <a href="#文件存到哪里">交付方式</a> ·
  <a href="#从源码构建">源码构建</a> ·
  <a href="#许可证与致谢">许可证</a>
</p>

kamiyadown 让你在电脑、手机或平板上选择视频画质和音轨，再由一台主机完成下载、封装和排队。它支持多轨 MKV 与可选弹幕，文件既可留在主机，也可保存到正在使用的设备。

## 开始使用

1. **打开工作台。** 在 Windows 上解压完整便携包后运行 `kamiyadown.exe`，保留同目录的 `static/`；先独立安装 FFmpeg 加入 PATH，或将 ffmpeg.exe 放入程序旁的 `bin/`。默认地址是 <http://127.0.0.1:8098>；已配置其他端口时使用自己的端口。手上只有仓库源码？见[构建步骤](#从源码构建)。
2. **在主机上登录。** 用哔哩哔哩 App 扫描页面上的二维码并确认。登录凭据留在主机；同一局域网里的设备不用分别输入账号。
3. **选内容和规格。** 在「新建下载」粘贴链接、分享文本或 BV / EP / SS 号。按需勾选分集，点「下一步：下载设置」，再选画质、编码、音轨和弹幕。能选哪些取决于这个视频和当前账号。
4. **开始下载。** 选好保存位置后点「开始下载」，去「任务队列」看进度。关闭浏览器标签页不影响任务；下载期间请让主机保持运行。

请下载你有权保存的内容。可用画质和音轨以视频及当前账户权限为准。

## 命令行 kdown

和网页共用下载引擎、登录态和任务队列。先启动本机 kamiyadown 服务，再运行：

```sh
kdown health
kdown auth status
kdown auth login
kdown --help
```

首次登录在终端直接显示黑白字符二维码，用哔哩哔哩 App 扫码即可。直接运行 `kdown` 进入交互式菜单，也可在脚本中使用结构化 JSON 响应和 `kdown session` 的 JSONL 会话。

下面的例子先列规格，再预检和下载。将示例文字替换为你有权保存的视频链接或 BV 号：

```sh
kdown inspect "视频链接或 BV 号"
kdown plan "视频链接或 BV 号" --quality 112 --codec hev1 --audio aac --container mp4
kdown download "视频链接或 BV 号" --quality 112 --codec hev1 --audio aac --container mp4 --wait
```

示例选择 1080P+、HEVC、AAC 与 MP4，默认不附弹幕。显式规格不可用时会报错并列出可选项；通过 `--allow-fallback` 明确允许回退。

Windows x64、Linux x64 已完成冻结候选的独立 CLI 验证；Apple Silicon 有 arm64 交叉构建产物，原生 Mac 安装和实际账号扫码仍待验收。[CLI 安装、参数与完整命令](docs/CLI.md)。

## 文件存到哪里

在「设置 → 局域网托管」中开启工作台，同一可信局域网内的设备便可通过浏览器访问。该功能默认关闭；请勿将本机管理接口或领取地址暴露到公网。

| 交付方式 | 适合什么情况 | 要知道的事 |
| --- | --- | --- |
| **主机暂存后保存** | 在 iPad 上选视频，下载好后再拿走 | 成品先在主机暂存；就绪后可保存到当前设备。暂存文件仍有效时支持断点续传。 |
| **直传到当前设备** | 主机不想留一份完整文件 | 主机边取边传；设备需保持连接，中断后重新发起。不支持多轨 MKV。 |
| **仅保留在主机** | 就想把文件存到电脑的下载目录 | 手机仍可发起任务，文件不会自动出现在手机上。 |

**工作台与领取页是两个入口。** 用局域网地址的根路径 `/` 新建、查看自己的任务；已有单次领取码时才用 `/claim` 取件。远端会话不能管理主机账号、自启或下载目录。见[托管与恢复说明](docs/HOST_SERVICE.md)。

## 画质、音轨和弹幕

- **音视频。** 视频可选 AVC、HEVC、AV1 等实际返回的编码；画质支持源端提供的 8K、HDR 和杜比视界。Hi-Res 或杜比音轨也须由源视频提供。音视频通常由 FFmpeg 直接封装，保留所选原始流。
- **封装。** 普通视频选自动、MP4 或 MKV。要在一个文件里保留可切换的视频、音频或字幕轨，使用多轨 MKV 和主机暂存或本机保存。仅导出音频时，自动模式按源轨使用 M4A 或 FLAC。
- **弹幕。** 默认关闭。开启后，MKV 可以内嵌 ASS 字幕轨；MP4 则额外保存同名 `.ass` 文件。需要干净画面时，保持关闭即可。

## 从源码构建

使用独立的源码目录。前端需要 Node.js 22.12+ 和 npm，后端需要 Go 1.25+（完整发行构建需 Go 1.26+），运行时需要 [FFmpeg](https://ffmpeg.org/)。当前源码与历史安装包的功能可能不同；请按所用版本的说明操作。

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
