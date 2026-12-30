import AVFoundation
import ExpoModulesCore
import Foundation
import Network

private func callGo(_ command: JSONObject) throws -> JSONObject {
  let json = String(decoding: try encode(command), as: UTF8.self)
  guard let result = json.withCString({ tapit_call($0) }) else { throw Failure.invalid }
  defer { tapit_free(result) }
  return try parse(Data(bytes: result, count: strlen(result)))
}

public final class TapitModule: Module {
  private let control = DispatchQueue(label: "dev.tapit.control")
  private let network: OperationQueue = {
    let queue = OperationQueue()
    queue.name = "dev.tapit.network"
    queue.maxConcurrentOperationCount = 3
    return queue
  }()
  private let vault = Vault()
  private let pathMonitor = NWPathMonitor()
  private var previousPath: LANPath?
  private let uploads = UploadPicker()
  private let lock = NSLock()
  private var invitation: String?
  private var owners: [String: String] = [:]
  private var generation = 0
  private var disposed = false

  private func closeGo(_ handle: String) {
    _ = try? callGo(["op": "close", "handle": handle])
  }
  private func close(_ handle: String) {
    if lock.withLock({ owners.removeValue(forKey: handle) != nil }) { closeGo(handle) }
  }

  private func resolveDownloadDest(_ raw: String) -> String? {
    let url = raw.hasPrefix("file://") ? URL(string: raw) : URL(fileURLWithPath: raw)
    guard let target = url?.standardizedFileURL.resolvingSymlinksInPath() else { return nil }
    guard let caches = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first else { return nil }
    let base = caches.appendingPathComponent("tapit-replies", isDirectory: true).standardizedFileURL.resolvingSymlinksInPath().path
    let parent = target.deletingLastPathComponent().path
    guard parent == base || parent.hasPrefix(base + "/") else { return nil }
    return target.path
  }

  private func dispatch(_ input: JSONObject) throws -> JSONObject {
    let id = input["device"] as? String ?? ""
    let handle = input["handle"] as? String ?? ""
    switch input["op"] as? String {
    case "list":
      let devices = try lock.withLock { try vault.devices() }
      return ["devices": devices]
    case "inspect":
      lock.withLock { invitation = nil }
      var value: String?
      if let ticket = input["ticket"] as? String {
        value = Capture.take(ticket)
      } else if let uri = input["uri"] as? String {
        value = Capture.image(uri)
      }
      guard let raw = value, raw.utf8.count <= 2048 else { return ["error": "invalid_invite"] }
      let info = try callGo(["op": "inspect", "invite": raw])
      if info["error"] == nil { lock.withLock { if !disposed { invitation = raw } } }
      return info
    case "cancel":
      lock.withLock { invitation = nil }
      Capture.clear()
      return [:]
    case "pair":
      let raw: String? = lock.withLock {
        defer { invitation = nil }
        return invitation
      }
      guard let value = raw else { return ["error": "invalid_invite"] }
      var result = try callGo(["op": "pair", "invite": value, "name": "Tapit iOS"])
      guard let device = result["device"] as? String else { return result }
      result["name"] = input["name"] as? String ?? "Mac"
      do { try lock.withLock { try vault.put(device, result) } }
      catch { return ["error": "pair_unconfirmed"] }
      result.removeValue(forKey: "record")
      return result
    case "open":
      let preferLAN = input["prefer_lan"] as? Bool ?? false
      let (epoch, record, networks) = try lock.withLock {
        // An open can win the race with the monitor's first update.
        if preferLAN && previousPath == nil { previousPath = LANPath(pathMonitor.currentPath) }
        return (generation, try vault.record(id), previousPath?.prefixes ?? [])
      }
      var result = try callGo(["op": "open", "record": record, "prefer_lan": preferLAN, "networks": networks])
      let updated = result.removeValue(forKey: "record") as? String
      if let h = result["handle"] as? String {
        let stale = lock.withLock {
          if disposed || epoch != generation { return true }
          if let updated { try? vault.refresh(id, replacing: record, with: updated) }
          owners[h] = id
          return false
        }
        if stale { closeGo(h); return ["error": "offline"] }
      }
      return result
    case "request":
      guard lock.withLock({ owners[handle] != nil }) else { return ["error": "offline"] }
      let result = try callGo(input)
      if result["error"] != nil { close(handle) }
      return result
    case "download":
      guard lock.withLock({ owners[handle] != nil }) else { return ["error": "offline"] }
      guard let rawDest = input["dest"] as? String, let dest = resolveDownloadDest(rawDest) else {
        return ["file_error": "storage"]
      }
      var next = input
      next["dest"] = dest
      let result = try callGo(next)
      if result["error"] != nil { close(handle) }
      return result
    case "close":
      close(handle)
      return [:]
    case "forget":
      let handles = lock.withLock {
        generation += 1
        return owners.compactMap { $0.value == id ? $0.key : nil }
      }
      handles.forEach(close)
      try lock.withLock { try vault.delete(id) }
      return [:]
    default: return ["error": "invalid_frame"]
    }
  }

