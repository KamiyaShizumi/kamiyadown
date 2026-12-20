# 第三方许可说明

- **iuroc/bilidown**：Copyright 2025 iuroc，Apache License 2.0。上游来源见 [UPSTREAM.md](UPSTREAM.md)。仓库中的 `source/LICENSE`、Windows/macOS 发行包中的 `LICENSE-UPSTREAM` 和 GoReleaser 归档中的 `upstream/LICENSE` 为同一份未修改的上游许可。
- **JavaScript 和 Go 依赖**：保留各依赖的原有许可和声明。对应版本记录在 `source/client/package-lock.json` 及各 Go 模块的 `go.mod`、`go.sum` 中；分发所包含的组件时仍须保留其要求的许可文本和版权声明。清单不能替代这些原始声明。
- **FFmpeg**：独立的可执行组件，不受本项目的 AGPL 许可替代。Windows 发行构建若附带 `bin/ffmpeg.exe`，分发前应按该二进制的具体构建选项及所含库核验适用许可，随附必要的许可、归属与对应源码。macOS 安装说明使用用户单独安装的 FFmpeg。参见 [FFmpeg 许可与法律说明](https://ffmpeg.org/legal.html)。
