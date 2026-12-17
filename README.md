# kamiyadown (KamiyaShizumi)

已按 frontend-design 技能重新设计全部前端页面。采用横向导航、手机底部导航、封面优先的解析结果、独立的下载速度区域与连续分组设置；保留深色模式、开机自启和下载效率优化。设计记录见 [FRONTEND_DESIGN.md](FRONTEND_DESIGN.md)，最新的 UX、动效与验证记录见 [MOTION_DESIGN.md](MOTION_DESIGN.md)。

## 使用

打开 `kamiyadown/kamiyadown.exe`（或通过 `releases/v2.2.0/kamiyadown-v2.2.0-setup-win-x64.exe` / `releases/v2.2.0/kamiyadown-v2.2.0-setup-macos-universal.dmg` 安装）。程序在系统托盘运行，默认浏览器打开 `http://127.0.0.1:8098`。如果其他位置的旧版仍在运行，先退出旧版，再启动当前版本。

在下载列表可查看每项任务的速度、当前音频或视频轨已下载的大小，以及所有下载任务的总速度。速度以实际收到的字节数采样，约每秒刷新界面；音视频处理阶段单独显示进度。服务器未提供文件大小时显示持续活动的进度条。

设置页支持跟随系统、浅色和深色外观，并保存当前浏览器的选择。开机自启默认关闭，开启后在当前 Windows 用户下次登录时静默驻留托盘，无需管理员权限。移动程序目录后，在新位置重新开启自启。

程序继续使用原有 `kamiyadown/data.db` 和配置的下载目录。关闭网页后，后台程序继续运行；可从设置页或托盘退出。

默认只监听本机。需要局域网访问时，可运行 `kamiyadown.exe --host 0.0.0.0`，通过本机 IP 地址访问。该模式向同一网络提供下载和管理接口，应在受信任的网络使用。开机自启设置仅允许从运行程序的电脑操作。

## 主要改动

- 梅紫与冷灰配色、顶部导航与手机底部导航、离线系统字体、键盘焦点和减少动态效果支持。
- 可中断弹窗、页面与操作反馈、真实进度平滑更新，以及保留任务元素的筛选与搜索。
- 视频、番剧、合集、收藏夹解析，分集选择、画质、编码和下载方式设置。
- 下载列表的状态筛选、搜索、分页、实时速度、播放和删除确认。
- 128 KB 复用缓冲区、HTTP 连接复用、共享 SQLite 连接池和限频状态更新。
- 音视频合并与元数据写入使用一次 FFmpeg 调用，完成后先清理临时轨道，再发布完成状态。
- 下载失败、断流、取消和媒体处理失败会清理临时文件，保留错误记录。
- 播放和打开文件位置按下载记录 ID 校验；所有 API 检查访问地址和来源。
- 资源相对可执行文件定位，重复启动先检查端口，退出时取消正在处理的任务。

具体审计发现、性能数据、测试结果与人工检查范围见 [AUDIT_REPORT.md](AUDIT_REPORT.md)。

## 源码与构建

源码位于 `source/client` 与 `source/server`。前端使用 TypeScript、VanJS、Bootstrap 和 Vite，后端使用 Go、SQLite 和 FFmpeg。

构建需要 Node.js 22.12 或更新版本、npm 和 Go 1.25 或更新版本。本工作区已准备便携式 Go，构建脚本优先使用 `.tools/go/bin/go.exe`。

```powershell
.\scripts\build.ps1
```

已有依赖时可加 `-SkipInstall`。脚本执行 TypeScript 检查、前端生产构建、`go vet ./...` 和全部 Go 测试，再生成 Windows 程序。更新前的程序与静态资源保存在 `.backups`，数据库和下载目录继续保留。

如果 Go 模块下载较慢，可临时设置 `$env:GOPROXY='https://goproxy.cn,https://proxy.golang.org,direct'`。

## 自动验证

```powershell
.\scripts\check-ui.ps1
python .\scripts\check-runtime.py
python .\scripts\check-downloads.py
node .\scripts\check-frontend-design.mjs kamiyadown
```

界面测试使用已安装的 Google Chrome，包含浏览器场景和媒体选择、速度格式测试。下载集成测试使用隔离的程序副本、数据库、本地 HTTP 服务和自制媒体样本，实际调用随包 FFmpeg。运行记录位于 `.validation`，界面截图位于 `.validation/screenshots`。

当前自动测试共 39 项 Go 顶层测试（含子测试 54 项）和 31 项前端测试。全包竞争检测、依赖漏洞扫描和完整下载集成测试的结果见审计报告。

真实账号下载、会员画质与编码兼容性、Windows 登录自启、托盘和资源管理器交互留待人工检查。测试使用模拟的上游接口和本地媒体服务，账号信息及现有下载记录保持原样。

## 设计依据与来源

界面主要参考 Apple HIG 的 [Dark Mode](https://developer.apple.com/design/human-interface-guidelines/dark-mode)、[Settings](https://developer.apple.com/design/human-interface-guidelines/settings)、[Accessibility](https://developer.apple.com/design/human-interface-guidelines/accessibility)、[Progress indicators](https://developer.apple.com/design/human-interface-guidelines/progress-indicators) 和 [Feedback](https://developer.apple.com/design/human-interface-guidelines/feedback)。自启实现参考 Microsoft 的 [Run and RunOnce Registry Keys](https://learn.microsoft.com/en-us/windows/win32/setupapi/run-and-runonce-registry-keys)。

原版源码提交、恢复来源和许可证见 [UPSTREAM.md](UPSTREAM.md)。


## 图标资源

新的软件图标统一用于网页、浏览器标签、Windows 程序和托盘。设计源文件为 `source/branding/app-icon.svg`，另提供 1024 像素 PNG 和含九种尺寸的 ICO。设计与验证记录见 [ICON_DESIGN.md](ICON_DESIGN.md)。

重新导出图标：`node scripts/build-icons.mjs`。构建脚本自动校验 Windows 内嵌资源；修改 ICO 后需要 LLVM MinGW windres。验证发行图标：`python scripts/check-icons.py kamiyadown`。
