import SwiftUI

// A UIKit lifecycle, so the status bar can follow the page's colour without
// overriding the appearance the page itself sees.
@main
final class AppDelegate: UIResponder, UIApplicationDelegate {
    func application(_ application: UIApplication, configurationForConnecting session: UISceneSession,
                     options: UIScene.ConnectionOptions) -> UISceneConfiguration {
        let configuration = UISceneConfiguration(name: nil, sessionRole: session.role)
        configuration.delegateClass = SceneDelegate.self
        return configuration
    }
}

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    private let page = WebPageState()

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        guard let windowScene = scene as? UIWindowScene else { return }
        let window = UIWindow(windowScene: windowScene)
        window.rootViewController = RootController(page: page)
        window.makeKeyAndVisible()
        self.window = window
    }

    func sceneDidBecomeActive(_ scene: UIScene) {
        if page.failure != nil { page.reload() }
    }
}

final class RootController: UIHostingController<RootView> {
    private let page: WebPageState

    init(page: WebPageState) {
        self.page = page
        super.init(rootView: RootView(page: page))
        page.backgroundChanged = { [weak self] in self?.setNeedsStatusBarAppearanceUpdate() }
    }

    @available(*, unavailable)
    required dynamic init?(coder: NSCoder) { fatalError("init(coder:) is not used") }

    override var preferredStatusBarStyle: UIStatusBarStyle {
        guard page.hasContent else { return .default }
        return page.background.isDark ? .lightContent : .darkContent
    }
}

/// The server's own web app, full screen. The safe areas are painted with the
/// page's background so the notch and home indicator read as part of the page.
struct RootView: View {
    let page: WebPageState

    var body: some View {
        ZStack {
            Color(uiColor: page.background).ignoresSafeArea()
            WebContainer(state: page)
                .opacity(page.hasContent ? 1 : 0)
                .ignoresSafeArea(.keyboard)
            if let failure = page.failure {
                ContentUnavailableView {
                    Label("Can't reach Multica", systemImage: "wifi.exclamationmark")
                } description: {
                    Text("Check your connection and the server.\n\(failure)")
                } actions: {
                    Button("Try again") { page.reload() }
                        .buttonStyle(.borderedProminent)
                }
            } else if !page.hasContent {
                ProgressView()
            }
        }
    }
}

extension UIColor {
    var isDark: Bool {
        var red: CGFloat = 0, green: CGFloat = 0, blue: CGFloat = 0, alpha: CGFloat = 0
        getRed(&red, green: &green, blue: &blue, alpha: &alpha)
        return 0.299 * red + 0.587 * green + 0.114 * blue < 0.5
    }
}
