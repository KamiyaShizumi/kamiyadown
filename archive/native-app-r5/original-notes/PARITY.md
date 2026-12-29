# R5 双平台一致性记录

本记录区分源码/无界面检查与真实窗口验收。当前发行门槛为 **NO PASS**：Windows WebView2 真实窗口与 Mac R5 编译/窗口均未运行。没有发布、部署或覆盖安装。

| 能力 | Windows 候选 | macOS 增量 | 已验证范围 |
|---|---|---|---|
| 页面、样式、图标、业务交互 | 共用生产 static 构建 | 更新为同一 static 构建 | 文件 SHA-256 一致；真实视觉 NO PASS |
| 独立应用窗口 | WinForms + WebView2 Core，可离线编译 | 保留 AppKit + WKWebView | Windows 编译 PASS；Mac R5 编译 NO PASS |
| 新建下载、任务、设置 | Ctrl+N / Ctrl+2 / Ctrl+,，绑定 WebView2 原生按键事件 | Cmd+N / Cmd+2 / Cmd+, | 共享路由逻辑与四项 Windows 快捷键检查 PASS；真实按键 NO PASS |
| 编辑、返回、重载、缩放 | 编辑键保留，Alt+左右返回/前进，Ctrl+R 与缩放 | 原生编辑菜单、Cmd+[ / ]、Cmd+R 与缩放 | 原策略案例及映射检查；窗口投递 NO PASS |
| 拖入链接 | 共用真实输入框与确认逻辑 | 同一实现 | 两端模拟事件、文件/协议拒绝、取消/迟到回复 PASS；真实拖放 NO PASS |
| 下载目录选择 | 单目录 IFileDialog | 单目录 NSOpenPanel | 共用返回值和保存 API；Windows 盘符/UNC/中文路径逻辑 PASS；面板 NO PASS |
| 未保存的输入 | 原共享表单、草稿保护 | 同一实现 | 生产路由/表单方法检查 PASS；系统焦点 NO PASS |
| 外观 | 独立 profile 的 appearance.txt，固定三种值 | 同一格式，原子保存 | Windows 合成目录保存、跨端口恢复、同进程刷新与首帧模拟 PASS；Mac 文件测试/真实视觉待验 |
| 页面历史恢复 | 恢复桥接并重新握手 | 前端重新握手 | 生产桥接/页面恢复模拟 PASS；真实 BFCache NO PASS |
| 附件下载取消后的导航 | 到新文档提交才重置 ready | 同一状态规则 | Windows 状态检查 PASS；新增 Swift 状态断言待执行 |
| 退出与子进程 | 自有 stdin EOF；超时只清理自有 Process | 保留原生命周期 | Windows 真实合成子进程正常/超时退出 PASS；完整服务窗口退出 NO PASS |
| 自启 | 登记当前原生入口，继承测试 profile，不固定临时端口 | 原有原生入口 LaunchAgent 适配 | Windows 纯命令测试 PASS；没有操作真实注册表或 LaunchAgent |
| 文件/ASS 导出与任务管理 | 复用既有 Web UI/API，原生保存对话框 | 同一 Web UI/API，原生保存面板 | 本轮不重复后端旧 smoke；真实导出/播放/任务 UI NO PASS |
| 外部链接与权限 | 外部 HTTPS 留在自有辅助窗口；异常协议阻止；浏览器额外快捷键关闭；摄像/麦克风等请求拒绝 | 保留内嵌路由与严格主 frame 校验，显式拒绝摄像/麦克风 | 同源/来源/请求格式模型和官方 API 核对；真实 WK/Core 事件 NO PASS |

Windows 与 macOS 的系统菜单位置、快捷键修饰键及对话框遵循各自平台习惯。共享 Web UI 使用同一代码、CSS、图标和状态文案；原生标题栏/系统面板的外观与无障碍仍需实机记录。

普通浏览器保留原手写目录和粘贴入口，不安装原生桥接。Windows 新入口是 KamiyaDown.exe，内部的 kamiyadown-service.exe 为受管子进程；不以系统浏览器作为默认操作窗口。LAN 仍移除，FFmpeg 仍由用户提供。

依据：Apple HIG [Menus](https://developer.apple.com/design/human-interface-guidelines/menus)、[Keyboards](https://developer.apple.com/design/human-interface-guidelines/keyboards)、[Drag and drop](https://developer.apple.com/design/human-interface-guidelines/drag-and-drop)；Apple [didCommit](https://developer.apple.com/documentation/webkit/wknavigationdelegate/webview(_:didcommit:)) 和 [媒体权限委托](https://developer.apple.com/documentation/webkit/wkuidelegate/webview(_:requestmediacapturepermissionfor:initiatedbyframe:type:decisionhandler:))；Microsoft [WebMessageReceived](https://learn.microsoft.com/en-us/dotnet/api/microsoft.web.webview2.core.corewebview2.webmessagereceived)、[ContentLoading](https://learn.microsoft.com/en-us/dotnet/api/microsoft.web.webview2.core.corewebview2.contentloading)。
