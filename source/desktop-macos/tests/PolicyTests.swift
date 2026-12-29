import Foundation
@main enum PolicyTests {
 static func main() {
  let origin = URL(string: "http://127.0.0.1:53123")!
  var count = 0
  func check(_ input: String, _ expected: DesktopRoute, main: Bool = true, popup: Bool = false, top: Bool = true, user: Bool = true, download: Bool = false) {
   let actual = DesktopPolicy.route(URL(string: input)!, origin: origin, main: main, popup: popup, top: top, user: user, download: download)
   precondition(actual == expected, "route \(input): \(actual) != \(expected)"); count += 1
  }
  check("http://127.0.0.1:53123/#/setting", .allow)
  check("http://127.0.0.1:53123/#/task", .mainWindow, popup: true)
  check("http://127.0.0.1:53123/#/work", .mainWindow, main: false)
  check("http://127.0.0.1:53123/api/downloadDanmaku?id=7", .download, popup: true, download: true)
  check("http://127.0.0.1:53123/api/downloadVideo?id=7", .download, download: true)
  check("https://help.fixture.invalid/start", .auxiliary)
  check("https://help.fixture.invalid/start", .auxiliary, popup: true, user: false)
  check("https://help.fixture.invalid/next", .allow, main: false)
  check("https://help.fixture.invalid/redirect", .block, user: false)
  check("https://help.fixture.invalid/frame", .allow, top: false, user: false)
  check("http://127.0.0.1:53123/private", .block, main: false, top: false)
  check("https://help.fixture.invalid/file", .download, main: false, download: true)
  check("about:blank", .allow, popup: true)
  check("about:config", .block)
  check("javascript:alert(1)", .block)
  check("file:///tmp/secret", .block)
  check("data:text/html,hello", .block)
  check("mailto:fixture@example.invalid", .block)
  check("http://127.0.0.1:53124/", .block)
  check("https://127.0.0.1:53124/", .block)
  check("https://localhost:53124/", .block)
  check("https://[::1]:53124/", .block)
  check("https://[::ffff:127.0.0.1]/", .block)
  check("https://192.168.0.1/", .block)
  check("https://2130706433/", .block)
  check("https://device.local/", .block)
  check("http://public.fixture.invalid/", .block)
  check("https://user:password@help.fixture.invalid/", .block)
  check("blob:http://127.0.0.1:53123/test", .download, download: true)
  check("blob:https://help.fixture.invalid/test", .block, download: true)
  precondition(DesktopPolicy.responseDownloads(" Attachment; filename=a.ass", canShow: true)); count += 1
  precondition(DesktopPolicy.responseDownloads(nil, canShow: false)); count += 1
  precondition(!DesktopPolicy.responseDownloads("inline", canShow: true)); count += 1
  precondition(DesktopPolicy.safeFilename("../../clip.ass") == "clip.ass"); count += 1
  precondition(DesktopPolicy.safeFilename("C:\\folder\\clip.ass") == "clip.ass"); count += 1
  precondition(DesktopPolicy.safeFilename("\n") == "下载文件"); count += 1
  precondition(DesktopPolicy.ignoresNavigationError(domain: "WebKitErrorDomain", code: 102)); count += 1
  precondition(DesktopPolicy.ignoresNavigationError(domain: NSURLErrorDomain, code: -999)); count += 1
  precondition(!DesktopPolicy.ignoresNavigationError(domain: NSURLErrorDomain, code: -1009)); count += 1
  precondition(DesktopPolicy.zoom(0.1) == 0.5 && DesktopPolicy.zoom(5) == 2 && DesktopPolicy.zoom(1.1) == 1.1); count += 1
  precondition(DesktopPolicy.validDownloadStatus(200) && DesktopPolicy.validDownloadStatus(206)); count += 1
  precondition(!DesktopPolicy.validDownloadStatus(404) && !DesktopPolicy.validDownloadStatus(500)); count += 1
  precondition(count == 42); print("PASS: \(count) original R1 production policy checks")
  var pickerCount = 0
  func picker(_ expected: Bool, body: [String: String] = ["action": "chooseDirectory"], frame: String = "http://127.0.0.1:53123/#/setting", current: String = "http://127.0.0.1:53123/", scheme: String = "http", host: String = "127.0.0.1", port: Int = 53123, main: Bool = true, top: Bool = true, active: Bool = true) {
   let actual = DirectoryPickerPolicy.permits(body: body, origin: origin, frameURL: URL(string: frame)!, currentURL: URL(string: current)!, securityScheme: scheme, securityHost: host, securityPort: port, mainView: main, mainFrame: top, activeWindow: active)
   precondition(actual == expected, "directory permission check \(pickerCount + 1)"); pickerCount += 1
  }
  picker(true)
  picker(false, main: false)
  picker(false, top: false)
  picker(false, active: false)
  picker(false, body: [:])
  picker(false, body: ["action": "openFile"])
  picker(false, body: ["action": "chooseDirectory", "path": "/tmp/unsolicited"])
  picker(false, frame: "https://help.fixture.invalid/")
  picker(false, frame: "http://127.0.0.1:53124/")
  picker(false, current: "https://help.fixture.invalid/")
  picker(false, current: "http://127.0.0.1:53124/")
  picker(false, frame: "http://user:password@127.0.0.1:53123/")
  picker(false, scheme: "https")
  picker(false, host: "localhost")
  picker(false, port: 53124)
  picker(false, frame: "about:blank")
  let gate = DirectoryPickerGate()
  precondition(!gate.busy && gate.begin() && gate.busy); pickerCount += 1
  precondition(!gate.begin() && gate.busy); pickerCount += 1
  gate.end(); precondition(!gate.busy && gate.begin()); pickerCount += 1
  gate.end(); gate.end(); precondition(!gate.busy); pickerCount += 1
  print("PASS: \(pickerCount) R2 directory checks; \(count + pickerCount) total; no GUI or network")
  precondition(count + pickerCount == 62)
  var navCount = 0
  func ready(_ expected: Bool, body: [String: String] = ["action": "ready"], frame: String = "http://127.0.0.1:53123/", current: String = "http://127.0.0.1:53123/#/setting", scheme: String = "http", host: String = "127.0.0.1", port: Int = 53123, main: Bool = true, top: Bool = true) {
   let result = DesktopNavigationPolicy.accepts(body: body, origin: origin, frameURL: URL(string: frame)!, currentURL: URL(string: current)!, securityScheme: scheme, securityHost: host, securityPort: port, mainView: main, mainFrame: top)
   precondition(result == expected, "navigation ready \(navCount + 1)"); navCount += 1
  }
  ready(true)
  ready(false, main: false)
  ready(false, top: false)
  ready(false, body: [:])
  ready(false, body: ["action": "navigate"])
  ready(false, body: ["action": "ready", "url": "https://fixture.invalid/"])
  ready(false, frame: "https://fixture.invalid/")
  ready(false, current: "http://127.0.0.1:53124/")
  ready(false, frame: "http://user:password@127.0.0.1:53123/")
  ready(false, scheme: "https")
  ready(false, host: "localhost")
  ready(false, port: 53124)
  func invoke(_ expected: Bool, ready: Bool = true, busy: Bool = false, closing: Bool = false, loading: Bool = false, error: Bool = false, sheet: Bool = false, ownsMain: Bool = true, ownsURL: Bool = true, ownsKey: Bool = true, active: Bool = true) {
   precondition(DesktopNavigationPolicy.canInvoke(ready: ready, busy: busy, closing: closing, loading: loading, error: error, sheet: sheet, ownsMain: ownsMain, ownsURL: ownsURL, ownsKey: ownsKey, active: active) == expected, "invoke \(navCount + 1)"); navCount += 1
  }
  invoke(true)
  invoke(false, ready: false)
  invoke(false, busy: true)
  invoke(false, closing: true)
  invoke(false, loading: true)
  invoke(false, error: true)
  invoke(false, sheet: true)
  invoke(false, ownsMain: false)
  invoke(false, ownsURL: false)
  invoke(false, ownsKey: false)
  invoke(false, active: false)
  precondition(DesktopCommand.newDownload.keyEquivalent == "n"); navCount += 1
  precondition(DesktopCommand.tasks.keyEquivalent == "2"); navCount += 1
  precondition(DesktopCommand.settings.keyEquivalent == ","); navCount += 1
  precondition(DesktopCommand.allCases.count == 3 && DesktopCommand(rawValue: "https://fixture.invalid/") == nil); navCount += 1
  precondition(navCount == 27)
  print("PASS: \(navCount) R3 navigation checks; \(count + pickerCount + navCount) total; no GUI or network")
  let lifecycle = DesktopNavigationLifecycle()
  var lifecycleCount = 0
  func lifecycleCheck(_ ready: Bool, _ busy: Bool) {
   precondition(lifecycle.ready == ready && lifecycle.busy == busy); lifecycleCount += 1
  }
  lifecycleCheck(false, false)
  lifecycle.ready = true; lifecycle.busy = true; lifecycle.provisional(); lifecycleCheck(true, false)
  lifecycle.committed(); lifecycleCheck(false, false)
  lifecycle.ready = true; lifecycle.provisional(); lifecycleCheck(true, false)
  lifecycle.busy = true; lifecycle.provisional(); lifecycleCheck(true, false)
  lifecycle.ready = false; lifecycle.busy = true; lifecycle.committed(); lifecycleCheck(false, false)
  lifecycle.ready = true; lifecycle.committed(); lifecycleCheck(false, false)
  precondition(lifecycleCount == 7)
  print("PASS: \(lifecycleCount) R5 lifecycle checks; \(count + pickerCount + navCount + lifecycleCount) total; no GUI or network")
  let testBase = URL(fileURLWithPath: ProcessInfo.processInfo.environment["KAMIYADOWN_POLICY_WORKDIR"] ?? NSTemporaryDirectory())
  let appearanceDirectory = testBase.appendingPathComponent("appearance-" + UUID().uuidString)
  try! FileManager.default.createDirectory(at: appearanceDirectory, withIntermediateDirectories: true)
  var appearanceCount = 0
  precondition(AppearanceStore.read(appearanceDirectory) == "system"); appearanceCount += 1
  try! AppearanceStore.write("dark", directory: appearanceDirectory)
  precondition(AppearanceStore.read(appearanceDirectory) == "dark"); appearanceCount += 1
  try! AppearanceStore.write("light", directory: appearanceDirectory)
  precondition(AppearanceStore.read(appearanceDirectory) == "light"); appearanceCount += 1
  var invalidRejected = false
  do { try AppearanceStore.write("invalid", directory: appearanceDirectory) } catch { invalidRejected = true }
  precondition(invalidRejected && AppearanceStore.read(appearanceDirectory) == "light"); appearanceCount += 1
  print("PASS: \(appearanceCount) R5 appearance checks; \(count + pickerCount + navCount + lifecycleCount + appearanceCount) total; no GUI or network")
 }
}
