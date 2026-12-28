import AVFoundation
import ExpoModulesCore
import ImageIO
import Vision

// Only a random one-shot reference crosses the view boundary.
enum Capture {
  private static let lock = NSLock()
  private static var pending: (ticket: String, value: String)?

  static func offer(_ value: String) -> String {
    let ticket = UUID().uuidString
    lock.withLock { pending = (ticket, value) }
    return ticket
  }
  static func take(_ ticket: String) -> String? {
    lock.withLock {
      guard let current = pending, current.ticket == ticket else { return nil }
      pending = nil
      return current.value
    }
  }
  static func clear() { lock.withLock { pending = nil } }

  static func image(_ path: String) -> String? {
    guard let url = URL(string: path), url.isFileURL,
          let cache = FileManager.default.urls(for: .cachesDirectory, in: .userDomainMask).first
    else { return nil }
    let file = url.resolvingSymlinksInPath().standardizedFileURL
    let root = cache.resolvingSymlinksInPath().appendingPathComponent("ImagePicker", isDirectory: true)
    guard file.deletingLastPathComponent().path == root.path,
          let info = try? file.resourceValues(forKeys: [.isRegularFileKey, .fileSizeKey]),
          info.isRegularFile == true, let bytes = info.fileSize, (1...41_943_040).contains(bytes),
          let source = CGImageSourceCreateWithURL(file as CFURL, nil) else { return nil }
    let options: [CFString: Any] = [
      kCGImageSourceCreateThumbnailFromImageAlways: true,
      kCGImageSourceCreateThumbnailWithTransform: true,
      kCGImageSourceThumbnailMaxPixelSize: 2048
    ]
    guard let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary)
    else { return nil }
    let request = VNDetectBarcodesRequest()
    request.symbologies = [.qr]
    do {
      try VNImageRequestHandler(cgImage: image, options: [:]).perform([request])
      guard request.results?.count == 1 else { return nil }
      return request.results?.first?.payloadStringValue
    } catch { return nil }
  }
}

// The system camera session is owned by a single background queue. All
// controls, including errors and cancellation, live in the translated RN view.
final class InvitationPreview: ExpoView, AVCaptureMetadataOutputObjectsDelegate {
  let onResult = EventDispatcher()
  private let queue = DispatchQueue(label: "dev.tapit.scanner", qos: .userInitiated)
  private let session = AVCaptureSession()
  private lazy var preview = AVCaptureVideoPreviewLayer(session: session)
  private var active = false
  private var configured = false

  required init(appContext: AppContext? = nil) {
    super.init(appContext: appContext)
    preview.videoGravity = .resizeAspectFill
    layer.addSublayer(preview)
  }

  override func layoutSubviews() {
    super.layoutSubviews()
    preview.frame = bounds
    guard let connection = preview.connection, connection.isVideoOrientationSupported,
          let orientation = window?.windowScene?.interfaceOrientation else { return }
    switch orientation {
    case .landscapeLeft: connection.videoOrientation = .landscapeLeft
    case .landscapeRight: connection.videoOrientation = .landscapeRight
    case .portraitUpsideDown: connection.videoOrientation = .portraitUpsideDown
    default: connection.videoOrientation = .portrait
    }
  }

  override func didMoveToWindow() {
    super.didMoveToWindow()
    let visible = window != nil
    if visible == active { return }
    active = visible
    queue.async { [self] in
      guard visible else {
        session.stopRunning()
        return
      }
      if !configured { configured = configure() }
      if configured { session.startRunning() }
      if !session.isRunning {
        DispatchQueue.main.async { [weak self] in self?.finish(nil) }
      }
    }
  }

  private func configure() -> Bool {
    guard AVCaptureDevice.authorizationStatus(for: .video) == .authorized,
          let camera = AVCaptureDevice.default(for: .video),
          let input = try? AVCaptureDeviceInput(device: camera), session.canAddInput(input)
    else { return false }
    let output = AVCaptureMetadataOutput()
    session.beginConfiguration()
    defer { session.commitConfiguration() }
    session.addInput(input)
    guard session.canAddOutput(output) else { session.removeInput(input); return false }
    session.addOutput(output)
    guard output.availableMetadataObjectTypes.contains(.qr) else {
      session.removeOutput(output)
      session.removeInput(input)
      return false
    }
    output.setMetadataObjectsDelegate(self, queue: .main)
    output.metadataObjectTypes = [.qr]
    return true
  }

  func metadataOutput(_ output: AVCaptureMetadataOutput, didOutput objects: [AVMetadataObject],
                      from connection: AVCaptureConnection) {
    guard objects.count == 1, let qr = objects.first as? AVMetadataMachineReadableCodeObject,
          qr.type == .qr, let value = qr.stringValue else { return }
    finish(value)
  }

  private func finish(_ value: String?) {
    guard active else { return }
    active = false
    queue.async { [session] in session.stopRunning() }
    if let value, value.utf8.count <= 2048 {
      onResult(["ticket": Capture.offer(value)])
    } else {
      onResult(["error": "scan_unavailable"])
    }
  }
}
