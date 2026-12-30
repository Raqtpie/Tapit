import Foundation
import Security

typealias JSONObject = [String: Any]
enum Failure: Error { case invalid }

func encode(_ object: JSONObject) throws -> Data {
  try JSONSerialization.data(withJSONObject: object)
}
func parse(_ data: Data) throws -> JSONObject {
  guard let object = try JSONSerialization.jsonObject(with: data) as? JSONObject else { throw Failure.invalid }
  return object
}

// Calls are serialized with the handle table. An unbacked installation marker
// prevents this installation from adopting a previous installation's bindings.
final class Vault {
  private var service: String?
  private func namespace() throws -> String {
    if let service { return service }
    let fm = FileManager.default
    let base = try fm.url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
    var root = base.appendingPathComponent("TapitLocal", isDirectory: true)
    try fm.createDirectory(at: root, withIntermediateDirectories: true)
    var flags = URLResourceValues()
    flags.isExcludedFromBackup = true
    try root.setResourceValues(flags)
    let marker = root.appendingPathComponent("installation")
    if !fm.fileExists(atPath: marker.path) {
      try Data(UUID().uuidString.utf8).write(to: marker, options: [.withoutOverwriting])
    }
    let id = try String(contentsOf: marker, encoding: .utf8)
    guard UUID(uuidString: id) != nil else { throw Failure.invalid }
    let name = "dev.tapit.devices.v1." + id
    service = name
    return name
  }

  private func key(_ id: String? = nil) throws -> [CFString: Any] {
    var query: [CFString: Any] = [
      kSecClass: kSecClassGenericPassword, kSecAttrService: try namespace(),
      kSecAttrSynchronizable: false
    ]
    if let id {
      guard !id.isEmpty else { throw Failure.invalid }
      query[kSecAttrAccount] = id
    }
    return query
  }

  func put(_ id: String, _ value: JSONObject) throws {
    let query = try key(id)
    let attributes: [CFString: Any] = [
      kSecAttrAccessible: kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
      kSecValueData: try encode(value)
    ]
    // Preserve the previous pairing if replacement fails. Writes are serialized.
    let update = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
    if update == errSecSuccess { return }
    guard update == errSecItemNotFound else { throw Failure.invalid }
    let item = query.merging(attributes) { _, new in new }
    guard SecItemAdd(item as CFDictionary, nil) == errSecSuccess else { throw Failure.invalid }
  }

  private func get(_ id: String) throws -> JSONObject {
    var query = try key(id)
    query[kSecReturnData] = true
    var result: CFTypeRef?
    guard SecItemCopyMatching(query as CFDictionary, &result) == errSecSuccess,
          let data = result as? Data else { throw Failure.invalid }
    let item = try parse(data)
    guard item["device"] as? String == id, let value = item["record"] as? String, !value.isEmpty
    else { throw Failure.invalid }
    return item
  }

  func record(_ id: String) throws -> String {
    guard let record = try get(id)["record"] as? String else { throw Failure.invalid }
    return record
  }

  func refresh(_ id: String, replacing old: String, with record: String) throws {
    var item = try get(id)
    guard item["record"] as? String == old else { return }
    item["record"] = record
    try put(id, item)
  }

  func devices() throws -> [JSONObject] {
    var query = try key()
    query[kSecMatchLimit] = kSecMatchLimitAll
    query[kSecReturnAttributes] = true
    var result: CFTypeRef?
    let status = SecItemCopyMatching(query as CFDictionary, &result)
    if status == errSecItemNotFound { return [] }
    guard status == errSecSuccess, let entries = result as? [[CFString: Any]] else { throw Failure.invalid }
    return entries.compactMap { attributes in
      guard let id = attributes[kSecAttrAccount] as? String else { return nil }
      guard let item = try? get(id), item["pin"] is String, item["relay"] is String else {
        return ["device": id, "locked": true]
      }
      return item.filter { ["device", "name", "pin", "relay"].contains($0.key) }
    }
  }

  func delete(_ id: String) throws {
    let query = try key(id)
    let status = SecItemDelete(query as CFDictionary)
    guard status == errSecSuccess || status == errSecItemNotFound else { throw Failure.invalid }
  }
}
