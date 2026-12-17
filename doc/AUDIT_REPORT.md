# Bilidown 审计与验证记录

后续前端重构的设计见 [FRONTEND_DESIGN.md](FRONTEND_DESIGN.md)，最新 UX、动效与验证记录见 [MOTION_DESIGN.md](MOTION_DESIGN.md)。本文件保留此前代码效率与下载功能审计记录。

日期：2026-10-22。范围：当前工作区的前后端源码、Windows 发行包、随包 FFmpeg、依赖和测试。源码基于上游提交 feeba0d1aa0e831bdb31d9ae6f201e5117e4e657。

## 下载速度

下载列表显示每项任务的实时速度与当前媒体轨道的已接收大小，顶部汇总所有下载任务的速度，汇总值独立于筛选和搜索。后端按真实写入字节数每 250 ms 采样并平滑，界面下载期间约每秒更新。完成、失败、等待合并和合并阶段的网络速度归零，超过 3 秒没有更新的采样归零。

未知文件大小时显示持续活动的进度条，移除 `aria-valuenow`，避免向辅助技术报告无效百分比。已在桌面和 390 px 宽度下检查深色模式、速度布局和横向溢出。

## 已修复的问题

| 问题 | 修改与影响 |
| --- | --- |
| 每 1 KB 写文件并锁定全局状态 | 128 KB 复用缓冲区，250 ms 更新任务状态，任务各自加锁 |
| HTTP 请求反复创建连接，部分响应体未关闭 | 共享有界连接池，关闭所有 API 和媒体响应体，区分 API 超时与媒体空闲超时 |
| 状态更新与 JSON 序列化存在竞争 | 锁定后生成快照，清除签名下载地址，限制已结束任务的内存历史 |
| 每个请求重开数据库，事务和查询错误被忽略 | 单连接池、每个连接的 busy_timeout、查询资源释放、批量事务和错误返回 |
| 合并后再完整处理一次文件以写元数据 | 合并、单轨封装和元数据写入合为一次 FFmpeg 调用 |
| 断流或失败留下临时文件，媒体子进程可能未回收 | 校验状态码和长度，以临时文件完成后发布，取消时关闭连接和进程并清理 |
| 完成状态早于输入轨道清理 | 在发布已完成状态前清理中间文件 |
| 任意路径参数可以读取本机文件 | 播放和文件位置接口改用任务 ID，验证已完成记录、目录边界和常规文件 |
| API 默认暴露到所有网卡，缺少统一来源检查 | 默认绑定 127.0.0.1，校验 Host、Origin 和跨站标记 |
| 音频选择排序原数组，缺少音轨时下载按钮无法恢复 | 单次遍历选择媒体，按下载方式取所需轨道，捕获同步异常并恢复控件 |
| 下载列表反复逐项搜索与无效轮询 | ID 索引更新，下载时 1 秒、空闲时 5 秒轮询，页面隐藏或离开后停止 |
| 依赖扫描发现旧版 Vite/esbuild 与 x/sys 漏洞 | 升级 Vite 至 8.3.5、x/sys 至 0.44.0，更新锁文件和 Go 构建要求 |

主要实现位于 `source/server/task`、`source/server/bilibili`、`source/server/util/db.go`、`source/server/router`、`source/client/src/task` 和 `source/client/src/work/media.ts`。

## 性能实测

同机、同一 16 MiB 样本、实际文件写入、每种方案 3 轮，比较原来 1 KB 写入与逐块加锁的实现，以及当前复用 128 KB 缓冲区与限频状态更新的实现。

| 指标，中位数 | 原实现 | 当前实现 |
| --- | ---: | ---: |
| 每次复制耗时 | 111.38 ms | 9.43 ms |
| 本地复制吞吐 | 150.63 MB/s | 1779.77 MB/s |

本地复制吞吐约为原来的 11.8 倍。该基准包含操作系统文件缓存，不执行强制落盘；测量的是复制路径效率。实际互联网下载速度还取决于网络、服务器和磁盘。一次写入元数据减少了完整媒体文件的重复读写。

原始记录：`.validation/benchmark.txt`；可复现基准：`source/server/task/benchmark_test.go`。

