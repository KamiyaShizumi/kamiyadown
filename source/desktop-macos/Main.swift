// SPDX-License-Identifier: AGPL-3.0-only
import Cocoa
import WebKit
import Darwin
// BEGIN DESKTOP POLICY
// Pure Foundation policy, also compiled verbatim by the headless policy tests.
enum DesktopRoute: String { case allow, download, mainWindow, auxiliary, block }
struct DesktopPolicy {
    static func owns(_ url: URL, origin: URL) -> Bool {
        let port = url.port ?? (url.scheme == "https" ? 443 : 80)
        let expected = origin.port ?? (origin.scheme == "https" ? 443 : 80)
        return url.user == nil && url.password == nil && url.scheme == origin.scheme && url.host?.lowercased() == origin.host?.lowercased() && port == expected
    }
    static func route(_ url: URL, origin: URL, main: Bool, popup: Bool, top: Bool, user: Bool, download: Bool) -> DesktopRoute {
        guard url.user == nil && url.password == nil else { return .block }
        if url.absoluteString == "about:blank" { return .allow }
        let local = owns(url, origin: origin)
        if url.scheme == "blob", let inner = URL(string: String(url.absoluteString.dropFirst(5))), owns(inner, origin: origin) { return download ? .download : .allow }
        let host = (url.host ?? "").lowercased()
        let loopback = host == "localhost" || host.hasSuffix(".localhost") || host == "::1" || host == "[::1]" || host == "127.0.0.1" || host.hasPrefix("127.")
        let numericHost = !host.isEmpty && host.allSatisfy { $0.isNumber || $0 == "." }
        let localAddress = loopback || host.contains(":") || numericHost || host.hasPrefix("0x") || host.hasSuffix(".local") || !host.contains(".")
        guard local || (url.scheme == "https" && !localAddress) else { return .block }
        if download { return .download }
        if !top { return local && !main ? .block : .allow }
        if local { return !main || popup ? .mainWindow : .allow }
        if main || popup { return user || popup ? .auxiliary : .block }
        return .allow
    }
    static func responseDownloads(_ disposition: String?, canShow: Bool) -> Bool {
        let attachment = disposition?.trimmingCharacters(in: .whitespacesAndNewlines).lowercased().hasPrefix("attachment") == true
        return attachment || !canShow
    }
    static func validDownloadStatus(_ status: Int) -> Bool { (200...299).contains(status) }
    static func safeFilename(_ name: String) -> String {
        let cleaned = name.filter { character in character.unicodeScalars.allSatisfy { !CharacterSet.controlCharacters.contains($0) } }.replacingOccurrences(of: "\\", with: "/")
        let leaf = (cleaned as NSString).lastPathComponent
        return leaf.isEmpty || leaf == "." || leaf == ".." ? "下载文件" : leaf
    }
    static func ignoresNavigationError(domain: String, code: Int) -> Bool {
        (domain == NSURLErrorDomain && code == NSURLErrorCancelled) || (domain == "WebKitErrorDomain" && code == 102)
    }
    static func zoom(_ value: Double) -> Double { min(2.0, max(0.5, value)) }
}
struct DirectoryPickerPolicy {
    static func permits(body: [String: String], origin: URL, frameURL: URL, currentURL: URL, securityScheme: String, securityHost: String, securityPort: Int, mainView: Bool, mainFrame: Bool, activeWindow: Bool) -> Bool {
        body.count == 1 && body["action"] == "chooseDirectory" && mainView && mainFrame && activeWindow &&
        DesktopPolicy.owns(frameURL, origin: origin) && DesktopPolicy.owns(currentURL, origin: origin) &&
        securityScheme == origin.scheme && securityHost == origin.host && securityPort == (origin.port ?? 80)
    }
}
final class DirectoryPickerGate {
    private(set) var busy = false
    func begin() -> Bool { if busy { return false }; busy = true; return true }
    func end() { busy = false }
}
enum DesktopCommand: String, CaseIterable {
    case newDownload, tasks, settings
    var keyEquivalent: String {
        switch self { case .newDownload: return "n"; case .tasks: return "2"; case .settings: return "," }
    }
}
struct DesktopNavigationPolicy {
    static func accepts(body: [String: String], origin: URL, frameURL: URL, currentURL: URL, securityScheme: String, securityHost: String, securityPort: Int, mainView: Bool, mainFrame: Bool) -> Bool {
        body == ["action": "ready"] && mainView && mainFrame &&
        DesktopPolicy.owns(frameURL, origin: origin) && DesktopPolicy.owns(currentURL, origin: origin) &&
        securityScheme == origin.scheme && securityHost == origin.host && securityPort == (origin.port ?? 80)
    }
    static func canInvoke(ready: Bool, busy: Bool, closing: Bool, loading: Bool, error: Bool, sheet: Bool, ownsMain: Bool, ownsURL: Bool, ownsKey: Bool, active: Bool) -> Bool {
        ready && !busy && !closing && !loading && !error && !sheet && ownsMain && ownsURL && ownsKey && active
    }
}
final class DesktopNavigationLifecycle {
    var ready = false
    var busy = false
    func provisional() { busy = false }
    func committed() { ready = false; busy = false }
}
enum AppearanceStore {
    static func valid(_ value: String) -> Bool { ["system", "light", "dark"].contains(value) }
    static func read(_ directory: URL) -> String {
        let file = directory.appendingPathComponent("appearance.txt")
        guard let attrs = try? FileManager.default.attributesOfItem(atPath: file.path),
              attrs[.type] as? FileAttributeType == .typeRegular, let size = attrs[.size] as? NSNumber, size.intValue <= 16,
              let value = try? String(contentsOf: file, encoding: .utf8), valid(value) else { return "system" }
        return value
    }
    static func write(_ value: String, directory: URL) throws {
        let file = directory.appendingPathComponent("appearance.txt")
        guard valid(value) else { throw NSError(domain: "Appearance", code: 1) }
        if let attrs = try? FileManager.default.attributesOfItem(atPath: file.path), attrs[.type] as? FileAttributeType != .typeRegular {
            throw NSError(domain: "Appearance", code: 2)
        }
        try value.write(to: file, atomically: true, encoding: .utf8)
    }
}
// END DESKTOP POLICY
// The content controller retains this proxy, never the application delegate.
private final class DirectoryPickerHandler: NSObject, WKScriptMessageHandlerWithReply {
    weak var owner: Desktop?
    init(_ owner: Desktop) { self.owner = owner }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage, replyHandler: @escaping (Any?, String?) -> Void) {
        guard let owner = owner else { replyHandler(["status": "unavailable"], nil); return }
        owner.chooseDirectory(message, reply: replyHandler)
    }
}
private final class DesktopNavigationHandler: NSObject, WKScriptMessageHandlerWithReply {
    weak var owner: Desktop?
    init(_ owner: Desktop) { self.owner = owner }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage, replyHandler: @escaping (Any?, String?) -> Void) {
        guard let owner = owner else { replyHandler(["status": "unavailable"], nil); return }
        owner.navigationDidBecomeReady(message, reply: replyHandler)
    }
}
private final class AppearanceHandler: NSObject, WKScriptMessageHandlerWithReply {
    weak var owner: Desktop?
    init(_ owner: Desktop) { self.owner = owner }
    func userContentController(_ userContentController: WKUserContentController, didReceive message: WKScriptMessage, replyHandler: @escaping (Any?, String?) -> Void) {
        guard let owner = owner else { replyHandler(["status": "unavailable"], nil); return }
        owner.saveAppearance(message, reply: replyHandler)
    }
}
// macOS 13+, Swift 5 language mode. Bounded directory/navigation IPC; no browser subprocess.
final class Desktop: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate, NSWindowDelegate, NSMenuItemValidation {
    private var window: NSWindow!
    private var web: WKWebView!
    private var child: Process?
    private var input: Pipe?
    private var timer: Timer?
    private var generation = 0
    private var closing = false
    private var errorVisible = false
    private var started = Date()
    private var healthProbeInFlight = false
    private let healthSession = URLSession(configuration: .ephemeral)
    private var origin: URL?
    private var downloads: [ObjectIdentifier: WKDownload] = [:]
    private var auxiliary: [ObjectIdentifier: NSWindow] = [:]
    private var downloadOwners: [ObjectIdentifier: NSWindow] = [:]
    private var downloadOrigins: [ObjectIdentifier: URL] = [:]
    private var pageErrors = Set<ObjectIdentifier>()
    private var data: URL!
    private let directoryGate = DirectoryPickerGate()
    private var directoryPanel: NSOpenPanel?
    private var directoryDocument = 0
    private let navigationLifecycle = DesktopNavigationLifecycle()
    private var navigationReady: Bool { get { navigationLifecycle.ready } set { navigationLifecycle.ready = newValue } }
    private var navigationBusy: Bool { get { navigationLifecycle.busy } set { navigationLifecycle.busy = newValue } }
    func applicationDidFinishLaunching(_ notification: Notification) {
        let menu = NSMenu(); let item = NSMenuItem(); menu.addItem(item)
        let appMenu = NSMenu()
        let settings = appMenu.addItem(withTitle: "设置…", action: #selector(showSettings), keyEquivalent: DesktopCommand.settings.keyEquivalent); settings.target = self; settings.keyEquivalentModifierMask = [.command]
        appMenu.addItem(.separator()); appMenu.addItem(withTitle: "退出 KamiyaDown", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q"); item.submenu = appMenu
        let fileItem = NSMenuItem(); let fileMenu = NSMenu(title: "文件")
        let create = fileMenu.addItem(withTitle: "新建下载", action: #selector(newDownload), keyEquivalent: DesktopCommand.newDownload.keyEquivalent); create.target = self; create.keyEquivalentModifierMask = [.command]
        fileItem.submenu = fileMenu; menu.addItem(fileItem)
        let editItem = NSMenuItem(); let edit = NSMenu(title: "编辑")
        for (title, selector, key) in [("剪切", "cut:", "x"), ("复制", "copy:", "c"), ("粘贴", "paste:", "v"), ("全选", "selectAll:", "a")] { edit.addItem(withTitle: title, action: Selector(selector), keyEquivalent: key) }
        edit.insertItem(withTitle: "撤销", action: Selector("undo:"), keyEquivalent: "z", at: 0)
        let redo = NSMenuItem(title: "重做", action: Selector("redo:"), keyEquivalent: "z"); redo.keyEquivalentModifierMask = [.command, .shift]; edit.insertItem(redo, at: 1)
        editItem.submenu = edit; menu.addItem(editItem)
        let viewItem = NSMenuItem(); let viewMenu = NSMenu(title: "显示")
        let tasks = viewMenu.addItem(withTitle: "任务队列", action: #selector(showTasks), keyEquivalent: DesktopCommand.tasks.keyEquivalent); tasks.target = self; tasks.keyEquivalentModifierMask = [.command]
        viewMenu.addItem(.separator())
        for (title, selector, key) in [("返回", #selector(goBack), "["), ("前进", #selector(goForward), "]"), ("重新加载", #selector(reloadPage), "r"), ("放大", #selector(zoomIn), "+"), ("缩小", #selector(zoomOut), "-"), ("实际大小", #selector(resetZoom), "0")] {
            let item = viewMenu.addItem(withTitle: title, action: selector, keyEquivalent: key); item.target = self
        }
        viewItem.submenu = viewMenu; menu.addItem(viewItem)
        let windowItem = NSMenuItem(); let windowMenu = NSMenu(title: "窗口")
        windowMenu.addItem(withTitle: "最小化", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        windowMenu.addItem(withTitle: "关闭窗口", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        windowItem.submenu = windowMenu; menu.addItem(windowItem); NSApp.windowsMenu = windowMenu; NSApp.mainMenu = menu
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1120, height: 800), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        window.delegate = self; window.title = "KamiyaDown"; window.minSize = NSSize(width: 460, height: 540); window.center(); window.makeKeyAndOrderFront(nil); NSApp.activate(ignoringOtherApps: true)
        let args = CommandLine.arguments
        if let i = args.firstIndex(of: "--data-dir"), i + 1 < args.count { data = URL(fileURLWithPath: args[i+1], isDirectory: true) }
        else if ProcessInfo.processInfo.environment["KAMIYADOWN_ACCEPTANCE"] == "1" { data = FileManager.default.temporaryDirectory.appendingPathComponent("kamiyadown-desktop-test-" + UUID().uuidString) }
        else { data = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0].appendingPathComponent("KamiyaDown/Desktop") }
        start()
    }
    private func showStatus(_ text: String) {
        let label = NSTextField(wrappingLabelWithString: text); label.alignment = .center; label.frame = NSRect(x: 30, y: 80, width: 700, height: 90)
        let container = NSView(frame: window.contentView!.bounds); label.translatesAutoresizingMaskIntoConstraints = false; container.addSubview(label)
        NSLayoutConstraint.activate([label.centerXAnchor.constraint(equalTo: container.centerXAnchor), label.centerYAnchor.constraint(equalTo: container.centerYAnchor), label.widthAnchor.constraint(lessThanOrEqualTo: container.widthAnchor, constant: -60)])
        window.contentView = container
    }
    private func fail(_ message: String) {
        guard !errorVisible && !closing else { return }; errorVisible = true
        cancelDirectoryPanel()
        timer?.invalidate(); showStatus(message)
        let alert = NSAlert(); alert.messageText = "无法打开 KamiyaDown"; alert.informativeText = message; alert.addButton(withTitle: "重试"); alert.addButton(withTitle: "退出")
        alert.beginSheetModal(for: window) { response in
            if response == .alertFirstButtonReturn { self.stopOwned { self.closing = false; self.start() } } else { NSApp.terminate(nil) }
        }
    }
    private func start() {
        errorVisible = false; generation += 1; let version = generation; origin = nil; healthProbeInFlight = false; showStatus("正在启动 KamiyaDown…"); started = Date()
        do {
            try FileManager.default.createDirectory(at: data, withIntermediateDirectories: true)
            let process = Process(); let pipe = Pipe(); input = pipe
            process.executableURL = Bundle.main.executableURL!.deletingLastPathComponent().appendingPathComponent("kamiyadown-service")
            process.arguments = ["--desktop-parent", "--headless", "--background", "--host", "127.0.0.1", "--data-dir", data.path]
            var env = ProcessInfo.processInfo.environment; env["KAMIYADOWN_DESKTOP_LAUNCHER"] = Bundle.main.executablePath!; process.environment = env
            process.standardInput = pipe
            let log = data.appendingPathComponent("desktop-launch.log"); if !FileManager.default.fileExists(atPath: log.path) { FileManager.default.createFile(atPath: log.path, contents: nil) }
            let output = try FileHandle(forWritingTo: log); try output.seekToEnd(); process.standardOutput = output; process.standardError = output
            process.terminationHandler = { p in DispatchQueue.main.async {
                guard version == self.generation, !self.closing else { return }
                if self.origin != nil && p.terminationStatus == 0 { NSApp.terminate(nil) }
                else { self.fail("本地服务已退出。请重试，或查看 \(log.path)。") }
            } }
            child = process; try process.run()
            timer = Timer.scheduledTimer(withTimeInterval: 0.15, repeats: true) { _ in self.poll(version) }
        } catch { fail("启动失败：\(error.localizedDescription)") }
    }
    private func poll(_ version: Int) {
        guard version == generation, let process = child, process.isRunning else { return }
        if Date().timeIntervalSince(started) > 20 { fail("本地服务启动超时，请重试。日志：\(data.path)/desktop-launch.log"); return }
        guard !healthProbeInFlight else { return }
        guard let raw = try? Data(contentsOf: data.appendingPathComponent("backend.lock.json")),
              let meta = try? JSONSerialization.jsonObject(with: raw) as? [String: Any],
              (meta["pid"] as? NSNumber)?.int32Value == process.processIdentifier,
              meta["host"] as? String == "127.0.0.1", let port = meta["port"] as? Int, (1...65535).contains(port),
              let url = URL(string: "http://127.0.0.1:\(port)") else { return }
        var req = URLRequest(url: url.appendingPathComponent("api/health")); req.timeoutInterval = 1
        healthProbeInFlight = true
        healthSession.dataTask(with: req) { bytes, response, _ in
            defer { DispatchQueue.main.async { if version == self.generation { self.healthProbeInFlight = false } } }
            guard let bytes = bytes, (response as? HTTPURLResponse)?.statusCode == 200,
                  let json = try? JSONSerialization.jsonObject(with: bytes) as? [String: Any], json["success"] as? Bool == true,
                  let health = json["data"] as? [String: Any], health["app"] as? String == "kamiyadown", health["version"] as? String == "v2.4.0", health["protocolVersion"] as? Int == 2,
                  (health["dataDirId"] as? String) == (meta["dataDirId"] as? String) else { return }
            DispatchQueue.main.async {
                guard version == self.generation, !self.closing, self.origin == nil, process.isRunning else { return }
                self.timer?.invalidate(); self.origin = url; self.openUI(url)
            }
        }.resume()
    }
    private func openUI(_ url: URL) {
        let config = WKWebViewConfiguration(); config.websiteDataStore = ProcessInfo.processInfo.environment["KAMIYADOWN_ACCEPTANCE"] == "1" ? .nonPersistent() : .default(); config.mediaTypesRequiringUserActionForPlayback = []
        config.userContentController.addScriptMessageHandler(DirectoryPickerHandler(self), contentWorld: .page, name: "directoryPicker")
        config.userContentController.addScriptMessageHandler(DesktopNavigationHandler(self), contentWorld: .page, name: "desktopNavigation")
        config.userContentController.addScriptMessageHandler(AppearanceHandler(self), contentWorld: .page, name: "appearance")
        let appearanceJSON = String(data: try! JSONEncoder().encode(AppearanceStore.read(data)), encoding: .utf8)!
        let originJSON = String(data: try! JSONEncoder().encode("\(url.scheme!)://\(url.host!):\(url.port!)"), encoding: .utf8)!
        let appearanceScript = "if (window.top === window && location.origin === \(originJSON)) Object.defineProperty(window, 'kamiyadownAppearance', {value: \(appearanceJSON), writable: false, configurable: false});"
        config.userContentController.addUserScript(WKUserScript(source: appearanceScript, injectionTime: .atDocumentStart, forMainFrameOnly: true))
        web = WKWebView(frame: window.contentView!.bounds, configuration: config); web.autoresizingMask = [.width, .height]; web.navigationDelegate = self; web.uiDelegate = self
        window.contentView = web
        let fixture = ProcessInfo.processInfo.environment["KAMIYADOWN_ACCEPTANCE"] == "1" && CommandLine.arguments.contains("--acceptance-fixture")
        web.load(URLRequest(url: fixture ? url.appendingPathComponent("desktop-acceptance/index.html") : url))
    }
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool { true }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool { window.makeKeyAndOrderFront(nil); return true }
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if closing { return .terminateNow }; stopOwned { NSApp.reply(toApplicationShouldTerminate: true) }; return .terminateLater
    }
    private func stopOwned(_ done: @escaping () -> Void) {
        closing = true
        navigationReady = false; navigationBusy = false
        cancelDirectoryPanel()
        for download in Array(downloads.values) { download.cancel { _ in } }
        downloads.removeAll(); downloadOwners.removeAll(); downloadOrigins.removeAll()
        generation += 1; timer?.invalidate(); let process = child; child = nil
        try? input?.fileHandleForWriting.close(); input = nil
        DispatchQueue.global().async {
            // EOF invokes normal backend shutdown; force only our still-running child on timeout.
            if let process = process {
                let deadline = Date().addingTimeInterval(10)
                while process.isRunning && Date() < deadline { Thread.sleep(forTimeInterval: 0.1) }
                if process.isRunning { process.terminate(); Thread.sleep(forTimeInterval: 1) }
                if process.isRunning { Darwin.kill(process.processIdentifier, SIGKILL) }
            }
            DispatchQueue.main.async(execute: done)
        }
    }
    private func cancelDirectoryPanel() {
        guard let panel = directoryPanel else { return }
        directoryPanel = nil; panel.cancel(nil)
    }
    func webView(_ webView: WKWebView, didStartProvisionalNavigation navigation: WKNavigation!) {
        if webView === web { directoryDocument += 1; navigationLifecycle.provisional(); cancelDirectoryPanel() }
    }
    func webView(_ webView: WKWebView, didCommit navigation: WKNavigation!) {
        if webView === web { navigationLifecycle.committed() }
    }
    fileprivate func chooseDirectory(_ message: WKScriptMessage, reply: @escaping (Any?, String?) -> Void) {
        guard message.name == "directoryPicker", let origin = origin, let view = message.webView,
              let frameURL = message.frameInfo.request.url, let currentURL = view.url,
              let body = message.body as? [String: String], view.window === window, !closing, !errorVisible,
              DirectoryPickerPolicy.permits(body: body, origin: origin, frameURL: frameURL, currentURL: currentURL,
                  securityScheme: message.frameInfo.securityOrigin.protocol, securityHost: message.frameInfo.securityOrigin.host,
                  securityPort: message.frameInfo.securityOrigin.port, mainView: view === web,
                  mainFrame: message.frameInfo.isMainFrame, activeWindow: NSApp.isActive && NSApp.keyWindow === window) else {
            reply(["status": "unavailable"], nil); return
        }
        guard window.attachedSheet == nil, directoryGate.begin() else { reply(["status": "busy"], nil); return }
        let document = directoryDocument; let gate = directoryGate
        let panel = NSOpenPanel(); directoryPanel = panel
        panel.title = "选择下载文件夹"; panel.prompt = "选择"; panel.canChooseFiles = false
        panel.canChooseDirectories = true; panel.allowsMultipleSelection = false; panel.canCreateDirectories = true
        panel.beginSheetModal(for: window) { [weak self, weak view] response in
            defer { gate.end() }
            guard let self = self, let view = view else { reply(["status": "cancelled"], nil); return }
            let ownsPanel = self.directoryPanel === panel
            if ownsPanel { self.directoryPanel = nil }
            guard ownsPanel, response == .OK, !self.closing, self.directoryDocument == document,
                  view === self.web, view.window === self.window, self.origin == origin,
                  let currentURL = view.url, DesktopPolicy.owns(currentURL, origin: origin),
                  let selected = panel.url, selected.isFileURL else { reply(["status": "cancelled"], nil); return }
            reply(["status": "selected", "path": selected.path], nil)
        }
    }
    fileprivate func navigationDidBecomeReady(_ message: WKScriptMessage, reply: @escaping (Any?, String?) -> Void) {
        guard message.name == "desktopNavigation", let origin = origin, let view = message.webView,
              let frameURL = message.frameInfo.request.url, let currentURL = view.url,
              let body = message.body as? [String: String], view.window === window, window.contentView === view,
              !closing, !errorVisible,
              DesktopNavigationPolicy.accepts(body: body, origin: origin, frameURL: frameURL, currentURL: currentURL,
                  securityScheme: message.frameInfo.securityOrigin.protocol, securityHost: message.frameInfo.securityOrigin.host,
                  securityPort: message.frameInfo.securityOrigin.port, mainView: view === web, mainFrame: message.frameInfo.isMainFrame) else {
            reply(["status": "unavailable"], nil); return
        }
        navigationReady = true; reply(["status": "ready"], nil)
    }
    fileprivate func saveAppearance(_ message: WKScriptMessage, reply: @escaping (Any?, String?) -> Void) {
        guard message.name == "appearance", let origin = origin, let view = message.webView,
              let body = message.body as? [String: String], body.count == 2, body["action"] == "set", let value = body["value"], AppearanceStore.valid(value),
              view === web, view.window === window, window.contentView === view, !closing, !errorVisible, message.frameInfo.isMainFrame,
              let frameURL = message.frameInfo.request.url, let currentURL = view.url,
              DesktopPolicy.owns(frameURL, origin: origin), DesktopPolicy.owns(currentURL, origin: origin),
              message.frameInfo.securityOrigin.protocol == origin.scheme, message.frameInfo.securityOrigin.host == origin.host,
              message.frameInfo.securityOrigin.port == (origin.port ?? 80) else { reply(["status": "unavailable"], nil); return }
        do { try AppearanceStore.write(value, directory: data); reply(["status": "saved"], nil) }
        catch { reply(["status": "error"], nil) }
    }
    private var canNavigateMenu: Bool {
        guard let view = web, let main = window, let origin = origin, let url = view.url, let key = NSApp.keyWindow else { return false }
        let ownsKey = key === main || auxiliary[ObjectIdentifier(key)] === key
        return DesktopNavigationPolicy.canInvoke(ready: navigationReady, busy: navigationBusy, closing: closing,
            loading: view.isLoading, error: errorVisible || pageErrors.contains(ObjectIdentifier(main)),
            sheet: main.attachedSheet != nil || key.attachedSheet != nil,
            ownsMain: view.window === main && main.contentView === view, ownsURL: DesktopPolicy.owns(url, origin: origin),
            ownsKey: ownsKey, active: NSApp.isActive)
    }
    private func navigateMenu(_ command: DesktopCommand) {
        guard canNavigateMenu, let view = web, let origin = origin else { return }
        navigationBusy = true
        let document = directoryDocument
        window.deminiaturize(nil); window.makeKeyAndOrderFront(nil); window.makeFirstResponder(view)
        // A fixed function with a bounded command argument. Route IDs stay in the frontend.
        view.callAsyncJavaScript("if (typeof window.kamiyadownNavigate !== 'function') return 'unavailable'; return await window.kamiyadownNavigate(command);",
            arguments: ["command": command.rawValue], in: nil, in: .page) { [weak self, weak view] result in
            guard let self = self, let view = view, view === self.web, self.directoryDocument == document,
                  self.origin == origin, !self.closing, let currentURL = view.url,
                  DesktopPolicy.owns(currentURL, origin: origin) else { return }
            self.navigationBusy = false
            if case .success(let value) = result, let status = value as? String, ["done", "busy", "blocked"].contains(status) { return }
            self.navigationReady = false
            self.pageError(view, message: "页面导航暂时不可用，请重新加载后重试。")
        }
    }
    @objc private func newDownload() { navigateMenu(.newDownload) }
    @objc private func showTasks() { navigateMenu(.tasks) }
    @objc private func showSettings() { navigateMenu(.settings) }
    private var focusedWeb: WKWebView? { (NSApp.keyWindow?.contentView as? WKWebView) ?? web }
    @objc private func goBack() { focusedWeb?.goBack() }
    @objc private func goForward() { focusedWeb?.goForward() }
    @objc private func reloadPage() { focusedWeb?.reload() }
    @objc private func zoomIn() { if let view = focusedWeb { view.pageZoom = DesktopPolicy.zoom(view.pageZoom + 0.1) } }
    @objc private func zoomOut() { if let view = focusedWeb { view.pageZoom = DesktopPolicy.zoom(view.pageZoom - 0.1) } }
    @objc private func resetZoom() { focusedWeb?.pageZoom = 1 }
    func validateMenuItem(_ menuItem: NSMenuItem) -> Bool {
        if [#selector(newDownload), #selector(showTasks), #selector(showSettings)].contains(where: { menuItem.action == $0 }) { return canNavigateMenu }
        guard !errorVisible, let view = focusedWeb else { return false }
        if menuItem.action == #selector(goBack) { return view.canGoBack }
        if menuItem.action == #selector(goForward) { return view.canGoForward }
        return true
    }
    func windowWillClose(_ notification: Notification) {
        guard let closed = notification.object as? NSWindow else { return }
        let id = ObjectIdentifier(closed)
        if let view = closed.contentView as? WKWebView { view.stopLoading(); view.navigationDelegate = nil; view.uiDelegate = nil }
        for key in Array(downloadOwners.keys) where downloadOwners[key] === closed {
            downloads.removeValue(forKey: key)?.cancel { _ in }; downloadOwners.removeValue(forKey: key); downloadOrigins.removeValue(forKey: key)
        }
        auxiliary.removeValue(forKey: id); pageErrors.remove(id)
        if closed === window && !closing {
            cancelDirectoryPanel()
            for owned in Array(auxiliary.values) { owned.close() }
            NSApp.terminate(nil)
        }
    }
    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        guard let url = action.request.url, let origin = origin else { decisionHandler(.cancel); return }
        let popup = action.targetFrame == nil
        let route = DesktopPolicy.route(url, origin: origin, main: webView === web, popup: popup, top: action.targetFrame?.isMainFrame ?? true, user: action.navigationType == .linkActivated, download: action.shouldPerformDownload)
        switch route {
        case .allow: decisionHandler(.allow)
        case .download: decisionHandler(.download)
        case .mainWindow: decisionHandler(.cancel); web.load(action.request); window.makeKeyAndOrderFront(nil)
        case .auxiliary:
            if popup { decisionHandler(.allow) }
            else { decisionHandler(.cancel); _ = openAuxiliary(action.request) }
        case .block:
            decisionHandler(.cancel)
            if action.navigationType == .linkActivated { pageError(webView, message: "此链接无法在应用内打开。请返回继续操作。", retry: false) }
        }
    }
    @discardableResult private func openAuxiliary(_ request: URLRequest, configuration: WKWebViewConfiguration? = nil, load: Bool = true) -> WKWebView {
        let settings = configuration ?? WKWebViewConfiguration()
        if configuration == nil && ProcessInfo.processInfo.environment["KAMIYADOWN_ACCEPTANCE"] == "1" { settings.websiteDataStore = .nonPersistent() }
        let view = WKWebView(frame: .zero, configuration: settings); view.navigationDelegate = self; view.uiDelegate = self
        let w = NSWindow(contentRect: NSRect(x: 0,y: 0,width: 900,height: 720), styleMask: [.titled,.closable,.miniaturizable,.resizable], backing: .buffered, defer: false)
        w.title = "KamiyaDown"; w.contentView = view; w.delegate = self; w.isReleasedWhenClosed = false; auxiliary[ObjectIdentifier(w)] = w
        w.center(); w.makeKeyAndOrderFront(nil); if load { view.load(request) }; return view
    }
    func webView(_ webView: WKWebView, createWebViewWith configuration: WKWebViewConfiguration, for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        guard let url = action.request.url, let origin = origin else { return nil }
        switch DesktopPolicy.route(url, origin: origin, main: webView === web, popup: true, top: true, user: true, download: action.shouldPerformDownload) {
        case .mainWindow: web.load(action.request); window.makeKeyAndOrderFront(nil); return nil
        case .auxiliary: return openAuxiliary(action.request, configuration: configuration, load: false)
        case .allow where url.absoluteString == "about:blank": return openAuxiliary(action.request, configuration: configuration, load: false)
        default: return nil
        }
    }
    func webViewDidClose(_ webView: WKWebView) { if webView !== web { webView.window?.close() } }
    private func pageError(_ view: WKWebView, message: String, retry: Bool = true) {
        guard let owner = view.window else { return }; let id = ObjectIdentifier(owner)
        guard !closing, owner.isVisible, !pageErrors.contains(id), owner.attachedSheet == nil else { return }
        pageErrors.insert(id)
        let alert = NSAlert(); alert.messageText = "页面暂时无法打开"; alert.informativeText = message
        if retry { alert.addButton(withTitle: "重新加载"); alert.addButton(withTitle: "取消") } else { alert.addButton(withTitle: "确定") }
        alert.beginSheetModal(for: owner) { response in
            self.pageErrors.remove(id)
            if retry && response == .alertFirstButtonReturn && owner.isVisible { view.reload() }
        }
    }
    func webView(_ webView: WKWebView, decidePolicyFor response: WKNavigationResponse, decisionHandler: @escaping (WKNavigationResponsePolicy) -> Void) {
        if response.isForMainFrame, let http = response.response as? HTTPURLResponse, http.statusCode >= 400 {
            decisionHandler(.cancel)
            pageError(webView, message: "页面或文件暂时不可用（HTTP \(http.statusCode)）。请返回检查后重试。", retry: false)
            return
        }
        let disposition = (response.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Disposition")
        decisionHandler(DesktopPolicy.responseDownloads(disposition, canShow: response.canShowMIMEType) ? .download : .allow)
    }
    func webView(_ webView: WKWebView, navigationAction: WKNavigationAction, didBecome download: WKDownload) { keep(download, from: webView) }
    func webView(_ webView: WKWebView, navigationResponse: WKNavigationResponse, didBecome download: WKDownload) { keep(download, from: webView) }
    private func keep(_ download: WKDownload, from view: WKWebView) {
        guard let owner = view.window, !closing else { download.cancel { _ in }; return }
        let id = ObjectIdentifier(download); downloads[id] = download; downloadOwners[id] = owner; downloadOrigins[id] = view === web ? origin : view.url; download.delegate = self
    }
    func download(_ download: WKDownload, decideDestinationUsing response: URLResponse, suggestedFilename: String, completionHandler: @escaping (URL?) -> Void) {
        guard let owner = downloadOwners[ObjectIdentifier(download)], !closing else { completionHandler(nil); return }
        if let http = response as? HTTPURLResponse, !DesktopPolicy.validDownloadStatus(http.statusCode) {
            completionHandler(nil)
            if owner.isVisible && owner.attachedSheet == nil {
                let alert = NSAlert(); alert.messageText = "文件无法下载"; alert.informativeText = "请确认任务已完成且文件仍然存在，然后重试。"; alert.beginSheetModal(for: owner)
            }
            return
        }
        let panel = NSSavePanel(); panel.nameFieldStringValue = DesktopPolicy.safeFilename(suggestedFilename)
        guard owner.isVisible else { completionHandler(nil); return }
        panel.beginSheetModal(for: owner) { response in completionHandler(response == .OK ? panel.url : nil) }
    }
    func download(_ download: WKDownload, willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest, decisionHandler: @escaping (WKDownload.RedirectPolicy) -> Void) {
        guard let url = request.url, let expected = downloadOrigins[ObjectIdentifier(download)], DesktopPolicy.owns(url, origin: expected) else { decisionHandler(.cancel); return }
        decisionHandler(.allow)
    }
    func downloadDidFinish(_ download: WKDownload) { downloads.removeValue(forKey: ObjectIdentifier(download)); downloadOwners.removeValue(forKey: ObjectIdentifier(download)); downloadOrigins.removeValue(forKey: ObjectIdentifier(download)) }
    func download(_ download: WKDownload, didFailWithError error: Error, resumeData: Data?) {
        guard let owner = downloadOwners.removeValue(forKey: ObjectIdentifier(download)) else { downloads.removeValue(forKey: ObjectIdentifier(download)); downloadOrigins.removeValue(forKey: ObjectIdentifier(download)); return }
        downloadOrigins.removeValue(forKey: ObjectIdentifier(download))
        downloads.removeValue(forKey: ObjectIdentifier(download)); if closing || !owner.isVisible || (error as NSError).code == NSURLErrorCancelled { return }
        let a = NSAlert(); a.messageText = "文件保存失败"; a.informativeText = error.localizedDescription; a.beginSheetModal(for: owner)
    }
    func webView(_ webView: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        guard let owner = webView.window, !closing else { completionHandler(nil); return }
        let panel = NSOpenPanel(); panel.allowsMultipleSelection = parameters.allowsMultipleSelection; panel.canChooseDirectories = parameters.allowsDirectories
        panel.beginSheetModal(for: owner) { response in completionHandler(response == .OK ? panel.urls : nil) }
    }
    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        guard let owner = webView.window, !closing else { completionHandler(); return }
        let alert = NSAlert(); alert.messageText = message; alert.beginSheetModal(for: owner) { _ in completionHandler() }
    }
    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        guard let owner = webView.window, !closing else { completionHandler(false); return }
        let alert = NSAlert(); alert.messageText = message; alert.addButton(withTitle: "确定"); alert.addButton(withTitle: "取消"); alert.beginSheetModal(for: owner) { response in completionHandler(response == .alertFirstButtonReturn) }
    }
    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String, defaultText: String?, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (String?) -> Void) {
        guard let owner = webView.window, !closing else { completionHandler(nil); return }
        let alert = NSAlert(); alert.messageText = prompt; alert.addButton(withTitle: "确定"); alert.addButton(withTitle: "取消")
        let field = NSTextField(string: defaultText ?? ""); field.frame = NSRect(x: 0, y: 0, width: 300, height: 24); alert.accessoryView = field
        alert.beginSheetModal(for: owner) { response in completionHandler(response == .alertFirstButtonReturn ? field.stringValue : nil) }
    }
    func webView(_ webView: WKWebView, requestMediaCapturePermissionFor origin: WKSecurityOrigin, initiatedByFrame frame: WKFrameInfo, type: WKMediaCaptureType, decisionHandler: @escaping (WKPermissionDecision) -> Void) {
        decisionHandler(.deny)
    }
    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        if webView === web { navigationReady = false; navigationBusy = false }
        pageError(webView, message: "页面进程已退出，重新加载后可继续操作。")
    }
    func webView(_ webView: WKWebView, didFailProvisionalNavigation navigation: WKNavigation!, withError error: Error) {
        if !DesktopPolicy.ignoresNavigationError(domain: (error as NSError).domain, code: (error as NSError).code) { pageError(webView, message: "页面加载失败：\(error.localizedDescription)") }
    }
}
@main enum Main {
    static func main() { let app = NSApplication.shared; let delegate = Desktop(); app.setActivationPolicy(.regular); app.delegate = delegate; withExtendedLifetime(delegate) { app.run() } }
}
