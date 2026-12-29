# KamiyaDown 2.4.0/R5 双平台原生候选交接

本轮由『不保留可回查对话记录的 Dots 子代理』协调，本地 Codex 会话记录保留。延续原 Windows build host 会话，没有另开 Codex/Work/Cloud 或指派子代理。

## 基线与隔离

源基线为 2.4.0，提交 609d46614de9335e13eb09b520b96bc49160bb45，继续独立 link-drop-r4。R4 ZIP 097eaa5372c3e6e11c933b4a05e5341cd58f4c7b68fad0c385d0aeea2da14861 与原 Main.swift e3618e3311d7de82e036573bb653c297c888810a1ca7ca1e13f5b19cf876484a 已核对。Mac build host 既有证据只证明 R3 原生 ARM64/89 项策略/签名，不能覆盖本 R5。

本轮只写入 `.validation/mac-window-v240/iterations/desktop-parity-r5`，保留 R3/R4 及所有中间输出。R4 162 个文件、原后端 126 个文件、只读 Node 工具 5,312 个文件状态及系统 SDK 摘要核对未变，主 Git 干净。没有触碰在用应用、生产数据、账号、凭据或私人文件，没有安装、推送、合并、提交、部署、发布；没有操作 Mac build host GUI、打开浏览器或启动实际后端服务/真实下载。

采用中央 development.md 2.1.0、toolchain.md 1.0.0、handoff.md 2.1.0、共同界面规范 4.2.1 和资源保留规范。registry 仍为 candidate/read-only-investigation、缺 managed AGENTS.md；按用户本轮明确隔离开发授权续作。沿用已确认图标/CSS，Windows 入口嵌入同一 ICO。原有部门/品牌资源未替换。主要 API/HIG 依据见 PARITY.md。

## 实际实现

- 新 Windows 独立入口：WinForms + 现有 WebView2 Core，复用完整 Web UI 与本地后端；启动就绪需匹配自有 PID、127.0.0.1、版本、协议和 dataDirId。使用独立 profile、默认保留鉴权，拒绝外部 URI scheme，不打开系统浏览器；外部 HTTPS 按既有策略留在自有辅助窗口。
- Windows 目录选择采用用户主动操作的单目录 IFileDialog，取消不保存；支持同一 TS 契约及 Windows 盘符/UNC/Unicode 路径。新增跨平台 transport，Mac WK 消息保留，Windows 只暴露有限请求，使用会话 nonce、文档 ID、主文档/精确 origin 校验。接口不接收文件路径或任意脚本命令。
- Windows 原生菜单及 WebView2 AcceleratorKeyPressed 连接新建下载、任务、设置、返回/重载/缩放。基本编辑键保留，浏览器额外 accelerator 关闭，异步回到 UI 队列后操作控件。共用前端路由、草稿保护和 R4 拖放，取消不影响输入，不自动粘贴/解析/下载。
- Mac 与 Windows 到实际文档提交才重置 ready，修复附件取消导致菜单不可用的状态问题；历史缓存恢复重新握手。Mac 健康探测一次只保留一个请求。明确拒绝相机/麦克风采集请求，未调用真实设备。
- 两端外观选择只在自有数据目录保存固定的 system/light/dark，原子替换、输入校验，避免随机端口导致 localStorage 偏好丢失；普通浏览器保留原存储。失败保留本次显示并给出反馈。
- 交付审计发现两端原生注入值在同一进程内固定，刷新可能恢复旧外观。最终共享前端以受校验的会话值保留本次选择，启动值改变时丢弃旧会话值，HTML 首次绘制使用相同规则。sessionStorage 被阻止时仍可应用并保存原生偏好，但同进程刷新后的选择恢复需实机核对。
- Windows 自启命令指向原生入口、继承显式 data-dir、不固定临时端口；普通服务/CLI 行为保留。只改 Windows 构建文件，Mac 后端仍复用已核验基线。自启文案去掉 Windows 专属文字，退出文案适用于两平台。
- 新本地组件夹具两端同用，挂载真实输入、外观/目录组件、生产路由及合成空任务搜索。接口请求被阻止，账户状态不变；仅在 acceptance 环境和参数同时设置时加载。没有绕过后端鉴权，不能用它声称完整任务/登录已通过。

## 实际验证与证据

PASS：47 项 Node 回归，包含实际组件/生产路由配合模拟 DOM、Windows/Mac transport、拖放、文档恢复、外观存储协议；证据 artifacts/frontend-final-tests.log。TypeScript 与生产/夹具 Vite 构建退出 0，日志为 typecheck-complete.log、build-complete.log、fixture-build-complete.log，最新夹具附带实际外观组件。

