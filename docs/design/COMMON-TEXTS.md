# kamiyadown 通用文本审计与修改清单

本清单汇总了 kamiyadown 前后端、系统托盘与双平台 Setup 安装包中当前使用的全部面向用户的通用文本，按功能模块整理并标注源文件位置，方便直接审计与修改。

---

## 1. 品牌、标题与署名

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/index.html](../../source/client/index.html) | 默认网页标题 | `kamiyadown` |
| [source/client/src/index.ts](../../source/client/src/index.ts) | 路由页面标题后缀 | `<页面标题> - kamiyadown` |
| [source/client/src/header.ts](../../source/client/src/header.ts) | 顶部品牌名称 / 首页无障碍名称 | `kamiyadown` / `kamiyadown 首页` |
| [source/client/src/setting/index.ts](../../source/client/src/setting/index.ts) | 设置页底部版本与署名 | `kamiyadown 2.3.0 · KamiyaShizumi` |
| [source/server/main.go](../../source/server/main.go) | 版本号与软件署名常量 | `v2.3.0` / `KamiyaShizumi` |
| [source/server/tray_systray.go](../../source/server/tray_systray.go) | 托盘悬停提示 | `kamiyadown v2.3.0 · KamiyaShizumi (port:<端口>)` |
| [source/server/app_windows.rc](../../source/server/app_windows.rc) | Windows EXE 属性信息 | `CompanyName: KamiyaShizumi` / `ProductName: kamiyadown` / `LegalCopyright: Copyright (c) KamiyaShizumi` |

---

## 2. 导航栏与无障碍提示

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/index.ts](../../source/client/src/index.ts) | 跳过导航链接 | `跳到主要内容` |
| [source/client/src/index.ts](../../source/client/src/index.ts) | 页面标题映射 | `新建下载`、`任务队列`、`设置`、`登录`、`连接失败` |
| [source/client/src/header.ts](../../source/client/src/header.ts) | 主导航栏标签（含移动端底部标签栏） | `主导航` / `移动端主导航`（`aria-label`）、`新建下载`、`任务队列`、`设置`（局域网模式下显示`会话`） |
| [source/client/src/header.ts](../../source/client/src/header.ts) | 右侧账号状态入口 | `已登录` / `登录哔哩哔哩`（无障碍名称：`账号设置` / `登录哔哩哔哩`） |

---

## 3. 视频解析页与输入校验

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/work/index.ts](../../source/client/src/work/index.ts) | 页面标题与副标题 | `新建下载` / `粘贴链接并选择分集，在下一步明确文件保存到本机、主机暂存还是直传当前设备。`（含 3 步指示：`1 粘贴链接 · 2 选择分集 · 3 下载设置与文件去向`） |
| [source/client/src/work/index.ts](../../source/client/src/work/index.ts) | 空状态引导 | `从一个链接开始` / `支持单个视频、番剧、合集与收藏夹，也可以直接输入 BV、EP 或 SS 号。` |
| [source/client/src/work/index.ts](../../source/client/src/work/index.ts) | 路由参数错误 / 获取失败 | `链接格式不正确，请检查后重试。` / `获取视频信息失败：<原因>` |
| [source/client/src/work/view/inputBox.ts](../../source/client/src/work/view/inputBox.ts) | 输入框标签与占位符 | `视频链接` / `粘贴视频链接、分享文本，或输入 BV / EP / SS 号` |
| [source/client/src/work/view/inputBox.ts](../../source/client/src/work/view/inputBox.ts) | 清空按钮 / 提交按钮 / 帮助提示 | `清空链接输入` / `解析视频` / `正在解析…` / `支持 bilibili.com、b23.tv 链接、App 分享文本及收藏夹，按 Enter 开始解析。` |
| [source/client/src/work/view/inputBox.ts](../../source/client/src/work/view/inputBox.ts) | 输入校验错误 | `请先输入视频链接或 BV、EP、SS 号。` / `链接格式不正确，请输入哔哩哔哩链接或有效的视频编号。` / `解析失败，请稍后重试。` |
| [source/client/src/work/view/videoInfoCard.ts](../../source/client/src/work/view/videoInfoCard.ts) | 视频详情元数据标签 | `打开原视频`、`在哔哩哔哩打开视频`、`发布者`、`发布时间`、`时长`、`分辨率`、`集数`、`更新状态`、`查看简介` |
| [source/client/src/work/view/videoItemList.ts](../../source/client/src/work/view/videoItemList.ts) | 分集选择工具栏 | `选择视频分组`、`已选择 X / Y 项`、`全选` / `取消全选`、`下一步：下载设置` |
| [source/client/src/work/mixin.ts](../../source/client/src/work/mixin.ts) | 收藏夹空 / 格式错误 / 番剧集数 | `收藏夹中暂无可下载的视频。` / `您输入的视频链接格式错误` / `第 X 集` |

