# 美术资源交接说明

2026-12-01 已选定并接入 B「银盘刻录机」。千禧年拟物风格采用虹彩光盘、银色光驱和立体下载箭头。原品牌资源备份保存在 `.backups/removed-art-20261201/`，接入前的占位资源备份保存在 `.backups/art-before-y2k-b-20261201/`。

## 1. 应用图标

图标源文件为 `source/branding/app-icon.svg`，viewBox 为 `0 0 128 128`。修改后依次运行以下命令导出网页和 Windows 资源。

```powershell
node scripts/build-icons.mjs
powershell -ExecutionPolicy Bypass -File scripts/build-windows-icon.ps1
```

- `source/branding/app-icon.png`，1024 × 1024 PNG。
- `source/client/public/` 下的 `favicon.svg`、`favicon-32x32.png`、`app-icon-512.png` 和 `favicon.ico`。ICO 含 16、20、24、32、40、48、64、128、256 像素。
- `source/server/app_windows_amd64.syso` 和 `source/branding/windows-resource.json`。Windows 资源沿用 `KamiyaShizumi` 版本信息。
- macOS 打包流程通过 `scripts/build-macos-assets.py` 从母版 PNG 生成 `AppIcon.icns`。

## 2. 空状态插画

- `source/client/public/art/empty-parse.svg` 用于视频解析空状态。
- `source/client/public/art/empty-download.svg` 用于下载列表空状态和筛选无结果。
- `source/client/src/icons.ts` 的 `ArchiveArt` 以装饰性图片加载两张 SVG。插画通过页面 `color-scheme` 跟随外观，桌面与手机沿用原插画尺寸。

基础功能图标和第三方播放器图标继续沿用现有资源。接入基于本地交接快照，当前工作目录缺少可读取的 Git 元数据。

## 3. 接入验证

TypeScript 检查和 Vite 生产构建通过。使用生产构建产物和模拟数据验证视频解析、下载列表、桌面、手机及浅色和深色共 8 组组合。Windows 验证副本的 9 档内嵌图标与 ICO 逐字节一致，Windows 可解码并提取。已从当前母版 PNG 重新导出 macOS ICNS，导出结果与选稿一致。实际 macOS 安装包与 Dock 显示待发行时检查。

