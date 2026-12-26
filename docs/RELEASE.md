# 发行准备与构建

本文描述源码构建产物。正式发行前仍须完成二进制和实际设备验收。

## 开发构建

Windows 在独立检出目录中准备 `kamiyadown/bin/ffmpeg.exe` 后运行 `scripts/build.ps1`；macOS 可按[根 README](../README.md)用 Go 和 npm 构建。CLI 可独立编译和用户级安装，见 [CLI](CLI.md)。

## 发行构建（Windows PowerShell）

公开发行默认不附带 FFmpeg，使用者自行获取官方或可信发行者的独立副本。打包使用 Go 1.26.0+（DMG 构建模块要求）、Node/npm 和 Python，先在 `source/client/` 执行 `npm ci --cache ../../.tools/npm-cache`，确保精确依赖源码缓存可用。打包前确认所需 Windows 资源编译器可用。

```powershell
.\scripts\build-release.ps1 -Version '<major.minor.patch>'
```

在独立、干净、已批准提交的 Git 检出目录或选择新版本。脚本会先核验实际二进制内的 Go 模块版本和许可原文，再从准确 Git 树及依赖缓存组装 corresponding-source.zip；无源码包就停止正式打包。脚本使用唯一的 `.build/release-*` staging，不终止运行中的 kamiyadown，不更新正式运行目录；如 `releases/v<version>` 已存在便停止，避免误覆盖历史发行。Windows FFmpeg 不进入公开包；本地开发仍可直接使用已经安装的 FFmpeg。

输出 Windows x64 便携 ZIP、Setup EXE 和独立 Windows x64、macOS arm64、Linux x64 CLI ZIP，并写入 SHA256SUMS、RELEASE-MANIFEST（macos_finalization_required 为 true）。Windows 无法可靠保存 HFS+ 内的 POSIX 可执行权限，因此只在专用 staging 生成 macOS 中间 ZIP，不放进发行物。服务端发行包含免费对应源码 ZIP（网页和 LAN 领取页提供显著入口，无需账号/领取码）；独立 CLI 包附对应源码的同页伴随资产名称及 SHA256。Windows 便携/Setup 含 console 版 `kdown.exe`；其他平台 CLI 使用对应独立包里的用户级安装脚本。该流程不执行 git push、Release 发布或改变仓库可见性。

## 完成 macOS DMG（macOS / Linux）

仅将 Windows 构建生成的中间 stage ZIP 转移到独立目录并解压；也可使用 POSIX 环境通过 `scripts/build-macos-assets.py` 直接组装。最终 DMG 使用 POSIX 主机执行，检查启动程序、安装器与卸载脚本的可执行权限并验证原始许可字节：

```sh
python3 scripts/finalize-macos-dmg.py --stage "<已检验的解压目录>" --out "<新路径>/kamiyadown-setup-macos-universal.dmg"
```

新输出的 SHA256 与实机验收、签名/公证结果由维护者核对后更新发行清单。中间 ZIP 本身不作为发行资产，LATEST.txt 在完整发行验收之前保持不变。

## 发布前清单

- [ ] 对应源码与对象代码可从同一公开发行页免费取得，并确认网页/LAN 的源码入口正常。不将私人 Git 历史、账户数据或 FFmpeg 二进制放入源码包。
- [ ] 所有发布物的根 AGPL 许可、上游 Apache 原文、来源、第三方声明齐全。
- [ ] 确认 minified JS、Go 依赖的完整适用许可、版权归属与对应源码；核对实际二进制和来源。若将来需要随包分发 FFmpeg，须另行审批并核验精确二进制、GPL 许可、全部对应源码和构建材料。
- [ ] Windows Setup 和便携包、macOS Apple Silicon/Intel 的实际安装、卸载、运行及签名/公证/Gatekeeper 检查；用户级自启默认关闭。
- [ ] CLI 安装、帮助、终端二维码、JSON/JSONL、任务与交付、安全写入；验证真实目标设备。确认 CLI 包可用户级安装，不自动改系统 PATH。
- [ ] 拟公开候选的完整 Git 历史/引用、截图、旧 Release 草稿、账户数据与个人路径审查完毕。
- [ ] SHA-256 校验与版本标记一致；发布范围、可见性和最终提交经维护者批准。

旧 GoReleaser 配置保留为兼容资料，未纳入正式发行验收。发行流程以 `scripts/build-release.ps1` 与上述清单为准。
