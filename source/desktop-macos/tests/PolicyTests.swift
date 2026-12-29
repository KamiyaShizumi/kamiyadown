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
  print("PASS: \(count) production policy checks; no GUI or network")
 }
}
