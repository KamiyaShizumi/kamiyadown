# Bilidown 图标设计

现行图标为 B「银盘刻录机」，资源和接入记录见 [美术资源交接说明](doc/ART-HANDOFF.md)。以下为上一版图标的设计和验证记录。

## 设计计划

图标表现视频保存功能。延续软件的梅紫色，以播放三角与下载箭头构成主体。核心色：梅紫 #844B73、白色 #FFFFFF、浅灰 #F3F4F7、深色 #181A24、浅紫 #EAE2EC。图标主体仅使用前两种颜色，其他颜色用于应用背景与预览。

图标不含文字，避免缩小时出现字母或字形细节。软件现有等线正文与 Bahnschrift 品牌字不变。图形水平居中，给四周保留空间，箭头底部与保存托盘保持明确间距。

```text
方案 A                    方案 B
[视频画面]                [ 播放三角在箭身内 ]
    ↓                            ↓
[下载箭头]                   [保存托盘]
两个符号上下排列             一个主要图形
```

评审：方案 A 会在小尺寸中堆叠轮廓，容易与通用视频下载按钮混淆。采用方案 B：播放三角作为下载箭头内的留空，形成统一图形。使用实色、粗轮廓和少量圆角，不添加文字、渐变、高光或装饰性细节。

SVG 是设计源文件，PNG 与多尺寸 ICO 从同一图形导出。检查 16、20、24、32、40、48、64、128、256 像素；网页品牌、浏览器标签页、Windows EXE 与托盘保持一致。小尺寸优先保留箭头和托盘，实际预览后决定是否进行光学校正。

主要参考 [Apple HIG App icons](https://developer.apple.com/design/human-interface-guidelines/app-icons)：简洁图形、居中主体、跨使用位置一致，并在小尺寸下复核。本软件面向 Windows，ICO 的透明外角与多分辨率资源按 Windows 使用方式导出。

## 实现与验证

图形设计与导出已完成，验证与交付结果如下。

已检查浅色与深色背景下的实尺寸预览。16 像素优先呈现下载箭头，32 像素及以上能够辨认播放三角。保留相同几何形状，未添加小尺寸装饰。页首和登录页面改用同一个 SVG，保持正方形比例。

交付文件：
- `source/branding/app-icon.svg`：可编辑矢量源文件。
- `source/branding/app-icon.png`：1024 像素透明背景 PNG。
- `source/client/public/favicon.ico`：九个尺寸的 Windows ICO，16 至 128 像素使用 32 位 DIB，256 像素使用 PNG。
- `source/client/public/favicon.svg`、`favicon-32x32.png`、`app-icon-512.png`：网页资源。
- `source/server/app_windows.rc`、`app_windows_amd64.syso`：Windows 可执行文件图标资源。

运行 `node scripts/build-icons.mjs` 可从 SVG 重新导出资源，需要已有前端依赖和 Google Chrome。`scripts/build.ps1` 自动校验 Windows 资源和 ICO 的哈希；图标改变时使用 LLVM MinGW windres 更新资源。已有正确的资源对象时可直接构建。当前交付架构为 Windows amd64。

验证包括：9 个 ICO 尺寸与图像格式、3 种 PNG 尺寸、SVG 与源文件一致、发行资源与源文件一致，以及 EXE 中每一张图标的数据与 ICO 完全相同。另调用 Windows API 解码全部尺寸，并从 EXE 提取大小图标。

预览位于 `.validation/icon/preview.png`。浏览器实际界面的截图位于 `.validation/screenshots`。


## 验证与交付结果

- 图标资源 10 项检查通过，其中 Windows 解码覆盖全部 9 个尺寸，EXE 图标提取通过，每个内嵌图标与 ICO 数据逐字节一致。
- TypeScript 类型检查、Vite 生产构建、go vet 和 Go 全包测试通过。
- 31 项前端测试通过，无跳过或重试。
- 16 项文字对比度与 20 组响应式布局检查通过。
- 7 项 Windows 隔离启动检查通过。

已部署到 `bilidown` 发行目录。入口文件 SHA-256 为 `4669a5fb7602b1214f288876690c958f50f410483c4a9f30108d55745808825d`，EXE SHA-256 为 `e464ae978a576c6847c54c54f96dd50e0dee9ee07ae9cdd30b550d34f8126313`。部署前后数据库哈希一致。

证据位于 `.validation/icon/assets.json`、`ui-tests.json`、`ui-test-release.json`、`quality.json`、`runtime-smoke.json`、`deployment.json` 与 `verification.json`。软件已关闭，等待人工审计。