最后的外观修复新增 5 项回归，并针对被修改的外观逻辑重验原 2 项，7 项均通过，见 appearance-reload-tests.log 与 appearance-reload-results.json。未重复其它 45 项及原生检查，累计不同检查为 52 项；不宣称全部检查在最终源码上同次运行。新 TypeScript、生产和夹具构建见 typecheck-appearance.log、build-appearance.log、fixture-build-appearance.log。验证脚本输出曾遇到 GBK 编码异常，实际两个测试进程均退出 0，原始日志与 JSON 已保留，修正输出编码后未重复测试。

PASS：Windows 原生 x64 宿主离线编译。实际 KamiyaDown.exe --self-test 63 项检查通过，包括合成子进程 EOF、受限强制退出、协议/路径/来源、外观原子保存；b07 的 shutdown 160 ms、force 118 ms。新增四项快捷键检查通过，证据 windows-host-b08/native-tests.json。最终 b09 仅调整 GUI 回调存活检查和浏览器 accelerator 配置，编译通过，锁定入口/策略源码后复用 63+4 证据，没有重复运行已通过检查。真实 WebView 环境未创建。

回归曾捕获退出通知与 Process.Dispose 竞争，已用单次发布退出结果修复。原失败和中间日志均保留，不作为 PASS 声明。

PASS：Windows 自启纯命令测试与后端离线构建，未读写真实自启注册表值，后端未运行。最终 windows-backend-b03 使用 -buildvcs=false，避免误写外层旧工作树 7a55bf7 的 Git 提交号；以本轮源摘要和补丁追溯。单元测试来源 windows-backend-b02/startup-unit.log，源未变后复用，不重复执行。后端 SHA 在 DELIVERY.json。

PASS：原 R3 的 89 项 Swift 策略/断言原样保留，新增生命周期 7 项与外观 4 项，共 100 项已编写；两个 shell 脚本语法检查通过。此项仅说明原检查保留与脚本语法，不代表 100 项已执行。

**NO PASS**：当前 Windows 没有 Apple SDK，R5 Swift 编译、100 项执行、Mac 组装/签名均未做；Windows WebView2 初始化、两端真实窗口、按键、拖放、面板、媒体权限、完整登录/任务/导出和读屏均未实测。Mac build host 正在使用，未远控或占用前台。候选不能标记为双平台验收通过，见 PARITY.md。

## 产物与接续

Windows 最终候选：`artifacts/windows-candidate-b08`，入口 `KamiyaDown.exe`。以包外 DELIVERY.json 为准。它包含最终 b09 宿主、windows-backend-b03、同一前端和本地夹具、SDK 组件及证据；不覆盖安装。b08 只更新外观修复后的共享资源与夹具，没有重编原生程序或后端。CANDIDATE.json 明确 release_gate=NO PASS。SDK 从已登记的本机 VS BuildTools 组件按摘要复用，未下载；轻量增量 ZIP 不再分发这些第三方 DLL 或大型后端。

小包 `artifacts/kamiyadown-v2.4.0-desktop-parity-r5-b02.zip` 提供 Swift/Windows/前端/Go 增量源码、补丁、共享前端资源、夹具、最小回归源码/记录和 Mac 应用脚本。b02 纳入外观刷新修复、针对性回归，并修正交接命令的重复检查和 JSON 字段名称；原小包保留。全部条目散列在 SHA256SUMS.txt，整包/候选摘要在 DELIVERY.json。业务前端必须用同一构建更新两端，不能分别修改后直接发布。

Mac 在新目录按 ACCEPTANCE.md 先无 GUI 运行 100 项策略与双架构 GUI 编译，再从隔离 R3/R4 app 生成新的 R5；不改旧件、不启动窗口、不安装工具。脚本保持输入 backend/CLI 架构，不冒称 Intel 全包已经验证。真实 GUI 等用户允许前台后，只使用临时 data-dir、非持久 WebView 存储和合成组件夹具；不访问真实账户/媒体/剪贴板，不切换真实自启。

已执行的复跑入口保留在 build-windows.py、build-backend.py、build-frontend.py、stage-windows.py。恢复时先读 latest-build/candidate JSON，核对源摘要，避免覆盖历史目录或重复测试。Windows 构建监测 C 盘 16 GiB 硬停门槛；观测余量约 21.6 GiB，未触发。所有缓存/中间件留在本轮隔离目录，增量包不包含重复缓存。当前没有待收尾的 GUI 或真实服务进程。
