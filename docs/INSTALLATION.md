# 安装与使用 kamiyadown v2.4.0

v2.4.0 为**统一 GUI + CLI 产品**（不再单独发布 CLI ZIP），**彻底移除局域网托管、领取码、暂存与直传**，仅监听本机回环地址（默认 `http://127.0.0.1:8098`）。所有平台均使用**外部 FFmpeg**，绝不随包内置 FFmpeg 二进制。

## Windows x64

- **安装 (`kamiyadown-v2.4.0-setup-win-x64.exe`)**：统一包含 `kamiyadown.exe` 与 `kdown.exe`。
  - 默认勾选「将 `kdown` 命令行加入用户 PATH（推荐）」；仅在安装器实际新增条目时记录归属，保留无关 PATH 项及原有格式。
  - 「登录后自动启动」默认**关闭**，可随时在安装向导或设置页手动开关。
- **验证 `kdown` PATH**：
  - CMD：`where kdown`、`kdown version`
  - PowerShell：`Get-Command kdown`、`kdown version`
- **升级**：运行新版本 Setup EXE 原地覆盖安装，保留已有数据库、下载目录与非托管文件；PATH 归属按安装记录维持不重复。
- **卸载**：仅移除安装清单记录的程序文件与自身注册表项；若安装器曾新增用户 PATH 条目，则按归属安全移除。用户下载文件、数据库及目录中任何非托管文件均会保留。
- **外部 FFmpeg**：可通过 `winget install Gyan.FFmpeg` 安装，或在网页「设置 → FFmpeg」/ `kdown config set --ffmpeg <路径>` 指定。

## Linux x64 (Debian / Ubuntu)

- **安装 (`kamiyadown_2.4.0_amd64.deb`)**：
  ```sh
  sudo apt install ./kamiyadown_2.4.0_amd64.deb
  ```
  安装 `/usr/bin/kamiyadown`、`/usr/bin/kdown`、`/usr/share/kamiyadown/static/`、桌面入口与图标。
- **验证 `kdown`**：`which kdown`、`kdown version`。
- **升级 / 卸载**：
  - 升级：再次执行 `sudo apt install ./kamiyadown_<新版本>_amd64.deb`。
  - 卸载：`sudo apt remove kamiyadown`（保留用户数据 `~/.local/share/kamiyadown` 与下载文件）。
- **外部 FFmpeg**：`DEBIAN/control` 声明 `Recommends: ffmpeg`；可通过 `sudo apt install ffmpeg` 安装。

## macOS Apple Silicon (arm64)

> **状态声明：`PENDING_NATIVE_MACOS`**。当前 Windows 构建环境仅生成 `kamiyadown-v2.4.0-macos-arm64-pkg-stage.tar.gz`（含 POSIX `0755`/`0644` 权限与 `Info.plist`、`scripts/postinstall`、`Distribution.xml`、`build-macos-pkg.sh`），尚未在原生 macOS 完成 `.pkg` 封装、Developer ID 签名、公证及真机运行验收。

- **安全 `kdown` 链接策略（`scripts/postinstall`）**：
  - 正确尊重 `.pkg` 目标卷参数 `$3`，不修改 `.zshrc` / `.bash_profile` / `.profile` / `/etc/paths`。
  - 仅在 `<目标卷>/usr/local/bin/kdown` **不存在**时创建符号链接指向 `/Applications/kamiyadown.app/Contents/MacOS/kdown`。
  - 若已是本应用目标的自有符号链接，升级时保持幂等。
  - 若已存在普通文件、目录或第三方符号链接（包括悬空/dangling 符号链接），安装器**绝不覆盖或删除**，仅在 stderr 输出警告并提示直接调用路径 `/Applications/kamiyadown.app/Contents/MacOS/kdown`。
- **安全卸载命令（仅移除匹配的自有符号链接）**：
  ```sh
  TARGET="/Applications/kamiyadown.app/Contents/MacOS/kdown"
  LINK="/usr/local/bin/kdown"
  if [ -L "$LINK" ] && [ "$(readlink "$LINK")" = "$TARGET" ]; then
    sudo rm "$LINK"
  fi
  sudo rm -rf /Applications/kamiyadown.app
  ```
  以上操作保留用户数据 `~/Library/Application Support/kamiyadown` 与下载目录 `~/Downloads/kamiyadown`。
- **外部 FFmpeg**：可通过 `brew install ffmpeg` 安装。

## 外部 FFmpeg 与自定义路径

未检测到 FFmpeg 时应用仍可正常启动，并在「设置 → 外部 FFmpeg」与 `/api/health` 中明确提示状态与安装命令。也可通过 `kdown config set --ffmpeg <路径>` 或网页设置保存自定义路径。

## 崩溃临时文件台账与手动恢复

应用在 `<DataDir>/temp-artifacts.json` 中仅作**只读崩溃孤儿报告**，在 `/api/health` 的 `data.recovery` 字段中提供 `orphanTempCount`、`orphanTempBytes` 与 `ledgerWarning`：

- 正常结束的任务仅清理本次执行自身创建的临时目录/文件。
- 异常中断遗留的临时目录/文件**默认全部保留**，生产环境不提供自动清理或递归删除接口；如需释放空间，请人工核对后手动删除。
- 若 `temp-artifacts.json` 损坏或不可读，程序会进入 fail-closed 降级模式：原样保留损坏文件、禁用台账写入并在 `/api/health` 显示 `ledgerWarning`；下载本身仍可安全继续。如需恢复台账记录，请退出程序后手动检查或移走 `temp-artifacts.json` 再重启。

## 许可与对应源码

根目录采用 **GNU AGPL v3 (`AGPL-3.0-only`)**，并保留上游 `iuroc/bilidown` 的 **Apache License 2.0** 原文与第三方许可清单。完整对应源码 `kamiyadown-v2.4.0-corresponding-source.zip` 与安装包一并独立发布，校验值见随包 `SOURCE-OFFER.txt` 与 `SHA256SUMS.txt`。
