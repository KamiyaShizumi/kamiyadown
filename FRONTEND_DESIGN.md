# Bilidown 前端重新设计

## 产品与主要任务

Bilidown 是本地视频下载工具。用户从一个哔哩哔哩链接开始，选择分集和媒体格式，观察传输进度，再管理保存在电脑上的文件。界面围绕链接、视频封面、传输状态和文件操作组织。

## 设计方案与复核

比较了两种布局。

```text
方案 A：固定侧栏
[导航] [标题                      ]
[    ] [输入卡片                  ]
[    ] [信息卡片] [数据卡片] [设置]

方案 B：横向工具栏与内容主区，采用
[bilidown] [视频解析 下载列表 设置] [账号]
[页面标题                            ]
[链接输入和解析操作                    ]
[视频封面       标题、发布者、媒体信息    ]
[分集列表                  选择并下载   ]
```

方案 A 的侧栏与重复卡片接近通用后台模板。方案 B 将更多空间交给横向视频封面和下载内容，符合本地媒体工具的任务。复核后去掉独立统计卡片、装饰性渐变、编号引导和无作用标签。只在品牌标记与视频图形中使用鲜明造型，其余区域采用清晰的对齐、留白和分组。

## 颜色

- 冷灰白 `#F3F4F7`：页面背景。
- 纯白 `#FFFFFF`：主要内容区域。
- 深紫灰 `#25253A`：主要文字。
- 梅紫 `#844B73`：主要操作、当前导航、进度。
- 浅紫灰 `#EAE2EC`：选中背景与安静的辅助区域。
- 松绿 `#2E7262`：成功状态。

深色采用蓝紫灰背景 `#181A24`、内容背景 `#222532`、浅色文字 `#F2F2F7` 和浅梅紫操作色 `#DBA5C6`。状态同时通过文字与图标表达。

## 字体

中文优先使用 Windows 已安装的等线，回退到微软雅黑 UI 和系统中文字体。品牌与速度数字采用 Windows 的 Bahnschrift，回退到系统无衬线字体。正文 16 px，辅助文字 14 px，页面标题 32 至 40 px。保留中文自然字距，速度数字使用等宽数字特性。字体离线可用。

## 布局与交互

所有内容左对齐，主要区域最大宽度 1200 px。桌面使用顶部导航，手机使用底部导航并留出安全区。视频解析按输入、媒体信息、分集、下载选项展开。下载列表使用连续内容行，封面、状态、速度与操作各有固定位置。设置采用单个连续区域和分组标题。下载选项采用媒体列表与格式设置的双栏布局，手机端自然排列。

键盘焦点清晰，主要控件至少 44 px 高，支持 320 px 窄屏、文字放大、减少动态效果和高对比度。对话框提供明确标题、关闭操作、焦点返回与错误恢复。只有真实进度使用确定百分比。

## 范围

重新实现导航、解析与分集、下载列表、登录、设置、错误页、下载选项、播放器、确认对话框和反馈样式。保留后端接口、已完成的下载效率优化和数据兼容性。移除 Bootstrap 全局样式和网格工具类，保留已验证的对话框行为。

## 参考

以 Apple HIG [Navigation and search](https://developer.apple.com/design/human-interface-guidelines/navigation-and-search)、[Toolbars](https://developer.apple.com/design/human-interface-guidelines/toolbars)、[Typography](https://developer.apple.com/design/human-interface-guidelines/typography)、[Progress indicators](https://developer.apple.com/design/human-interface-guidelines/progress-indicators) 和 [Accessibility](https://developer.apple.com/design/human-interface-guidelines/accessibility) 为主要依据。设计方案已在实施前按 frontend-design 技能复核。

## 实现与截图复核

已重新设计导航、链接输入、视频封面与信息、分集选择、下载列表、登录、设置、连接错误、下载选项、播放器、确认对话框和成功反馈。所有页面使用统一的浅色与深色规则。媒体库与账号数据继续使用原有接口。

截图复核后做了以下调整：手机端的添加操作改为带无障碍名称的加号按钮；下载速度与文件大小从元数据中独立显示；移除进行中任务的空操作区；导航支持文字放大后的换行；下载选项根据保存方式禁用不适用的设置；导航更新保留键盘焦点；对话框关闭后焦点返回触发按钮；修复连接错误页重试和播放器关闭后的资源释放。

播放器的播放、暂停、进度、音量、设置和全屏等控件已采用中文文案。界面字体均使用本机已有字体，不加载网络字体。实际渲染检查确认中文使用 DengXian，品牌使用 Bahnschrift。

## 验证结果

- 前端 25 项测试通过，其中 20 项浏览器场景、5 项媒体选择与速度格式测试。
- 浅色和深色共 16 组文字对比度检查通过，所查文本组合均达到 4.5:1。
- 320、390、768、1024 和 1440 像素宽度，分别配合 100% 和 200% 文字大小，两种外观共 20 组布局检查通过。
- TypeScript 类型检查、生产构建和后端全部包测试通过。
- 播放器实际加载测试媒体，验证按下载 ID 访问、文件下载、中文控件、关闭后释放媒体与焦点返回。
- 验证批量下载选项、模式选择、实时速度、失败恢复、自启反馈、保存目录、确认删除和退出状态。

移除 Bootstrap 全局 CSS 后，生产样式由 282,055 字节降至 59,921 字节，减少约 78.8%。对话框继续使用已有行为实现。

证据：`.validation/ui-tests.json`、`.validation/ui-test-release.json` 和 `.validation/frontend-redesign/quality.json`。测试记录包含入口文件 SHA-256，用于确认与交付版本一致。截图保存在 `.validation/screenshots`，重构前截图与前端源码备份分别位于 `.validation/frontend-redesign/before` 和 `.backups/frontend-*`。

界面测试中的视频、账号状态和二维码使用固定测试数据。真实账号下载、在线接口变化及 Windows 登录自启仍按前次审计记录由人工检查。

复现界面测试：`./scripts/check-ui.ps1`。复现字体、对比度与布局检查：`node ./scripts/check-frontend-design.mjs bilidown`。

## 交付

已将通过验证的资源部署到 `bilidown` 发行目录，部署前后数据库 SHA-256 一致。Windows 程序的 7 项隔离启动检查通过。软件已关闭，保留当前状态等待人工审计。部署记录见 `.validation/frontend-redesign/deployment.json`，退出记录见 `.validation/frontend-redesign/shutdown.json`，前端源码差异见 `.validation/frontend-redesign/changes.patch`。

## 后续动效优化

2026-10-23 的 UX 与动效改动、最新验证及交付记录见 [MOTION_DESIGN.md](MOTION_DESIGN.md)。本文件上方的 25 项前端测试和资源大小对应首次完整重构版本。该版本的验证摘要保留在 `.validation/frontend-redesign/verification.json`，布局与字体证据已归档到 `.validation/motion/quality-before.json`。

