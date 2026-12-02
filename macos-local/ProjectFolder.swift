import AppKit
import WebKit

final class ProjectFolder: NSObject, WKScriptMessageHandlerWithReply {
    static let name = "multicaProjectFolder"
    let port: Int
    typealias Present = (NSOpenPanel, NSWindow, @escaping (URL?) -> Void) -> Void
    private let present: Present

    init(port: Int, present: @escaping Present = ProjectFolder.showSheet) {
        self.port = port
        self.present = present
    }

    static func showSheet(_ panel: NSOpenPanel, _ window: NSWindow, _ done: @escaping (URL?) -> Void) {
        panel.beginSheetModal(for: window) { result in done(result == .OK ? panel.url : nil) }
    }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage,
                               replyHandler: @escaping (Any?, String?) -> Void) {
        let origin = message.frameInfo.securityOrigin
        guard message.frameInfo.isMainFrame, origin.protocol == "http", origin.host == "127.0.0.1",
              origin.port == port, message.body as? String == "pick" else {
            replyHandler(nil, "Unavailable"); return
        }
        guard let window = message.webView?.window, window.attachedSheet == nil else {
            replyHandler(["ok": false, "reason": "no_window"], nil); return
        }
        let panel = NSOpenPanel()
        panel.title = "选择项目文件夹"
        panel.canChooseDirectories = true
        panel.canChooseFiles = false
        panel.allowsMultipleSelection = false
        panel.canCreateDirectories = false
        present(panel, window) { url in
            guard let url else {
                replyHandler(["ok": false, "reason": "cancelled"], nil); return
            }
            // Validate the panel result here, never an arbitrary path supplied by a web page.
            replyHandler(["ok": true, "path": url.path, "basename": url.lastPathComponent,
                          "validation": Self.validate(url)], nil)
        }
    }

    static func validate(_ url: URL) -> [String: Any] {
        let fm = FileManager.default
        let path = url.resolvingSymlinksInPath().standardizedFileURL.path
        let protected = ["/", "/Users", "/Users/Shared", "/home", "/root", "/var", "/etc",
                         "/tmp", "/usr", "/opt", NSHomeDirectory()]
        if protected.contains(where: {
            URL(fileURLWithPath: $0).resolvingSymlinksInPath().standardizedFileURL.path == path
        }) {
            return ["ok": false, "reason": "error", "error": "请选择具体的项目文件夹，而不是主目录或系统目录。"]
        }
        var directory: ObjCBool = false
        guard fm.fileExists(atPath: path, isDirectory: &directory) else { return ["ok": false, "reason": "not_found"] }
        guard directory.boolValue else { return ["ok": false, "reason": "not_a_directory"] }
        guard fm.isReadableFile(atPath: path), fm.isExecutableFile(atPath: path) else {
            return ["ok": false, "reason": "not_readable"]
        }
        guard fm.isWritableFile(atPath: path) else { return ["ok": false, "reason": "not_writable"] }
        var dir = path
        while dir != "/" {
            // A linked worktree uses a .git file; an ordinary checkout uses a directory.
            if fm.fileExists(atPath: (dir as NSString).appendingPathComponent(".git")) {
                return ["ok": true, "is_git_repo": true]
            }
            dir = (dir as NSString).deletingLastPathComponent
        }
        return ["ok": true, "is_git_repo": false]
    }
}
