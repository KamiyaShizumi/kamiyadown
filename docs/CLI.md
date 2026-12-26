# kamiyadown CLI (`kdown`) — v2.4.0

`kdown` 与桌面工作台在同一个统一安装包内发行（**不再单独发布 CLI ZIP**），共享下载引擎、登录态与任务队列。

## 本机回环与按需受管后端

- 严格仅连接本机回环地址（默认 `http://127.0.0.1:8098`，或读取 `--data-dir/service-config.json`）。
- 在全新终端中运行 `kdown` 时，若后端尚未运行且未指定 `--server` 与 `--no-autostart`，`kdown` 会通过跨进程文件锁自动拉起受管无托盘回环后端（`--headless --managed-local --host 127.0.0.1 --idle-timeout 120s`），并在空闲后自动退出。
- 常用服务管理命令：
  - `kdown health`
  - `kdown server status`
  - `kdown server start`
  - `kdown server stop --yes`
  - `kdown server quit --yes`

## 常用命令

```sh
kdown auth status
kdown auth login
kdown config set --folder "<下载目录>" --tier fast
kdown config set --ffmpeg "<外部 ffmpeg 路径>"
kdown --public inspect "<公开许可视频BV号>"
kdown --public plan "<公开许可视频BV号>" --quality 16 --container mp4
kdown --public download "<公开许可视频BV号>" --quality 16 --container mp4 --wait
kdown queue list
kdown queue retry --failed
kdown queue export-csv --out "<导出路径>.csv"
kdown session
```

- `--tier` 取值：`normal`（1 路）、`fast`（4 路）、`ultra`（8 路）、`max`（16 路）。
- `--public`：显式免登录公开视频模式（不发送 Cookie 头）。
- `--no-autostart`：禁止自动拉起受管后端。
- **已移除功能**：`kdown lan ...`、`--lan-server` 与 `--delivery staged|direct|lan` 均已彻底移除，显式返回 `FEATURE_REMOVED`（退出码 `2`）。

## 退出码

- `0`：成功
- `1`：业务错误 / 部分失败 / 规格不可用（未传 `--allow-fallback`）
- `2`：参数用法错误 / 已移除功能 (`FEATURE_REMOVED`)
- `3`：需要登录或缺少 `--yes` 确认
- `4`：后端不可达
- `5`：超时或用户取消
