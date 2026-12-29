import WebKit

@MainActor
final class OfflineContentRules {
  // WebKit URL filters do not support alternation. Keep each protocol family separate.
  private static let source = """
    [
      {"trigger":{"url-filter":"^https?:"},"action":{"type":"block"}},
      {"trigger":{"url-filter":"^wss?:"},"action":{"type":"block"}},
      {"trigger":{"url-filter":"^ftp:"},"action":{"type":"block"}},
      {"trigger":{"url-filter":"^file:"},"action":{"type":"block"}}
    ]
    """
  static let shared = OfflineContentRules { source in
    try await WKContentRuleListStore.default()?.compileContentRuleList(
      forIdentifier: "TapitOffline", encodedContentRuleList: source)
  }

  typealias Compile = @MainActor (String) async throws -> WKContentRuleList?
  private let compile: Compile
  private var compilation: Task<WKContentRuleList?, Never>?

  init(compile: @escaping Compile) {
    self.compile = compile
  }

  func load() async -> WKContentRuleList? {
    // A view may cancel its wait without cancelling other inline or fullscreen previews.
    if let compilation { return await compilation.value }
    let task = Task {
      let list = try? await compile(Self.source)
      if list == nil { compilation = nil }  // Allow the next request to retry.
      return list
    }
    compilation = task
    return await task.value
  }
}
