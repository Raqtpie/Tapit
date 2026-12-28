import Foundation

// Standalone swiftc test with PushInbox.swift. Uses no iOS runtime or push service.
@main
enum PushInboxTests {
  static func main() {
    let a = "0123456789abcdef0123456789abcdef"
    let b = String(repeating: "a", count: 32)
    let first = Date(timeIntervalSince1970: 1)
    let second = Date(timeIntervalSince1970: 2)
    func tap(_ info: [AnyHashable: Any], at date: Date = first) -> PushInbox.Tap? {
      PushInbox.Tap(info, identifier: "delivery", delivered: date)
    }
    for event in ["", "Approval", "approval ", "done\n", "other", false, 1] as [Any] {
      precondition(tap(["event": event, "route": a]) == nil)
    }
    for route in ["", String(a.dropLast()), a + "0", a.uppercased(), a + "\n",
                  String(a.dropLast()) + "\n", String(a.dropLast()) + "g",
                  String(repeating: "é", count: 16), 1, [a], NSNull()] as [Any] {
      precondition(tap(["event": "approval", "route": route]) == nil)
    }
    precondition(tap(["event": "done"]) == nil)
    precondition(tap(["route": a]) == nil)
    precondition(tap(["aps": ["event": "done", "route": a]]) == nil)

    let approval = tap(["event": "approval", "route": a, "aps": ["alert": "message"]])!
    let done = tap(["event": "done", "route": b], at: second)!
    var inbox = PushInbox()
    precondition(inbox.take() == nil)
    precondition(inbox.receive(approval))
    precondition(!inbox.receive(approval))
    precondition(inbox.take() == a)
    precondition(!inbox.receive(approval))
    precondition(inbox.take() == nil)
    precondition(inbox.receive(done))
    precondition(inbox.take() == b)
    precondition(inbox.take() == nil)
    // A pending navigation always follows the most recent tap.
    precondition(inbox.receive(approval))
    precondition(inbox.receive(done))
    precondition(inbox.take() == b)
    precondition(inbox.take() == nil)
  }
}