---

## 4. 下载选项弹窗（画质、音轨、编码与容器）

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 弹窗标题与副标题 | `下载选项` / `选择要保存的内容和格式。` / `正在获取可下载的媒体…` |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 解析进度与报错 | `正在解析，剩余 X 项` / `X 项解析失败` / `当前视频没有可用的下载地址，请稍后重试。` / `可用高规格流：` |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 批量统一画质 | `批量统一画质`：`按单集当前选择`、`最高画质 (8K/杜比/HDR)`、`4K 及以下`、`1080P60 及以下`、`1080P 及以下`、`720P 及以下` |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 下载方式 | `下载方式`：`音视频合并`、`仅音频`、`仅视频` |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 视频编码 | `视频编码`：`HEVC (hev1)`、`AVC (avc1)`、`AV1 (av01)` |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 音频轨偏好与说明 | `音频轨偏好`：`Hi-Res 无损 (FLAC)`、`杜比全景声 (Atmos)`、`标准高音质 (AAC)` / `若所选特殊音轨不可用，将自动回退至最高可用音质。` |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 封装容器与包含弹幕 | `封装容器`：`自动适配 (推荐)`、`MP4 容器`、`MKV 无损容器`；`包含弹幕`（MKV 自动内嵌默认 `danmaku` 高级字幕轨 / MP4 生成同名外挂 `.ass`） |
| [source/client/src/work/view/parseModal.ts](../../source/client/src/work/view/parseModal.ts) | 底部统计与操作按钮 | `已选择 X / Y 项 · 预计共 <大小>` + 统一文件去向说明、`全选` / `取消全选`、`取消解析`、`开始下载` / `正在添加…`、`已添加 X 项，可在任务队列查看` |
| [source/client/src/destination.ts](../../source/client/src/destination.ts) | 统一文件去向文案 | `保存到本机下载目录：<目录>` / `先下载到主机暂存区 → 就绪后在任务队列点「保存到当前设备」（可续传，多设备可领取）` / `确认后由主机直接传到当前设备，主机不保留副本（不支持断点续传）` / `仅保留在主机预设目录（当前设备不会收到文件）` |
| [source/client/src/work/media.ts](../../source/client/src/work/media.ts) | 视频清晰度名称 | `HDR Vivid`、`超高清 8K`、`杜比视界`、`真彩 HDR`、`超清 4K`、`高清 1080P60`、`高清 1080P+`、`智能修复`、`高清 1080P`、`高清 720P60`、`高清 720P`、`清晰 480P`、`流畅 360P`、`极速 240P` |
| [source/client/src/work/media.ts](../../source/client/src/work/media.ts) | 音轨名称与缺失报错 | `Hi-Res 无损`、`杜比全景声`、`杜比音效`、`高规格音频`、`192K 高音质`、`132K 标准`、`64K 流畅` / `未找到可用的音频，请选择仅视频或稍后重试。` / `未找到所选画质的视频，请选择其他画质后重试。` |

---

