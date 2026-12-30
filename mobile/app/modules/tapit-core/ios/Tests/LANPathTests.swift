// Standalone Swift test with LANPath.swift. No permissions or real network required.
@main
enum LANPathTests {
  static func main() {
    let wifi: Set<String> = ["en0"]
    let a = "192.168.1.2/24", b = "10.0.0.8/16"
    func path(_ addresses: [String]) -> LANPath {
      LANPath(available: true, interfaces: wifi) { interfaces in
        precondition(interfaces == wifi)
        return addresses
      }
    }
    // A relay-only path needs no interface enumeration.
    let offline = LANPath(available: false, interfaces: wifi) { _ in fatalError() }
    let cellular = LANPath(available: true, interfaces: []) { _ in fatalError() }
    precondition(offline == cellular && cellular == path([]))
    precondition(path([a]) != cellular)
    precondition(path([a, b, a]) == path([b, a]))
    precondition(path([a]) != path(["192.168.1.3/24"]))
    precondition(path([a]) != path(["192.168.1.2/25"]))
    precondition(LANPath.prefix(address: 0xc0a80102, mask: 0xffffff00) == a)
    precondition(LANPath.prefix(address: 0x0a000008, mask: 0xffff0000) == b)
    precondition(LANPath.prefix(address: 0xac100102, mask: 0xfffff000) == "172.16.1.2/20")
    precondition(LANPath.prefix(address: 0xac200102, mask: 0xffffff00) == nil)
    precondition(LANPath.prefix(address: 0x7f000001, mask: 0xff000000) == nil)
    precondition(LANPath.prefix(address: 0x0a000008, mask: 0xff00ff00) == nil)
    precondition(LANPath.prefix(address: 0x0a000008, mask: 0xffffffff) == nil)
  }
}
