# 本机服务与数据目录 (v2.4.0)

v2.4.0 为**纯本机回环桌面与命令行服务**：

- **仅限回环监听**：`--host` 仅接受 `127.0.0.1`、`::1` 或 `localhost`；任何通配地址（`0.0.0.0`、`::`）或局域网 IP 均会被拒绝。
- **彻底移除局域网托管**：不再启动 LAN 监听端口，不包含领取码、设备发现、暂存或直传传输路径。
- **数据目录与历史迁移**：
  - Windows 默认保持程序目录（`--data-dir` 优先）。
  - Linux `/usr/bin/kamiyadown` 默认遵循 XDG 规范（`~/.local/share/kamiyadown`）。
  - macOS `.app` 包默认使用 `~/Library/Application Support/kamiyadown` 与 `~/Library/Logs/kamiyadown`，绝不写入 `.app` 内部。
  - 从旧版 R71/R72 数据库升级时，历史 `done` 本地记录与文件完整保留；历史 `staged`/`direct`/`lan` 行会以幂等方式非破坏冻结为 `status = 'error'`、`stage_status = 'legacy_removed'`。
- **外部 FFmpeg**：不内置 FFmpeg，应用启动时不因缺少 FFmpeg 而崩溃；可通过系统 PATH、常见外部安装位置或「设置 → 外部 FFmpeg」/ `kdown config set --ffmpeg` 指定路径。
- **登录后自启**：默认关闭，仅在用户显式启用时注册。
