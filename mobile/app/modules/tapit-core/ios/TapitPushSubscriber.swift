import ExpoModulesCore
import Foundation
import UIKit
import UserNotifications

@MainActor
public final class TapitPushSubscriber: ExpoAppDelegateSubscriber, UNUserNotificationCenterDelegate {
  private static let enabled = Bundle.main.object(forInfoDictionaryKey: "TapitAPNsEnabled") as? Bool == true
  private static var inbox = PushInbox()
  static weak var module: TapitModule?

  private enum Registration: Equatable {
    case idle, registering, ready(String), failed
  }
  private static var registration = Registration.idle
  private static var waiters: [UUID: CheckedContinuation<Void, Never>] = [:]

  public func application(
    _ application: UIApplication,
    didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
  ) -> Bool {
    if Self.enabled {
      let center = UNUserNotificationCenter.current()
      if center.delegate == nil { center.delegate = self }
    }
    return true
  }

  // UNNotificationSettings itself is not Sendable. Only pass the enum to the main actor.
  private nonisolated static func authorization(_ request: Bool) async throws -> UNAuthorizationStatus {
    let center = UNUserNotificationCenter.current()
    let auth = await center.notificationSettings().authorizationStatus
    guard request, auth == .notDetermined else { return auth }
    _ = try await center.requestAuthorization(options: [.alert, .sound])
    return await center.notificationSettings().authorizationStatus
  }

  static func status(requestPermission: Bool) async -> [String: String] {
    let unavailable = ["platform": "apns", "state": "unavailable"]
    guard enabled, UNUserNotificationCenter.current().delegate is TapitPushSubscriber,
          let auth = try? await authorization(requestPermission) else { return unavailable }
    switch auth {
    case .notDetermined, .denied:
      registration = .idle
      resumeWaiters()
      return ["platform": "apns", "state": auth == .denied ? "denied" : "prompt"]
    case .authorized, .provisional, .ephemeral:
      if registration == .idle || (registration == .failed && requestPermission) {
        registration = .registering
        UIApplication.shared.registerForRemoteNotifications()
      }
      // Only an explicit opt-in waits for the first token. APNs may not
      // answer while offline, so keep both this wait and JS work bounded.
      if requestPermission && registration == .registering {
        let id = UUID()
        await withCheckedContinuation { continuation in
          waiters[id] = continuation
          DispatchQueue.main.asyncAfter(deadline: .now() + 10) {
            waiters.removeValue(forKey: id)?.resume()
          }
        }
      }
      guard registration != .failed, registration != .idle else { return unavailable }
      var result = ["platform": "apns", "state": "granted"]
      if case .ready(let token) = registration { result["token"] = token }
      return result
    @unknown default: return unavailable
    }
  }

  public func applicationWillEnterForeground(_ application: UIApplication) {
    if Self.registration == .failed { Self.registration = .idle }
  }

  public func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken data: Data) {
    Self.update(data.isEmpty ? .failed : .ready(data.map { String(format: "%02x", $0) }.joined()))
  }

  public func application(_ application: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) {
    Self.update(.failed)
  }

  private static func update(_ newValue: Registration) {
    guard registration != .idle, registration != newValue else { return }
    registration = newValue
    resumeWaiters()
    module?.sendEvent("onPushToken")
  }

  private static func resumeWaiters() {
    let active = waiters.values
    waiters.removeAll()
    for waiter in active { waiter.resume() }
  }

  static func openSettings() async {
    guard enabled, let url = URL(string: UIApplication.openNotificationSettingsURLString) else { return }
    _ = await UIApplication.shared.open(url)
  }

  // SceneDelegate supplies the cold-start response. Never route a background
  // delivery, a dismissal, a local notification, or a custom action.
  public static func handle(_ response: UNNotificationResponse) {
    guard enabled, let tap = parse(response) else { return }
    receive(tap)
  }

  private nonisolated static func parse(_ response: UNNotificationResponse) -> PushInbox.Tap? {
    let notification = response.notification
    let request = notification.request
    guard response.actionIdentifier == UNNotificationDefaultActionIdentifier,
          request.trigger is UNPushNotificationTrigger else { return nil }
    return PushInbox.Tap(request.content.userInfo, identifier: request.identifier, delivered: notification.date)
  }

  public nonisolated func userNotificationCenter(
    _ center: UNUserNotificationCenter,
    didReceive response: UNNotificationResponse
  ) async {
    guard let tap = Self.parse(response) else { return }
    await Self.receive(tap)
  }

  private static func receive(_ tap: PushInbox.Tap) {
    if enabled && inbox.receive(tap) { module?.sendEvent("onPushRoute") }
  }

  static func takeRoute() -> String? { inbox.take() }
}
