import Foundation

// Only a user tap can populate this one-shot inbox. Do not keep the APNs payload.
struct PushInbox {
  struct Tap: Sendable {
    let route: String
    let identifier: String
    let delivered: Date

    init?(_ info: [AnyHashable: Any], identifier: String, delivered: Date) {
      guard let event = info["event"] as? String, event == "approval" || event == "done",
            let value = info["route"] as? String, value.utf8.count == 32,
            value.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }) else { return nil }
      self.route = value
      self.identifier = identifier
      self.delivered = delivered
    }
  }

  private var pending: String?
  private var lastDelivery: (identifier: String, delivered: Date)?

  mutating func receive(_ tap: Tap) -> Bool {
    // A cold launch can reach both the scene and the notification center delegate.
    if let lastDelivery, lastDelivery == (tap.identifier, tap.delivered) { return false }
    lastDelivery = (tap.identifier, tap.delivered)
    pending = tap.route
    return true
  }

  mutating func take() -> String? {
    defer { pending = nil }
    return pending
  }
}
