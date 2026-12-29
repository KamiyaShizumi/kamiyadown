# R5 增量构建范围

这个小包包含完整共享前端源码、原生宿主源码、三个 Windows 后端变更文件及预构建资源，不包含完整 Go 后端、Node 依赖、Apple SDK、WebView2 DLL 或运行时。完整 Windows 候选单独保留在 Windows build host 的 `artifacts/windows-candidate-b08`。所有命令都应在新隔离目录执行，输出已存在时停止。

## Mac

按 ACCEPTANCE.md 使用 `apply-macos-increment.sh`，输入经过签名和摘要核验的独立 2.4.0 R3/R4 应用。该脚本先执行 100 项策略，再编译双架构窗口程序，复制已有应用并更新窗口程序与同一份前端增量。它保留原后端/CLI 的架构，不下载或安装工具，不运行应用。Windows 上仅完成脚本语法核对，R5 原生编译和 GUI 待 Mac 验收。

## Windows 宿主

使用现有 VS Roslyn 编译器、.NET Framework 引用和已核验的 WebView2 Core/Loader。`WINDOWS-SDK.json` 锁定后两项摘要；不自动寻找、下载或安装依赖。从小包根目录执行：

```powershell
python rebuild-windows-host.py --compiler '已有路径/csc.exe' --core '已有路径/Microsoft.Web.WebView2.Core.dll' --loader '已有路径/WebView2Loader.dll'
```

结果写入全新 `windows-rebuild`，只编译不运行。`windows/KamiyaDown.exe` 是本轮已经编译的 b09 宿主；运行完整业务还需要匹配的后端、共享 static 和 SDK DLL。真实窗口仅在允许前台后按 ACCEPTANCE.md 验收。

## 共享前端与后端

`source/client` 是小型完整源码快照，不带 node_modules。锁文件和既有离线工具可用于复现；本轮的具体命令、版本和输出见 evidence 与 Windows build host 原隔离目录的 build-frontend.py。不要为这个包安装新工具或联网拉取依赖。

`before-after.patch` 以前端和 Mac 的 R4 副本、原隔离 mac-window-v240 的 Go 后端为对比基线。先核对 BASELINE-SUMMARY.json，再在新的完整源码副本应用，切勿直接应用到正式工作树。Go 新增内容只影响 Windows 自启命令；完整后端离线编译使用 `-buildvcs=false`，避免继承外层工作树旧提交号。完整 CLI、登录、任务和下载行为需要后续实机验证。

Node 测试位于 tests，初始 47 项通过。随后外观修复新增 5 项并针对性重验原 2 项，通过记录见 appearance-reload-tests.log，其它检查未重复。收到交接时先核对散列与现有证据，避免重复运行已通过测试。Windows 的 63 项基础检查和 4 项快捷键检查来自不同源锁定构建；最终 b09 编译复用这些记录，未宣称最终 EXE 实际完整运行了 67 项。
