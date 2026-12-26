import Observation
import SwiftUI
import WebKit

@MainActor @Observable
final class WebPageState {
    var background: UIColor = .systemBackground { didSet { backgroundChanged?() } }
    var hasContent = false { didSet { backgroundChanged?() } }
    @ObservationIgnored var backgroundChanged: (() -> Void)?
    var failure: String?
    @ObservationIgnored weak var webView: WKWebView?

    static let home: URL = {
        let value = Bundle.main.object(forInfoDictionaryKey: "MulticaServerURL") as? String
        return URL(string: value ?? "") ?? URL(string: "about:blank")!
    }()

    func reload() {
        failure = nil
        guard let webView else { return }
        if webView.url == nil || !hasContent {
            webView.load(URLRequest(url: Self.home))
        } else {
            webView.reload()
        }
    }
}

struct WebContainer: UIViewRepresentable {
    let state: WebPageState

    func makeCoordinator() -> WebCoordinator { WebCoordinator(state: state) }

    func makeUIView(context: Context) -> WKWebView {
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .default()
        configuration.allowsInlineMediaPlayback = true
        // Stops iOS zooming the page when a small input gets focus.
        let script = """
        (function () {
          function pin() {
            var m = document.querySelector('meta[name="viewport"]');
            if (m && m.content.indexOf('maximum-scale') < 0) m.content += ', maximum-scale=1';
          }
          pin();
          new MutationObserver(pin).observe(document.head, { childList: true, subtree: true });
        })();
        """
        configuration.userContentController.addUserScript(
            WKUserScript(source: script, injectionTime: .atDocumentEnd, forMainFrameOnly: true))

        // Reports the page's real background so the safe areas can match it. The
        // canvas turns any CSS colour syntax into plain RGB.
        let colour = """
        (function () {
          var canvas = document.createElement('canvas'); canvas.width = canvas.height = 1;
          var pen = canvas.getContext('2d', { willReadFrequently: true }), last = '', timer = 0;
          function send() {
            timer = 0;
            pen.clearRect(0, 0, 1, 1);
            pen.fillStyle = getComputedStyle(document.body).backgroundColor;
            pen.fillRect(0, 0, 1, 1);
            var d = pen.getImageData(0, 0, 1, 1).data, key = d.join();
            if (d[3] === 255 && key !== last) { last = key; webkit.messageHandlers.pageColor.postMessage([d[0], d[1], d[2]]); }
          }
          function later() { if (!timer) timer = setTimeout(send, 250); }
          new MutationObserver(later).observe(document.documentElement, { attributes: true, childList: true, subtree: true });
          matchMedia('(prefers-color-scheme: dark)').addEventListener('change', later);
          addEventListener('load', later);
          later();
        })();
        """
        configuration.userContentController.addUserScript(
            WKUserScript(source: colour, injectionTime: .atDocumentEnd, forMainFrameOnly: true))
        configuration.userContentController.add(context.coordinator, name: "pageColor")

        let webView = WKWebView(frame: .zero, configuration: configuration)
        webView.navigationDelegate = context.coordinator
        webView.uiDelegate = context.coordinator
        webView.allowsBackForwardNavigationGestures = true
        webView.allowsLinkPreview = false
        webView.isOpaque = false
        webView.backgroundColor = .clear
        webView.scrollView.contentInsetAdjustmentBehavior = .never
        webView.scrollView.bounces = false
        #if DEBUG
        webView.isInspectable = true
        #endif
        state.webView = webView
        webView.load(URLRequest(url: WebPageState.home))
        return webView
    }

    func updateUIView(_ webView: WKWebView, context: Context) {}
}
