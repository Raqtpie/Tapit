import CryptoKit
import Darwin
import Foundation
import UniformTypeIdentifiers

private let blockSize = 128 * 1024
private let byteLimit = 128 * 1024 * 1024
private let unsafeName = CharacterSet.controlCharacters
  .union(CharacterSet(charactersIn: "/\\:*?\"<>|\u{2028}\u{2029}"))

private func fileLabel(_ value: String) -> String {
  let cleaned = value.components(separatedBy: unsafeName).joined(separator: "_")
    .trimmingCharacters(in: .whitespacesAndNewlines)
  var name = cleaned[...]
  while name.last == "." || name.last == " " { name.removeLast() }
  guard !name.isEmpty else { return "file" }
  if name.utf8.count <= 255 { return String(name) }
  let ext = (String(name) as NSString).pathExtension
  let suffix = !ext.isEmpty && ext.utf8.count <= 32 ? "." + ext : ""
  var result = ""
  for char in name {
    if result.utf8.count + String(char).utf8.count + suffix.utf8.count > 255 { break }
    result.append(char)
  }
  return (result.isEmpty ? "file" : result) + suffix
}

private func mimeType(_ value: String) -> String {
  let type = value.components(separatedBy: ";")[0].trimmingCharacters(in: .whitespaces).lowercased()
  let pattern = #"^[a-z0-9][a-z0-9_.+-]*/[a-z0-9][a-z0-9_.+-]*\z"#
  guard type.utf8.count <= 255, type.range(of: pattern, options: .regularExpression) != nil else {
    return "application/octet-stream"
  }
  return type
}

enum UploadError: Error { case invalid }

// Access is serialized by the module on the upload queue. A draft keeps only
// file descriptors to private, unlinked copies. It never modifies the source.
final class UploadStore {
  private var files: [String: FileHandle] = [:]
  private var closed = false
  private let cache = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask)[0]
    .resolvingSymlinksInPath().standardizedFileURL

  static func newID() -> String {
    UUID().uuidString.replacingOccurrences(of: "-", with: "").lowercased()
  }

  private func snapshot(url: URL, name: String, mediaType: String, remaining: inout Int) throws -> [String: Any] {
    guard !closed, url.isFileURL,
          try url.resourceValues(forKeys: [.isRegularFileKey]).isRegularFile == true
    else { throw UploadError.invalid }
    let input = try FileHandle(forReadingFrom: url)
    defer { try? input.close() }
    let id = Self.newID()
    let path = cache.appendingPathComponent("tapit-upload-" + id).path
    let descriptor = Darwin.open(path, O_RDWR | O_CREAT | O_EXCL | O_CLOEXEC, 0o600)
    guard descriptor >= 0 else { throw UploadError.invalid }
    let file = FileHandle(fileDescriptor: descriptor, closeOnDealloc: true)
    defer { if files[id] == nil { try? file.close() } }
    guard Darwin.unlink(path) == 0 else { throw UploadError.invalid }
    var sha = SHA256()
    var size = 0
    while try autoreleasepool(invoking: { () throws -> Bool in
      guard let data = try input.read(upToCount: 65536), !data.isEmpty else { return false }
      guard data.count <= remaining else { throw UploadError.invalid }
      try file.write(contentsOf: data)
      sha.update(data: data)
      size += data.count
      remaining -= data.count
      return true
    }) {}
    guard size > 0 else { throw UploadError.invalid }
    files[id] = file
    let digest = sha.finalize().map { String(format: "%02x", $0) }.joined()
    return ["id": id, "name": fileLabel(name), "size": size,
            "media_type": mimeType(mediaType), "sha256": digest]
  }

  func image(_ source: String, name: String, mediaType: String) throws -> [String: Any] {
    guard let url = URL(string: source), url.isFileURL, (url.host ?? "").isEmpty else { throw UploadError.invalid }
    let file = url.resolvingSymlinksInPath().standardizedFileURL
    let root = cache.appendingPathComponent("ImagePicker", isDirectory: true)
    guard file.deletingLastPathComponent().path == root.path else { throw UploadError.invalid }
    let type = UTType(filenameExtension: file.pathExtension)?.preferredMIMEType ?? mediaType
    guard type.lowercased().hasPrefix("image/") else { throw UploadError.invalid }
    var remaining = byteLimit
    return try snapshot(url: file, name: name.isEmpty ? file.lastPathComponent : name,
                        mediaType: type, remaining: &remaining)
  }

  func documents(_ urls: [URL]) throws -> [[String: Any]] {
    guard urls.count <= 16 else { throw UploadError.invalid }
    let previous = Set(files.keys)
    var remaining = byteLimit
    do {
      return try urls.map { url in
        let granted = url.startAccessingSecurityScopedResource()
        defer { if granted { url.stopAccessingSecurityScopedResource() } }
        var result: [String: Any]?
        var error: NSError?
        NSFileCoordinator().coordinate(readingItemAt: url, options: .withoutChanges, error: &error) { source in
          let type = UTType(filenameExtension: source.pathExtension)?.preferredMIMEType
          result = try? self.snapshot(url: source, name: source.lastPathComponent,
                                      mediaType: type ?? "application/octet-stream", remaining: &remaining)
        }
        guard let result, error == nil else { throw UploadError.invalid }
        return result
      }
    } catch {
      Set(files.keys).subtracting(previous).forEach(drop)
      throw error
    }
  }

  func read(id: String, offset: Int) throws -> String {
    guard let file = files[id], offset >= 0, offset < byteLimit else { throw UploadError.invalid }
    try file.seek(toOffset: UInt64(offset))
    guard let bytes = try file.read(upToCount: blockSize), !bytes.isEmpty else { throw UploadError.invalid }
    return bytes.base64EncodedString()
  }

  func drop(_ id: String) { try? files.removeValue(forKey: id)?.close() }

  func close() {
    closed = true
    files.values.forEach { try? $0.close() }
    files.removeAll()
  }
}