## 自动验证结果

| 检查 | 结果 |
| --- | --- |
| TypeScript 类型检查、Vite 生产构建 | 通过 |
| `go vet ./...` | 通过 |
| 全部 Go 测试 | 39 项顶层测试通过，计入子测试共 54 项 |
| Go 竞争检测 | 全部包通过，最终任务清理修改后再次检测 task 包 |
| 前端测试 | 17 项通过，其中 12 项浏览器场景、5 项媒体选择与速度格式测试 |
| 真实 Windows 程序启动检查 | 7 项通过，包含异工作目录、启动项写入限制和重复启动保护 |
| 真实 HTTP 下载与随包 FFmpeg 集成 | 11 项检查通过，6 项下载样本及退出取消验证 |
| `npm audit` | 0 项已知漏洞 |
| `govulncheck` | 未报告可达漏洞 |

Go 单元测试语句覆盖率为 41.4%，task 包为 60.4%。覆盖率来自 Go 单元测试，不包含独立进程运行的下载集成测试。自动测试覆盖正常流程、未知长度、空响应、403、503、206、断流、磁盘写入失败、取消、并发快照、事务回滚、非法路径和来源、重复启动、媒体模式与错误恢复。

真实下载集成使用隔离的程序副本和 SQLite 数据库，通过本地限速 HTTP 服务创建合并、音频、视频、未知长度、断流和拒绝访问任务；验证实际速度、结果文件、播放接口、退出响应和清理。随包 FFmpeg 实际处理 MP4、AAC 和 FLAC 样本，独立解码器复核输出。样本均为自行生成的图像和音调。

证据位于 `.validation/go-tests.jsonl`、`coverage.out`、`race-tests.txt`、`race-task-final.txt`、`frontend-redesign/before/ui-tests.json`、`runtime-smoke.json`、`download-integration.json`、`npm-audit.json` 和 `govulncheck.json`。当时的截图保存在 `.validation/frontend-redesign/before/screenshots`。

## 数据、兼容性与人工检查

工作区既有 `bilidown/data.db` 的 SHA-256 与审计前一致，自动测试使用隔离目录。审计前源码快照位于 `.backups/audit-20261022-before/source.zip`，历次程序和静态资源备份位于 `.backups/bilidown-*`。源码差异见 [.validation/source-diff.patch](../.validation/source-diff.patch)，交付文件校验与各项结果汇总见 [.validation/release-verification.json](../.validation/release-verification.json)。

文件访问接口现在使用 `/api/downloadVideo?id=记录编号` 和 `/api/showFile?id=记录编号`。自行编写的旧版路径参数调用需要相应更新。构建要求更新为 Go 1.25 及以上。默认只允许本机访问，需要局域网访问时显式设置 `--host 0.0.0.0`。

人工检查范围：真实 Bilibili 账号登录及下载、番剧/收藏夹的在线接口变化、会员画质和不同编码的播放器兼容性、实际 Windows 登录自启、托盘菜单和资源管理器定位。自动测试未使用真实账号进行下载，也未重启 Windows。请在人工审计时检查上述系统和账号相关行为。

已于 2026-10-22 12:03（北京时间）关闭原来运行的 Bilidown，全部隔离实例也已退出，剩余 Bilidown 进程为 0。退出记录见 `.validation/shutdown.json`。软件保持关闭，等待人工审计。

## 复现

```powershell
.\scripts\build.ps1 -SkipInstall
.\scripts\check-ui.ps1
python .\scripts\check-runtime.py
python .\scripts\check-downloads.py
```

Go 竞争检测需要 C 编译器；本次使用工作区内的 LLVM-MinGW、Go 1.27.3 和 Chrome。依赖扫描使用 npm audit 与 govulncheck 1.9.0。工作区 `.tools` 保存本次工具及缓存。

界面状态与反馈主要参考 [Apple HIG Progress indicators](https://developer.apple.com/design/human-interface-guidelines/progress-indicators)、[Feedback](https://developer.apple.com/design/human-interface-guidelines/feedback) 和 [Accessibility](https://developer.apple.com/design/human-interface-guidelines/accessibility)。

