import AppKit
import WebKit

// Drives panels in this test window only. No Accessibility access or production test bridge.
@main
struct FolderUI {
    @MainActor static func main() {
        let input = FileHandle.standardInput.readDataToEndOfFile()
        let params = try! JSONDecoder().decode([String: String].self, from: input)
        let login = URL(string: params["login"]!)!
        precondition(login.host == "127.0.0.1" && login.port == 39266)
        let app = NSApplication.shared
        app.setActivationPolicy(.accessory)
        let config = WKWebViewConfiguration()
        config.websiteDataStore = .nonPersistent()
        let restart = params["phase"] == "restart"
        let selections: [String?] = restart ? [] : [params["repo"]!, params["plain"]!, nil]
        var processed = 0
        let picker = ProjectFolder(port: 39266) { panel, window, done in
            precondition(processed < selections.count && panel.canChooseDirectories && !panel.canChooseFiles)
            let choice = selections[processed]
            processed += 1
            fputs("Picker \(processed): \(choice == nil ? "cancel" : "select")\n", stderr)
            if let choice {
                // AppKit owns confirmation in a separate process. Supply the selected URL here.
                done(URL(fileURLWithPath: choice, isDirectory: true))
            } else {
                ProjectFolder.showSheet(panel, window, done)
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.4) {
                    precondition(window.attachedSheet === panel)
                    panel.cancel(nil)
                }
            }
        }
        config.userContentController.addScriptMessageHandler(picker, contentWorld: .page, name: ProjectFolder.name)
        let window = NSWindow(contentRect: NSRect(x: 0, y: 0, width: 1180, height: 800),
                              styleMask: [.titled, .closable], backing: .buffered, defer: false)
        let web = WKWebView(frame: window.contentView!.bounds, configuration: config)
        window.contentView = web
        window.title = "Multica folder verification"
        window.ignoresMouseEvents = true
        window.orderBack(nil)
        Task { @MainActor in
            do {
                let script = try String(contentsOfFile: params["uiScript"]!, encoding: .utf8)
                web.load(URLRequest(url: login))
                for _ in 0..<400 {
                    if web.url?.path.hasSuffix("/issues") == true { break }
                    try await Task.sleep(nanoseconds: 100_000_000)
                }
                guard web.url?.path.hasSuffix("/issues") == true else { throw failure("Fixture login failed") }
                let projects = login.deletingLastPathComponent().appendingPathComponent(params["slug"]!)
                    .appendingPathComponent("projects")
                let existing = projects.appendingPathComponent(params["existing"]!)
                let phases = restart ? [("restart", existing)] : [("attach", existing), ("create", projects)]
                for (phase, url) in phases {
                    fputs("Testing \(phase)\n", stderr)
                    web.load(URLRequest(url: url))
                    for _ in 0..<400 {
                        if web.url?.path == url.path && !web.isLoading { break }
                        try await Task.sleep(nanoseconds: 100_000_000)
                    }
                    _ = try await web.callAsyncJavaScript(script, arguments: [
                        "phase": phase, "plain": params["plain"]!, "repo": params["repo"]!
                    ], in: nil, contentWorld: .page)
                    print("WKWebView: \(phase) passed")
                }
                precondition(processed == selections.count)
                exit(0)
            } catch {
                let page = try? await web.evaluateJavaScript("document.body.innerText.slice(-1200)")
                fputs("Folder UI: \((error as NSError).userInfo), panels: \(processed); \(page ?? "")\n", stderr)
                exit(1)
            }
        }
        app.run()
    }

    static func failure(_ message: String) -> NSError {
        NSError(domain: "FolderUI", code: 1, userInfo: [NSLocalizedDescriptionKey: message])
    }
}
