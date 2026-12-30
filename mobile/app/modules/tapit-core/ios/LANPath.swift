import Darwin
import Network

// Compare the actual IPv4 routes that can carry a LAN connection. Changes to
// DNS, path cost or Low Data Mode alone should not interrupt a healthy link.
struct LANPath: Equatable {
  let prefixes: [String]

  init(_ path: NWPath) {
    let eligible = path.availableInterfaces.filter { interface in
      (interface.type == .wifi || interface.type == .wiredEthernet) && path.usesInterfaceType(interface.type)
    }
    self.init(available: path.status == .satisfied && path.supportsIPv4,
              interfaces: Set(eligible.map(\.name)), addresses: Self.addresses)
  }

  init(available: Bool, interfaces: Set<String>, addresses: (Set<String>) -> [String]) {
    prefixes = available && !interfaces.isEmpty ? Set(addresses(interfaces)).sorted() : []
  }

  private static func addresses(_ interfaces: Set<String>) -> [String] {
    var head: UnsafeMutablePointer<ifaddrs>?
    guard getifaddrs(&head) == 0, let start = head else { return [] }
    defer { freeifaddrs(start) }
    var result: [String] = []
    var current = head
    while let entry = current?.pointee {
      current = entry.ifa_next
      let flags = Int32(bitPattern: entry.ifa_flags)
      guard flags & IFF_UP != 0, flags & IFF_BROADCAST != 0,
            flags & (IFF_LOOPBACK | IFF_POINTOPOINT) == 0,
            interfaces.contains(String(cString: entry.ifa_name)),
            let address = entry.ifa_addr, address.pointee.sa_family == AF_INET,
            let mask = entry.ifa_netmask else { continue }
      func value(_ p: UnsafeMutablePointer<sockaddr>) -> UInt32 {
        p.withMemoryRebound(to: sockaddr_in.self, capacity: 1) { UInt32(bigEndian: $0.pointee.sin_addr.s_addr) }
      }
      if let prefix = prefix(address: value(address), mask: value(mask)) { result.append(prefix) }
    }
    return result
  }

  static func prefix(address: UInt32, mask: UInt32) -> String? {
    let a = address >> 24, b = (address >> 16) & 255, bits = mask.nonzeroBitCount
    guard a == 10 || (a == 172 && (16...31).contains(b)) || (a == 192 && b == 168),
          (8...30).contains(bits), mask == UInt32.max << (32 - bits) else { return nil }
    return "\(a).\(b).\((address >> 8) & 255).\(address & 255)/\(bits)"
  }
}
