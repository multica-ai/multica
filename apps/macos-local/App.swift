import AppKit
import WebKit

@main
final class App: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate {
    static func main() {
        let delegate = App()
        let application = NSApplication.shared
        application.setActivationPolicy(.regular)
        application.delegate = delegate
        withExtendedLifetime(delegate) { application.run() }
    }

    var window: NSWindow!
    var web: WKWebView!
    let services = Process()
    let parent = Pipe()
    let status = NSTextField(labelWithString: "正在启动本地工作区")
    var terminating = false
    let test = CommandLine.arguments.contains("--verify-local")
    let qwenUpgrade = (Bundle.main.object(forInfoDictionaryKey: "MulticaQwenUpgrade") as? Bool) == true
    var qwenRelay: Bool {
        !qwenUpgrade && Bundle.main.url(forResource: "qwen-relay-pin", withExtension: "json") != nil
    }
    var testData: URL {
        let temporary = ProcessInfo.processInfo.environment["TMPDIR"] ?? NSTemporaryDirectory()
        return URL(fileURLWithPath: temporary).appendingPathComponent("feat_multica_native_verification")
    }
    var port: Int { test ? 39263 : qwenRelay ? 39266 : 39260 }

    func applicationDidFinishLaunching(_ note: Notification) {
        let menu = NSMenu()
        let item = NSMenuItem()
        menu.addItem(item)
        item.submenu = NSMenu()
        item.submenu?.addItem(withTitle: "退出 Multica Local", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        let edit = NSMenuItem()
        menu.addItem(edit)
        edit.submenu = NSMenu(title: "编辑")
        for (name, action, key) in [("撤销", "undo:", "z"), ("剪切", "cut:", "x"), ("复制", "copy:", "c"), ("粘贴", "paste:", "v"), ("全选", "selectAll:", "a")] {
            edit.submenu?.addItem(withTitle: name, action: Selector(action), keyEquivalent: key)
        }
        let windowMenu = NSMenu(title: "窗口")
        let windowItem = NSMenuItem()
        menu.addItem(windowItem)
        windowItem.submenu = windowMenu
        windowMenu.addItem(withTitle: "最小化", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        windowMenu.addItem(withTitle: "关闭窗口", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        NSApp.mainMenu = menu
        NSApp.windowsMenu = windowMenu
        window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1180, height: 800), styleMask: [.titled, .closable, .miniaturizable, .resizable], backing: .buffered, defer: false)
        window.isReleasedWhenClosed = false
        window.title = qwenRelay ? "Multica Local Qwen" : "Multica Local"
        window.center()
        status.frame = NSRect(x: 32, y: 35, width: 800, height: 24)
        window.contentView?.addSubview(status)
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
        let origin = "http://127.0.0.1:\(port)"
        let rule = #"[{"trigger":{"url-filter":"^https?://"},"action":{"type":"block"}},{"trigger":{"url-filter":"^wss?://"},"action":{"type":"block"}},{"trigger":{"url-filter":"^http://127\\.0\\.0\\.1:"# + String(port) + #"/"},"action":{"type":"ignore-previous-rules"}},{"trigger":{"url-filter":"^ws://127\\.0\\.0\\.1:"# + String(port) + #"/"},"action":{"type":"ignore-previous-rules"}}]"#
        WKContentRuleListStore.default().compileContentRuleList(forIdentifier: "MulticaLocal-\(port)", encodedContentRuleList: rule) { list, error in
            guard let list = list else { self.status.stringValue = error?.localizedDescription ?? "未能启用本地访问限制"; return }
            let config = WKWebViewConfiguration()
            config.userContentController.add(list)
            let bundle = Bundle.main
            if let version = bundle.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String,
               let build = bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String,
               let metadata = try? JSONEncoder().encode(["version": version, "build": build, "database": "SQLite"]) {
                let json = String(decoding: metadata, as: UTF8.self)
                config.userContentController.addUserScript(WKUserScript(
                    source: "if (location.origin === '\(origin)') window.multicaLocalApp = Object.freeze(\(json));",
                    injectionTime: .atDocumentStart, forMainFrameOnly: true))
            }
            config.userContentController.addScriptMessageHandler(ProjectFolder(port: self.port),
                contentWorld: .page, name: ProjectFolder.name)
            if self.test { config.websiteDataStore = .nonPersistent() }
            self.web = WKWebView(frame: self.window.contentView!.bounds, configuration: config)
            self.web.navigationDelegate = self
            self.web.uiDelegate = self
            self.start(origin)
        }
    }
    func start(_ origin: String) {
        let res = Bundle.main.resourceURL!
        let home = FileManager.default.urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
        let data = test ? testData : home.appendingPathComponent(qwenRelay ? "Multica Local Qwen" : "Multica Local")
        let stdout = Pipe()
        services.standardInput = parent
        services.standardOutput = stdout
        services.executableURL = res.appendingPathComponent("node")
        let mode = test ? "feat_multica_native_verify"
            : qwenUpgrade ? "multica_local_qwen_upgrade" : qwenRelay ? "multica_local_qwen" : "multica_local"
        services.arguments = [res.appendingPathComponent("runtime.mjs").path, data.path, String(port), mode]
        services.environment = ["HOME": NSHomeDirectory(), "PATH": "/usr/bin:/bin", "TMPDIR": NSTemporaryDirectory(), "SHELL": ProcessInfo.processInfo.environment["SHELL"] ?? "/bin/zsh"]
        services.terminationHandler = { _ in DispatchQueue.main.async {
            if self.terminating { NSApp.reply(toApplicationShouldTerminate: true) }
            else { self.status.stringValue = "本机服务已停止。日志：\(data.path)/service.log"; self.window.contentView = self.status }
        }}
        do { try services.run() } catch { status.stringValue = error.localizedDescription; return }
        DispatchQueue.global().async {
            var bytes = Data()
            while bytes.count < 1024 && !bytes.contains(10) {
                let chunk = stdout.fileHandleForReading.availableData
                if chunk.isEmpty { return }; bytes.append(chunk)
            }
            guard let s = String(data: bytes, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines),
                  s.hasPrefix(origin + "/login#"), let url = URL(string: s) else { return }
            DispatchQueue.main.async {
                guard !self.terminating else { return }
                self.window.contentView = self.web
                self.web.load(URLRequest(url: url))
            }
        }
    }
    func webView(_ view: WKWebView, decidePolicyFor action: WKNavigationAction, decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        if terminating {
            decisionHandler(action.targetFrame?.isMainFrame == true && action.request.url?.absoluteString == "about:blank" ? .allow : .cancel)
            return
        }
        guard let url = action.request.url, url.scheme == "http", url.host == "127.0.0.1", url.port == port else {
            decisionHandler(.cancel); return
        }
        if action.targetFrame == nil { view.load(action.request); decisionHandler(.cancel) }
        else { decisionHandler(.allow) }
    }
    func webView(_ view: WKWebView, runOpenPanelWith parameters: WKOpenPanelParameters, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping ([URL]?) -> Void) {
        let panel = NSOpenPanel()
        panel.allowsMultipleSelection = parameters.allowsMultipleSelection
        panel.beginSheetModal(for: window) { result in completionHandler(result == .OK ? panel.urls : nil) }
    }
    func webView(_ view: WKWebView, didFinish navigation: WKNavigation!) {
        guard test, view.url?.path.hasSuffix("/issues") == true else { return }
        view.evaluateJavaScript("document.body.innerText") { result, _ in
            if let text = result as? String, !text.isEmpty {
                try? text.write(to: self.testData.appendingPathComponent("board.txt"), atomically: true, encoding: .utf8)
            }
        }
        window.title = "Multica Local - verified board"
    }
    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        guard !terminating else { return false }
        if !flag { window?.makeKeyAndOrderFront(nil) }
        return true
    }
    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if terminating { return .terminateLater }
        guard services.isRunning else { return .terminateNow }
        terminating = true
        window?.orderOut(nil)
        // Unload the board so its realtime connection does not hold the web server's drain open.
        web?.load(URLRequest(url: URL(string: "about:blank")!))
        parent.fileHandleForWriting.closeFile()
        return .terminateLater
    }
}
