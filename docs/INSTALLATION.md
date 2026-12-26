# 安装与使用 kamiyadown v2.4.0

v2.4.0 为**统一 GUI + CLI 产品**（不再单独发布 CLI ZIP），**彻底移除局域网托管、领取码、暂存与直传**，仅监听本机回环地址（默认 `http://127.0.0.1:8098`）。所有平台均使用**外部 FFmpeg**，绝不随包内置 FFmpeg 二进制。

## Windows x64

- **Setup 安装包 (`kamiyadown-v2.4.0-setup-win-x64.exe`)**：统一包含 `kamiyadown.exe` 与 `kdown.exe`。
  - 默认勾选「将 `kdown` 命令行加入用户 PATH（推荐）」；仅在安装器实际新增条目时记录归属，卸载时按归属安全移除并保留无关项及原有格式。
  - 「登录后自动启动」默认**关闭**，可随时在安装向导或设置页手动开关。
  - 卸载仅移除安装清单记录的程序文件与自身注册表项，保留用户下载文件、数据库及目录中任何非托管文件。

## Linux x64 (Debian / Ubuntu)

- **Debian 安装包 (`kamiyadown_2.4.0_amd64.deb`)**：安装 `/usr/bin/kamiyadown`、`/usr/bin/kdown`、`/usr/share/kamiyadown/static/`、桌面入口与图标。
- `DEBIAN/control` 声明 `Recommends: ffmpeg`；可通过 `sudo apt install ffmpeg` 安装外部 FFmpeg。
- 默认数据目录遵循 XDG 规范（`~/.local/share/kamiyadown`）。

## macOS Apple Silicon (arm64)

- 当前 Windows 构建环境生成 `kamiyadown-v2.4.0-macos-arm64-pkg-stage.tar.gz`（保留 POSIX `0755`/`0644` 权限与 `Info.plist` / `postinstall` / `Distribution.xml` / `build-macos-pkg.sh`）。
- 最终 `.pkg` 封装（`pkgbuild`/`productbuild`）、Developer ID 签名、公证及原生 macOS 运行验收状态为 **`PENDING_NATIVE_MACOS`**。
- 外部 FFmpeg 可通过 `brew install ffmpeg` 安装。

## 外部 FFmpeg 与自定义路径

未检测到 FFmpeg 时应用仍可正常启动，并在「设置 → 外部 FFmpeg」与 `/api/health` 中明确提示状态与安装命令。也可通过 `kdown config set --ffmpeg <路径>` 或网页设置保存自定义路径。

## 许可与对应源码

根目录采用 **GNU AGPL v3 (`AGPL-3.0-only`)**，并保留上游 `iuroc/bilidown` 的 **Apache License 2.0** 原文与第三方许可清单。完整对应源码 `kamiyadown-v2.4.0-corresponding-source.zip` 与安装包一并独立发布，校验值见随包 `SOURCE-OFFER.txt` 与 `SHA256SUMS.txt`。
