# 后续真实窗口验收

**本轮未运行以下 GUI 步骤。Mac build host 正在使用时不执行编译或窗口操作，不远控、不安装工具。** 当前仅 Windows 编译、合成无界面检查和前端构建通过。真实双平台功能/界面一致性为 NO PASS。

## 输入与编译

Windows 最新候选见包外 DELIVERY.json 的 Windows_candidate，入口为 KamiyaDown.exe。该文件夹含同版后端、现有 SDK 组件、同一生产前端及本地夹具；不需要安装。候选未启动 GUI，未做真实 WebView2 初始化。

Mac 在新目录解压增量，先核对 SHA256SUMS.txt，再用已有 CLT 执行：

```sh
bash apply-macos-increment.sh /path/to/isolated/verified/KamiyaDown.app
```

默认输入 launcher 散列锁定已有 Mac build host R3 d5b1fa10fea6e0ebb7d0aa6f83d056a611ff522cbdb93ec66acc50f566680f35。若已独立验证 R4，用 SOURCE_LAUNCHER_SHA256 指定该 R4 的真实散列。脚本支持识别 R3/R4 静态基线，先验证 100 项纯 Swift 检查，再双架构编译 GUI、复制为新 R5 app、更新同一前端/夹具并签名。无需先单独运行相同策略检查。输入 app、backend、CLI 和 Info.plist 保持原样。GUI 的双架构编译不能证明输入 backend/CLI 的 Intel 覆盖，应另记录 lipo 架构；本轮不冒称完整 Intel app 已通过。

## 不使用账户的本地夹具

两端均仅在 **KAMIYADOWN_ACCEPTANCE=1 和 --acceptance-fixture 同时设置** 时进入本地组件夹具。使用全新临时 data-dir，不能指向在用目录。同一临时目录可用于第二次启动，验证端口变化后外观仍恢复。

Mac 的人工入口示例，等待用户允许前台后执行：

```sh
profile="$(mktemp -d /tmp/kamiyadown-r5-audit.XXXXXX)"
KAMIYADOWN_ACCEPTANCE=1 ./KamiyaDown.parity-r5.app/Contents/MacOS/kamiyadown --data-dir "$profile" --acceptance-fixture
```

Windows 手动在新候选目录设置本次进程的 KAMIYADOWN_ACCEPTANCE=1，再启动 KamiyaDown.exe --data-dir 一个新的合成目录 --acceptance-fixture。保留原环境值并在验收后恢复；不双击默认入口进行这轮离线验收。WebView2 环境覆盖配置会被拒绝，不能把测试指向真实浏览器 profile。

夹具挂载实际 InputBox、外观/下载目录组件、生产路由，以及一个合成空任务搜索页。它不修改登录状态、不伪造服务端鉴权、不访问账户。JS fetch 和 CSP connect-src 均阻止接口访问，仅加载本地静态文件；点击保存/解析可能显示预期的夹具错误，不能据此声称完整业务 API 已通过。原生健康探测仍只访问自有 loopback 后端。

## 逐项记录

1. 双击/原生入口直接出现自有窗口，无浏览器标签；加载中、错误、重试和关闭状态准确。记录系统版本、架构、候选 SHA、SDK/Runtime 版本及必要截图。
2. 新建下载、任务、设置菜单和对应快捷键，从主窗口及已有自有辅助窗口调用时正确聚焦。Windows WebView 内 Ctrl+N/Ctrl+2/Ctrl+, 不被浏览器控件截走；编辑粘贴保持显式用户操作。
3. 拖入一个 .invalid URL 或纯文本 URL，只填入。已有草稿先确认；取消、重复拖入、切页和迟到回调不覆盖草稿。拒绝文件、文件与文本混合、异常协议、HTML-only 和多 URL。仅使用合成文字及临时小文件。
4. 选择目录时单面板、单目录，支持中文/空格，取消保留字段。选择后不保存、不开始下载。夹具中的保存请求被阻止；实际 API 成功路径本轮仅有模拟回归，需另用合成业务夹具验证。
5. 选择深色/浅色/跟随系统，在同一进程重载页面，确认选择和首次绘制保持；关闭后用同一测试 data-dir 重开，确认临时端口变化时仍恢复。只检查本测试目录 appearance.txt，不读取真实 profile。sessionStorage 被阻止时确认选择仍可应用，记录刷新恢复的实际边界。
6. 点击“导出本地 ASS 样本”后取消原生保存面板，再调用导航快捷键。菜单不应卡在不可用状态。明确接受保存时只保存一份合成 ASS，核对非空。
7. 新文档、返回/前进历史、BFCache、Ctrl/Cmd+R 和页面进程恢复后重新握手；旧文档回复不能填入新页。仍在使用的窗口和生产服务均不能被接管或停止。
8. iframe、辅助窗口、不同端口、额外字段、未知通道与旧文档 ID 拒绝原生目录/外观请求。现有无界面模型通过，真实 WK/Core 事件仍待验证。不要为测试调用真实相机、麦克风或读取真实剪贴板。
9. 关闭主窗口只清理自有后端与窗口；后台正常退出和异常退出提示不同；再开使用同一合成 profile 无锁残留。自启实际写注册表/LaunchAgent 不在此轮 GUI 范围，保留纯命令/模拟存储验证。
10. 真实登录、任务下载/合并、播放、完整字幕导出、系统权限及 VoiceOver/Windows 读屏另行记录。当前不访问真实内容，也不把简化夹具任务页当成完整任务管理验收。

每项填写 PASS/NO PASS、样本类型、复现命令、证据路径与边界。两平台真实窗口未完成前，保持 release_gate=NO PASS，不发布或覆盖安装。
