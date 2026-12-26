# 文档与目录

| 文档 | 用途 |
| --- | --- |
| [CLI](CLI.md) | 安装 kdown、命令、交互二维码与自动化协议 |
| [主机与局域网](HOST_SERVICE.md) | 服务生命周期、自启、交付方式、恢复与权限边界 |
| [安装包使用](INSTALLATION.md) · [发行构建](RELEASE.md) | 打包、许可、校验与二进制发布前验收 |
| [界面](design/FRONTEND_DESIGN.md) · [动效](design/MOTION_DESIGN.md) · [图标](design/ICON_DESIGN.md) · [美术交接](design/ART-HANDOFF.md) · [文案](design/COMMON-TEXTS.md) | 视觉语言与历史设计决策 |
| [审计报告](development/AUDIT_REPORT.md) · [传输基准](development/benchmarks/r67-range-concurrency/REPORT.md) | 历史验证和可复现测量记录 |
| [初始目标](history/INST.md) | 项目演进的历史随记 |

仓库结构：

- `docs/`：使用与维护文档；历史测量、设计依据及早期目标分别置于 `development/`、`design/`、`history/`。
- `source/client/`：TypeScript + VanJS 前端及 Playwright 测试。
- `source/server/`：Go 服务、任务持久化、传输与封装；`cmd/kdown/` 是 CLI 入口，`cli/` 是 CLI 实现与测试。
- `source/branding/`：现用品牌母版及构建资源；`source/installer/`：Windows、macOS 安装器源码。
- `scripts/`：构建、验证和用户级 CLI 安装工具；`scripts/lib/`：共享构建辅助函数。
- `kamiyadown/`、`.build/`、`.tools/`、`.validation/`、`releases/`：本机运行或生成目录，不进入版本控制。
- 根目录保留 [README](../README.md)、[许可](../LICENSE)、[上游来源](../UPSTREAM.md)、[变更记录](../MODIFICATIONS.md) 和 [第三方许可说明](../THIRD-PARTY-NOTICES.md)。

开发路径、运行数据库、UI 路由及安装机制保持既有兼容性。历史记录可能描述旧版本；当前功能以根 README 与相应代码为准。