## 5. 下载列表与详细进度展开

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/task/index.ts](../../source/client/src/task/index.ts) | 页面标题与按钮 | `任务队列` / `查看文件去向、实时传输进度与重试状态，或展开详情管理已保存的内容。` / `新建下载` |
| [source/client/src/task/index.ts](../../source/client/src/task/index.ts) | 筛选与搜索 | `全部`、`进行中`、`已完成`、`失败` / `搜索标题或发布者` |
| [source/client/src/task/index.ts](../../source/client/src/task/index.ts) | 汇总栏 | `已加载 X 项，当前显示 Y 项`、`总下载速度`、`X 项下载中`、`全部展开` / `全部收起` |
| [source/client/src/task/index.ts](../../source/client/src/task/index.ts) | 空状态与加载更多 | `没有匹配的下载`、`试试其他状态，或更换搜索词。` / `还没有下载任务`、`解析视频并选择画质后，下载任务会显示在这里。`、`去解析视频` / `加载更多记录` |
| [source/client/src/task/transfer.ts](../../source/client/src/task/transfer.ts) | 任务阶段与分轨状态 | `等待下载`、`正在下载音频`、`正在下载视频`、`等待处理媒体`、`正在处理媒体`、`已完成`、`下载失败`；分轨：`等待中`、`下载中`、`等待封装`、`封装中`、`已完成`、`失败` |
| [source/client/src/task/index.ts](../../source/client/src/task/index.ts) | 详情抽屉标签 | `视频轨`、`音频轨`、`媒体封装`、`实时速度`、`平均速度`、`预计剩余`、`已用时间`、`并发连接`、`计算中`、`取消任务`、`失败原因：<信息>` |
| [source/client/src/task/index.ts](../../source/client/src/task/index.ts) | 任务操作与删除确认 | `展开详细进度` / `收起详细进度`、`播放`、`打开文件位置`、`删除` / `删除这项下载？`、`“<标题>”的下载记录和本地文件将被删除。`、`下载记录已删除` |
| [source/client/src/task/index.ts](../../source/client/src/task/index.ts) | 轮询错误提示 | `进度暂时无法更新，请检查应用是否仍在运行。` / `无法读取下载列表，请重试。` |

---

## 6. 媒体播放器

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/task/playerModal.ts](../../source/client/src/task/playerModal.ts) | 弹窗标题与按钮 | `视频播放器` / `音频播放器` / `关闭` / `下载弹幕 (.ass)` / `下载文件` |
| [source/client/src/task/playerModal.ts](../../source/client/src/task/playerModal.ts) | 播放失败提示 | `此文件暂时无法播放。可以下载文件后使用其他播放器打开。` |
| [source/client/src/task/playerModal.ts](../../source/client/src/task/playerModal.ts) | Plyr 播放器中文化 | `重新播放`、`播放`、`暂停`、`音量`、`静音`、`全屏`、`退出全屏`、`播放设置`、`画中画`、`速度`、`画质`、`循环` 等 |

---

## 7. 登录页

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/login/index.ts](../../source/client/src/login/index.ts) | 标题与引导 | `登录哔哩哔哩` / `打开哔哩哔哩 App 扫描二维码，并在手机上确认登录。` / `登录信息保存在本机，可在设置中退出登录。` / `打开设置` |
| [source/client/src/login/index.ts](../../source/client/src/login/index.ts) | 二维码状态与按钮 | `等待扫码`、`已扫码，请在哔哩哔哩 App 中确认`、`正在加载二维码…`、`刷新二维码`、`二维码加载失败，请检查网络后重试。`、`无法获取登录状态，请检查网络后重试。` |

---

## 8. 设置页

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/setting/index.ts](../../source/client/src/setting/index.ts) | 页面标题与外观分组 | `设置` / `外观、保存位置与应用偏好。`；`外观`：`跟随系统`、`浅色`、`深色` / `跟随系统时，外观会随系统的浅色和深色设置自动切换。` |
| [source/client/src/setting/index.ts](../../source/client/src/setting/index.ts) | 下载目录设置 | `下载` / `保存位置` / `设置这台电脑上的文件夹路径，不存在的文件夹会自动创建。` / `保存` / `正在保存…` / `下载目录已保存，新任务将使用此目录。` |
| [source/client/src/setting/index.ts](../../source/client/src/setting/index.ts) | 传输并发设置 | `同时下载任务数`（`1..8 个任务`）、`单流并发连接数`（`1 线程 (单连接)` / `2..16 线程 (分段加速)`） / `并发设置已保存并立即生效。` |
| [source/client/src/setting/index.ts](../../source/client/src/setting/index.ts) | 开机自启设置 | `启动` / `开机自启` / `登录 Windows 后在托盘中运行，将不会自动打开浏览器。` / `已开启，下次登录 Windows 时生效。` / `已关闭开机自启。` |
| [source/client/src/setting/index.ts](../../source/client/src/setting/index.ts) | 弹幕样式设置 | `弹幕`、`不透明度`、`普通弹幕显示区域`、`字号缩放`、`防重叠策略` / `弹幕样式设置已保存，将应用于新下载任务。` |
| [source/client/src/setting/index.ts](../../source/client/src/setting/index.ts) | 账号与退出应用 | `应用` / `哔哩哔哩账号` / `退出登录` / `去登录` / `退出应用` / `kamiyadown 已退出` / `需要时，重新打开程序即可继续使用。` |

