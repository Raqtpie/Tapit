import ExpoModulesCore
import UIKit
import WebKit

public final class TapitDocument: Module {
  public func definition() -> ModuleDefinition {
    Name("TapitDocument")
    View(OfflineDocument.self) {
      Events("onHeight")
      Prop("document") { (view: OfflineDocument, source: String) in view.display(source) }
      Prop("retryLabel") { (view: OfflineDocument, label: String) in view.retry.setTitle(label, for: .normal) }
    }
  }
}

final class OfflineDocument: ExpoView, WKNavigationDelegate {
  let onHeight = EventDispatcher()
  fileprivate let retry = UIButton(type: .system)
  private var web: WKWebView?
  private var observation: NSKeyValueObservation?
  private var pending: Task<Void, Never>?
  private var page: String?

  required init(appContext: AppContext? = nil) {
    super.init(appContext: appContext)
    retry.isHidden = true
    retry.configuration = .plain()
    retry.configuration?.image = UIImage(systemName: "arrow.clockwise")
    retry.configuration?.imagePadding = 6
    retry.addTarget(self, action: #selector(preparePreview), for: .touchUpInside)
    addSubview(retry)
  }

  override func didMoveToWindow() {
    super.didMoveToWindow()
    if window != nil {
      preparePreview()
      return
    }
    pending?.cancel()
    pending = nil
    observation?.invalidate()
    observation = nil
    web?.stopLoading()
    web?.navigationDelegate = nil
    web?.uiDelegate = nil
    web?.removeFromSuperview()
    web = nil
  }

  @objc private func preparePreview() {
    guard window != nil, page != nil, web == nil, pending == nil else { return }
    retry.isHidden = true
    pending = Task { [weak self] in
      let list = await OfflineContentRules.shared.load()
      guard !Task.isCancelled, let self, self.window != nil else { return }
      self.pending = nil
      guard let list else {
        self.retry.isHidden = false
        return
      }
      self.showPreview(using: list)
    }
  }

  private func showPreview(using list: WKContentRuleList) {
    // Install the subresource filter before creating a view capable of loading HTML.
    let config = WKWebViewConfiguration()
    config.userContentController.add(list)
    config.websiteDataStore = .nonPersistent()
    config.preferences.javaScriptCanOpenWindowsAutomatically = false
    let web = WKWebView(frame: bounds, configuration: config)
    self.web = web
    web.navigationDelegate = self
    web.isOpaque = false
    web.backgroundColor = .clear
    web.allowsLinkPreview = false
    addSubview(web)
    observation = web.observe(\.title, options: [.new]) { [weak self] view, _ in
      guard let self, self.web === view, self.window != nil else { return }
      if let title = view.title, title.hasPrefix("height-"),
         let height = Int(title.dropFirst(7)), (1...1200).contains(height) {
        self.onHeight(["height": height])
      }
    }
    if let page { web.loadHTMLString(page, baseURL: nil) }
  }

  override func layoutSubviews() {
    super.layoutSubviews()
    web?.frame = bounds
    retry.frame = bounds
  }

  func display(_ source: String) {
    guard page != source else { return }
    page = source
    if let web { web.loadHTMLString(source, baseURL: nil) }
    else { preparePreview() }
  }

  func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
               decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
    let url = action.request.url?.absoluteString
    let allowed = webView === web && window != nil && action.navigationType == .other
      && (url == "about:blank" || url == "about:srcdoc")
    decisionHandler(allowed ? .allow : .cancel)
  }
}
