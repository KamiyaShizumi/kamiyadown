# 发行准备与构建 (v2.4.0)

本文描述统一 GUI + CLI 产品（v2.4.0）的构建、校验流程与三平台发布检查清单。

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

## 三平台独立发布检查清单（仅记录已实测事实）

| 平台 | 产物 | 安装 / 升级 / 卸载 / PATH / 静态资源 | 状态 |
|---|---|---|---|
| Windows x64 | `kamiyadown-v2.4.0-setup-win-x64.exe` | 隔离实装、CMD+PowerShell `kdown version`、服务/GUI、API 身份校验、卸载保留数据与非托管文件已通过（R73 冻结审计） | 已实测 |
| Linux amd64 | `kamiyadown_2.4.0_amd64.deb` | `.deb --verify` 与隔离 rootless `dpkg` 安装/覆盖升级/卸载、`kdown version`、数据保留及 `--data-dir` 独立静态资源已通过（R73 冻结审计） | 已实测 |
| macOS arm64 | `kamiyadown-v2.4.0-macos-arm64-pkg-stage.tar.gz` | Stage 结构/POSIX 权限校验及 `scripts/test-macos-postinstall.py` 7 场景 POSIX `sh` 跨平台模拟已覆盖（fresh/upgrade/regular/dir/symlink/dangling/alternate-root `$3`） | `PENDING_NATIVE_MACOS`（原生 `.pkg` 封装、签名、公证与真机运行待做） |

## Go 竞态检测 (`go test -race`)

在 Windows 上使用已授权的现有 `llvm-mingw` 工具链可执行全量 `-race` 检查（无需安装系统软件）：

```powershell
$gccDir = "<.tools>\compiler\llvm-mingw-20261020-ucrt-x86_64\bin"
$env:PATH = "$gccDir;$env:PATH"
$env:CGO_ENABLED = "1"
$env:CC = "$gccDir\x86_64-w64-mingw32-gcc.exe"
Set-Location source\server
go test -race -buildvcs=false -count=1 ./... -timeout 240s
```

## 崩溃临时文件台账说明（R73-F）

- `<DataDir>/temp-artifacts.json` 仅用于记录当前实例创建的临时工作目录/文件以便启动时只读统计孤儿数量与字节（`/api/health` → `data.recovery`）。
- 生产环境**不包含**任何自动清理、递归删除或 `/api/cleanupOrphanTemps` 接口；遗留临时目录/文件一律默认保留供用户手动审查。
- 若台账文件损坏、不可读或非普通文件，初始化 fail-closed 并原样保留文件，在 `data.recovery.ledgerWarning` 返回告警提示，同时不阻塞正常下载。

## macOS `.pkg` 最终化（原生 Apple Silicon）

在真实 macOS 主机解压 `kamiyadown-v2.4.0-macos-arm64-pkg-stage.tar.gz` 并运行：

```sh
./build-macos-pkg.sh
```

随后按需执行 Developer ID 签名与 `notarytool` 公证。未在原生 macOS 完成前，清单保持 `macos_finalization_status: PENDING_NATIVE_MACOS`。