---

## 9. 全局组件与连接错误页

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/client/src/view.ts](../../source/client/src/view.ts) | 加载与确认弹窗默认 | `正在加载…` / `取消` |
| [source/client/src/error/index.ts](../../source/client/src/error/index.ts) | 连接失败页面 | `暂时无法连接` / `检查 kamiyadown 是否仍在运行，然后重试。` / `重新连接` / `打开设置` |
| [source/client/src/mixin.ts](../../source/client/src/mixin.ts) | 网络连接异常 | `无法连接 kamiyadown，请检查程序是否仍在运行。` / `请求超时` |

---

## 10. 后端服务、系统托盘与下载引擎

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/server/main.go](../../source/server/main.go) | 启动端口冲突 / 缺少 FFmpeg 弹窗 | `无法使用端口 <端口>。请先从托盘退出已运行的 kamiyadown，再打开当前版本。` / `未找到 FFmpeg。请确认 bin 文件夹内包含 ffmpeg.exe，然后重新打开 kamiyadown。` |
| [source/server/tray_systray.go](../../source/server/tray_systray.go) | 系统托盘菜单 | `打开主界面`、`关于 KamiyaShizumi`、`退出应用` |
| [source/server/router/task.go](../../source/server/router/task.go) | 任务创建、取消与删除接口响应 | `请提交 1 至 200 项有效下载任务`、`创建成功`、`已请求取消任务`、`正在处理的任务暂不能删除`、`删除成功` |
| [source/server/router/router.go](../../source/server/router/router.go) | 配置保存校验 | `同时下载任务数需为 1 至 8 之间的整数`、`单流并发连接数需为 1 至 16 之间的整数`、`保存成功` |
| [source/server/router/startup.go](../../source/server/router/startup.go) | 自启接口安全提示 | `请在运行 kamiyadown 的电脑上设置开机自启`、`开机自启设置已更新` |
| [source/server/startup/startup.go](../../source/server/startup/startup.go) | 其他副本冲突提示 | `另一位置的 kamiyadown 已设置自启。开启后将改为当前版本。` |
| [source/server/task/download.go](../../source/server/task/download.go) | 下载与分段错误 | `下载服务器未返回完整的媒体内容`、`下载服务器返回了无效的分段响应`、`下载内容不完整` |
| [source/server/task/merge.go](../../source/server/task/merge.go) | FFmpeg 混流提示 | `目标文件已经存在，未覆盖已有文件`、`媒体处理失败：<详情>` |
| [source/server/util/res_error/res_error.go](../../source/server/util/res_error/res_error.go) | 通用接口错误常量 | `错误的 Bvid 格式`、`错误的 URL 格式`、`参数错误`、`未登录` 等 |

---

## 11. 安装包（Windows Setup / macOS DMG）

| 位置 | 用途 / 场景 | 当前文案 |
| --- | --- | --- |
| [source/installer/windows/main.go](../../source/installer/windows/main.go) | Windows 安装向导窗口 | `kamiyadown Setup — KamiyaShizumi`、`安装 kamiyadown 2.3.0 (KamiyaShizumi)`、`包含 kamiyadown 主程序、FFmpeg 7.1 引擎（支持 HDR / 杜比视界 / Hi-Res）及完整组件。`、`创建桌面快捷方式`、`开机自动启动（静默驻留托盘）`、`安装完成后立即启动 kamiyadown`、`立即安装` / `完成` / `取消` |
| [scripts/build-macos-assets.py](../../scripts/build-macos-assets.py) | macOS 安装脚本弹窗与说明（镜像文件名全英文 ASCII） | `kamiyadown (KamiyaShizumi) installed successfully...` / `README-macOS.txt` |
