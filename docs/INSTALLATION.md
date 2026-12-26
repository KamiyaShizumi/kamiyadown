# 使用 kamiyadown 发行包

## Windows

- 便携包：完整解压到新目录，保留 EXE 与 static；媒体封装另需独立安装 FFmpeg 并加入 PATH，或由你将可用 ffmpeg.exe 放在程序旁的 bin 目录。双击 kamiyadown.exe 打开本机工作台，默认地址 http://127.0.0.1:8098。
- Setup：安装前关闭当前 kamiyadown 并确认活动任务已结束。安装完成打开工作台；登录自启默认关闭。卸载只移除程序和对应安装项，保留下载与数据库。
- kdown.exe 为独立控制台客户端，需连接正在运行的 kamiyadown 后端。命令行入口的用户级安装见 CLI.md（如果随包提供）。

## macOS

独立的 Universal App 支持 Apple Silicon 和 Intel 架构。参照 DMG 中的 README-macOS.txt；保留 macOS 安全检查。需要可用 FFmpeg；可安装 Homebrew 的 ffmpeg。独立的 CLI ZIP 提供 arm64 kdown 与用户级安装脚本。

实际公证、签名、安装、登录自启及长期运行须由维护者在目标设备验证后，才能当作正式发行说明。历史构建与当前源码功能可能不同。

## 初次使用

1. 启动程序并用哔哩哔哩 App 扫码。
2. 在「新建下载」粘贴你有权保存的视频链接或编号，选择分集与实际提供的规格。
3. 选保存位置后开始下载；在「任务队列」查看进度。关闭浏览器不停止后端。
4. 需要跨设备交付时，在本机设置显式开启局域网托管；请勿把管理地址暴露到公网。

## 许可

随包提供 LICENSE（GNU AGPL v3）、LICENSE-UPSTREAM（上游 Apache 2.0）、UPSTREAM.md 和 THIRD-PARTY-NOTICES.md。独立第三方组件依其适用许可；FFmpeg 是独立外部依赖，当前公开候选不随包分发。官方下载入口：https://ffmpeg.org/download.html。
