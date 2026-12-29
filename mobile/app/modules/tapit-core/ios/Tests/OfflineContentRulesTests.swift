import WebKit

// Standalone macOS swiftc test with OfflineContentRules.swift. No page or network request.
@main
enum OfflineContentRulesTests {
  @MainActor
  static func main() async throws {
    let files = FileManager.default
    let directory = files.temporaryDirectory.appendingPathComponent(UUID().uuidString, isDirectory: true)
    try files.createDirectory(at: directory, withIntermediateDirectories: false)
    defer { try? files.removeItem(at: directory) }
    let store = WKContentRuleListStore(url: directory)!

    var attempts = 0
    let cache = OfflineContentRules { source in
      attempts += 1
      if attempts == 1 { throw CocoaError(.fileWriteUnknown) }
      if attempts == 2 { return nil }
      let rules = try JSONSerialization.jsonObject(with: Data(source.utf8)) as! [[String: [String: String]]]
      func blocked(_ url: String) -> Bool {
        rules.contains {
          $0["action"]?["type"] == "block" &&
            url.range(of: $0["trigger"]!["url-filter"]!, options: .regularExpression) != nil
        }
      }
      for scheme in ["http", "https", "ws", "wss", "ftp", "file"] {
        precondition(blocked(scheme + "://example.test"))
      }
      for url in ["about:blank", "about:srcdoc", "data:,hello", "blob:null/image"] {
        precondition(!blocked(url))
      }
      // Use WebKit itself as its supported regex subset differs from Foundation's.
      return try await store.compileContentRuleList(forIdentifier: "Test", encodedContentRuleList: source)
    }

    let failed = await cache.load()
    let missing = await cache.load()
    precondition(failed == nil && missing == nil && attempts == 2)

    let removed = Task { await cache.load() }
    let inline = Task { await cache.load() }
    let fullscreen = Task { await cache.load() }
    removed.cancel()
    let first = await inline.value
    let second = await fullscreen.value
    let later = await cache.load()
    precondition(first != nil && first === second && first === later)
    precondition(attempts == 3)
  }
}
