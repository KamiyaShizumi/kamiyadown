# 发行准备与构建 (v2.4.0)

本文描述统一 GUI + CLI 产品（v2.4.0）的构建与校验流程。

## 发行构建（Windows PowerShell）

公开构建使用**外部 FFmpeg**（禁止随包捆绑 FFmpeg），**不再构建独立 CLI ZIP**，并将 `kamiyadown-v2.4.0-corresponding-source.zip` 作为**独立伴随资产**放在安装包旁（不嵌入 `static/`）。当前构建工具链为 Go 1.27.3（已收录于 `third_party/manifest.json`）、Node.js/npm 与 Python 3。

```powershell
.\scripts\build-release.ps1 `
  -OutDir "<独立输出目录>" `
  -GoBin "<go.exe 路径>" `
  -GoModCache "<go-mod 缓存>" `
  -NpmCache "<npm 缓存>"
```

脚本仅产出三个统一安装包及外部对应源码归档：
- `kamiyadown-v2.4.0-setup-win-x64.exe`（Windows x64 统一安装器，含 `kamiyadown.exe` + `kdown.exe`）
- `kamiyadown_2.4.0_amd64.deb`（Linux amd64 Debian/Ubuntu 统一包，纯 Python 构建并校验）
- `kamiyadown-v2.4.0-macos-arm64-pkg-stage.tar.gz`（macOS Apple Silicon `.pkg` stage，`PENDING_NATIVE_MACOS`）
- `kamiyadown-v2.4.0-corresponding-source.zip`（外部对应源码归档，按准确干净 Git 树与校验后的依赖缓存生成）
- `SHA256SUMS.txt` 与 `RELEASE-MANIFEST.json`

## macOS `.pkg` 最终化（原生 Apple Silicon）

在真实 macOS 主机解压 `kamiyadown-v2.4.0-macos-arm64-pkg-stage.tar.gz` 并运行：

```sh
./build-macos-pkg.sh
```

随后按需执行 Developer ID 签名与 `notarytool` 公证。未在原生 macOS 完成前，清单保持 `macos_finalization_status: PENDING_NATIVE_MACOS`。
