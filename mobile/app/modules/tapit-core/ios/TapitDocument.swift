import ExpoModulesCore
import WebKit

public final class TapitDocument: Module {
  public func definition() -> ModuleDefinition {
    Name("TapitDocument")
    View(OfflineDocument.self) {
      Events("onHeight")
      Prop("document") { (view: OfflineDocument, source: String) in view.display(source) }
    }
  }
}

final class OfflineDocument: ExpoView, WKNavigationDelegate {
  let onHeight = EventDispatcher()
  private let web: WKWebView
  private var observation: NSKeyValueObservation?
  private var page: String?
  private var ready = false

  required init(appContext: AppContext? = nil) {
    let config = WKWebViewConfiguration()
    config.websiteDataStore = .nonPersistent()
    config.preferences.javaScriptCanOpenWindowsAutomatically = false
    web = WKWebView(frame: .zero, configuration: config)
    super.init(appContext: appContext)
    web.navigationDelegate = self
    web.isOpaque = false
    web.backgroundColor = .clear
    web.allowsLinkPreview = false
    addSubview(web)
    observation = web.observe(\.title, options: [.new]) { [weak self] view, _ in
      if let title = view.title, title.hasPrefix("height-"),
         let height = Int(title.dropFirst(7)), (1...1200).contains(height) {
        self?.onHeight(["height": height])
      }
    }
    // Filter subresources in addition to the iframe's own content policy.
    let rules = #"[{"trigger":{"url-filter":"^(https?|wss?|ftp|file):"},"action":{"type":"block"}}]"#
    WKContentRuleListStore.default().compileContentRuleList(forIdentifier: "TapitOffline", encodedContentRuleList: rules) { [weak self] list, _ in
      guard let self, let list else { return }
      self.web.configuration.userContentController.add(list)
      self.ready = true
      if let page = self.page { self.web.loadHTMLString(page, baseURL: nil) }
    }
  }

  override func layoutSubviews() {
    super.layoutSubviews()
    web.frame = bounds
  }

  func display(_ source: String) {
    guard page != source else { return }
    page = source
    if ready { web.loadHTMLString(source, baseURL: nil) }
  }

  func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
               decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
    let url = action.request.url?.absoluteString
    decisionHandler(action.navigationType == .other && (url == "about:blank" || url == "about:srcdoc") ? .allow : .cancel)
  }
}