  public func definition() -> ModuleDefinition {
    Name("TapitCore")
    Constant("appVersion") {
      Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? ""
    }
    Events("onPushRoute", "onPushToken", "onNetworkChange")
    OnCreate {
      self.pathMonitor.pathUpdateHandler = { [weak self] path in
        guard let self else { return }
        let next = LANPath(path)
        let changed = self.lock.withLock {
          guard !self.disposed else { return false }
          defer { self.previousPath = next }
          return self.previousPath.map { $0 != next } ?? false
        }
        if changed { self.sendEvent("onNetworkChange", [:]) }
      }
      self.pathMonitor.start(queue: self.control)
      DispatchQueue.main.async { [weak self] in TapitPushSubscriber.module = self }
    }
    AsyncFunction("pushStatus") { (requestPermission: Bool) async -> [String: String] in
      await TapitPushSubscriber.status(requestPermission: requestPermission)
    }
    AsyncFunction("takePushRoute") { () async -> String? in
      await TapitPushSubscriber.takeRoute()
    }
    AsyncFunction("openPushSettings") { () async -> Void in
      await TapitPushSubscriber.openSettings()
    }
    AsyncFunction("requestCameraPermission") { (promise: Promise) in
      AVCaptureDevice.requestAccess(for: .video) { granted in
        promise.resolve(["granted": granted])
      }
    }
    View(InvitationPreview.self) { Events("onResult") }
    AsyncFunction("newUploadId") { () -> String in UploadStore.newID() }
    AsyncFunction("pickUploads") { (promise: Promise) in
      self.uploads.pick(from: self.appContext?.utilities?.currentViewController(), promise: promise)
    }.runOnQueue(DispatchQueue.main)
    AsyncFunction("stageImage") { (uri: String, name: String, mediaType: String, promise: Promise) in
      self.uploads.perform(promise) { try $0.image(uri, name: name, mediaType: mediaType) }
    }
    AsyncFunction("uploadBlock") { (id: String, offset: Int, promise: Promise) in
      self.uploads.perform(promise) { try $0.read(id: id, offset: offset) }
    }
    AsyncFunction("dropUpload") { (id: String, promise: Promise) in
      self.uploads.perform(promise) { $0.drop(id); return nil }
    }
    AsyncFunction("call") { (raw: String, promise: Promise) in
      guard let input = try? parse(Data(raw.utf8)) else {
        promise.resolve(#"{"error":"invalid_frame"}"#)
        return
      }
      let execute: @Sendable () -> Void = {
        do {
          let reply = try self.dispatch(input)
          promise.resolve(String(decoding: try encode(reply), as: UTF8.self))
        } catch { promise.resolve(#"{"error":"storage"}"#) }
      }
      switch input["op"] as? String {
      case "open", "pair", "request", "download": self.network.addOperation(execute)
      default: self.control.async(execute: execute)
      }
    }
    OnDestroy {
      self.pathMonitor.cancel()
      DispatchQueue.main.async { [weak self] in
        if TapitPushSubscriber.module === self { TapitPushSubscriber.module = nil }
      }
      self.uploads.close()
      let handles = self.lock.withLock {
        self.disposed = true
        self.invitation = nil
        return Array(self.owners.keys)
      }
      Capture.clear()
      self.control.async { handles.forEach(self.close) }
    }
  }
}
