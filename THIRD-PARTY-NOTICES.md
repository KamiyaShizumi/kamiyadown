# 第三方许可说明

- **iuroc/bilidown**：Copyright 2025 iuroc，Apache License 2.0。上游来源见 [UPSTREAM.md](UPSTREAM.md)。仓库中的 `source/LICENSE`、Windows/macOS 发行包中的 `LICENSE-UPSTREAM` 和 GoReleaser 归档中的 `upstream/LICENSE` 为同一份未修改的上游许可。
- **JavaScript 和 Go 依赖**：保留各依赖的原有许可和声明。对应版本记录在 `source/client/package-lock.json` 及各 Go 模块的 `go.mod`、`go.sum` 中；分发所包含的组件时仍须保留其要求的许可文本和版权声明。清单不能替代这些原始声明。
- **FFmpeg**：独立的可执行组件，不受本项目的 AGPL 许可替代。Windows 发行构建若附带 `bin/ffmpeg.exe`，分发前应按该二进制的具体构建选项及所含库核验适用许可，随附必要的许可、归属与对应源码。macOS 安装说明使用用户单独安装的 FFmpeg。参见 [FFmpeg 许可与法律说明](https://ffmpeg.org/legal.html)。


- 附带依赖的原始许可文件与对应源码/来源必须和同一版本产物一起核验。未完成核验时，发行候选保持私有。


- **当前已核实的依赖原始文本**：请查阅 [third_party/manifest.json](third_party/manifest.json) 与相邻 licenses 目录。清单按实际 Go 二进制模块版本、npm 锁文件和前端生产模块图记录来源、哈希、原始许可、NOTICE 与 PATENTS。构建辅助工具和运行时依赖分别标明；没有许可的源码不应自行补造。
- **Go / SQLite**：Go 标准库与现代 Go 封装的 SQLite 依赖使用随模块保存的 BSD 类许可或各自其他许可；不以 SQLite C 核心的 public domain 声明替代 Go 包和其他库的原始版权材料。
- **Plyr 图标资源**：现用的 source/client/src/assets/plyr.svg 与锁定 Plyr npm 包发行的 dist/plyr.svg 字节一致，保留其 MIT 原始文本。
- **FFmpeg**：v2.4.0 统一发行包绝不捆绑未经完整对应源码/许可核验的 FFmpeg 二进制，而由使用者独立安装（Windows/macOS/Linux 均可在「设置 → 外部 FFmpeg」或 `kdown config set --ffmpeg` 指定路径）。本机已有程序与本地验证方式不受影响。
- **Go 工具链（v2.4.0 构建）**：已收录 `go1.27.3` 的原始 `LICENSE` 与 `PATENTS` 至 `third_party/licenses/go-toolchain/go1.27.3/` 并登记于 `third_party/manifest.json`。
- **修改声明**：精确上游 commit 的改动文件列表及对应声明见 [source/UPSTREAM-MODIFICATIONS.md](source/UPSTREAM-MODIFICATIONS.md)。Setup/归档公开之前仍须检查附带材料与实际构建相符。
