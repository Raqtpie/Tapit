import ExpoModulesCore
import UIKit
import UniformTypeIdentifiers

final class UploadPicker: NSObject, UIDocumentPickerDelegate, UIAdaptivePresentationControllerDelegate {
  private let queue = DispatchQueue(label: "dev.tapit.uploads", qos: .userInitiated)
  private let store = UploadStore()
  private var pending: Promise?
  private weak var presented: UIDocumentPickerViewController?

  func perform(_ promise: Promise, _ body: @escaping (UploadStore) throws -> Any?) {
    queue.async {
      do { promise.resolve(try body(self.store)) }
      catch { promise.reject("ERR_UPLOAD", "Unable to read the selected file") }
    }
  }

  // Presentation and all picker state changes take place on the main queue.
  func pick(from presenter: UIViewController?, promise: Promise) {
    guard let presenter, pending == nil, presenter.viewIfLoaded?.window != nil,
          presenter.presentedViewController == nil else {
      promise.reject("ERR_PICKER", "File picker unavailable")
      return
    }
    let picker = UIDocumentPickerViewController(forOpeningContentTypes: [.data], asCopy: false)
    pending = promise
    presented = picker
    picker.delegate = self
    picker.allowsMultipleSelection = true
    picker.presentationController?.delegate = self
    presenter.present(picker, animated: true)
  }

  func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) {
    guard controller === presented, let promise = pending else { return }
    pending = nil
    presented = nil
    perform(promise) { try $0.documents(urls) }
  }

  func documentPickerWasCancelled(_ controller: UIDocumentPickerViewController) {
    guard controller === presented, let promise = pending else { return }
    pending = nil
    presented = nil
    promise.resolve([] as [[String: Any]])
  }

  func presentationControllerDidDismiss(_ controller: UIPresentationController) {
    if let picker = controller.presentedViewController as? UIDocumentPickerViewController {
      documentPickerWasCancelled(picker)
    }
  }

  func close() {
    DispatchQueue.main.async {
      self.pending = nil
      self.presented?.dismiss(animated: false)
      self.presented = nil
    }
    queue.async { self.store.close() }
  }
}
