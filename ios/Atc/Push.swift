import UIKit
import UserNotifications

/// Notifications through APNs: the device token is registered with atc as the endpoint apns:<token>, and the
/// actions answer the way the Android app's do: a reply goes to the session, a permission is answered once.
@MainActor
enum Push {
    static var changed: () -> Void = {}

    private static var endpoint: String? {
        guard let t = Prefs.deviceToken else { return nil }
        let env = Bundle.main.object(forInfoDictionaryKey: "AtcPushEnvironment") as? String
        return (env == "sandbox" ? "apns-sandbox:" : "apns:") + t
    }

    static func start() {
        UNUserNotificationCenter.current().setNotificationCategories(categories)
        UNUserNotificationCenter.current().requestAuthorization(options: [.alert, .sound, .badge]) { ok, _ in
            Task { @MainActor in
                if ok { UIApplication.shared.registerForRemoteNotifications() }
                changed()
            }
        }
    }

    static func token(_ data: Data) {
        Prefs.deviceToken = data.map { String(format: "%02x", $0) }.joined()
        sync()
    }

    static func failed(_ error: Error) {
        Prefs.pushError = error.localizedDescription
        changed()
    }

    /// Registers once per server and token; needs the sign-in, so it runs again on every page load.
    static func sync() {
        guard let server = Prefs.server, let endpoint, Prefs.registered != "\(server) \(endpoint)", Prefs.cookie != nil else { return }
        Task {
            do {
                try await Api.post("/api/push/register", ["endpoint": endpoint, "name": UIDevice.current.name])
                Prefs.registered = "\(server) \(endpoint)"
                Prefs.pushError = nil
            } catch let e as Api.Failure where e.status == 401 {
            } catch {
                Prefs.pushError = error.localizedDescription
            }
            changed()
        }
    }

    static func forget() {
        guard let endpoint, Prefs.registered != nil else { return }
        Prefs.registered = nil
        Task { try? await Api.post("/api/push/unregister", ["endpoint": endpoint]) }
    }

    private static var categories: Set<UNNotificationCategory> {
        let reply = UNTextInputNotificationAction(identifier: "reply", title: "Reply", options: [], textInputButtonTitle: "Send", textInputPlaceholder: "Message")
        let allow = UNNotificationAction(identifier: "allow", title: "Allow once", options: [.authenticationRequired])
        let deny = UNNotificationAction(identifier: "deny", title: "Deny", options: [.destructive])
        let answer = UNNotificationAction(identifier: "answer", title: "Answer", options: [.foreground])
        func cat(_ id: String, _ actions: [UNNotificationAction]) -> UNNotificationCategory {
            UNNotificationCategory(identifier: id, actions: actions, intentIdentifiers: [], options: [])
        }
        return [cat("reply", [reply]), cat("permission", [allow, deny]), cat("ring", [answer])]
    }

    /// Carries out an action. Returns the page to open, if any.
    static func act(_ r: UNNotificationResponse) async -> String? {
        let content = r.notification.request.content
        let atc = content.userInfo["atc"] as? [String: Any] ?? [:]
        let page = atc["url"] as? String
        do {
            switch r.actionIdentifier {
            case "reply":
                guard let text = (r as? UNTextInputNotificationResponse)?.userText.trimmingCharacters(in: .whitespacesAndNewlines), !text.isEmpty,
                      let session = atc["session"] as? String else { return nil }
                try await Api.post("/api/sessions/\(escaped(session))/send", ["text": text])
                note(content, "Sent: \(text)")
            case "allow", "deny":
                guard let ask = atc["ask"] as? [String: Any], let url = askURL(ask) else { return page }
                try await Api.post(url, r.actionIdentifier == "allow" ? ["reply": "once"] : ["reject": true])
            case UNNotificationDefaultActionIdentifier, "answer":
                return page
            default:
                return nil
            }
        } catch {
            note(content, "\(r.actionIdentifier == "reply" ? "Not sent" : "Not answered"): \(error.localizedDescription)")
        }
        return nil
    }

    /// POST /api/sessions/{sid}/asks/{id}?via=push&key=, which refuses once the session asks something else.
    private static func askURL(_ a: [String: Any]) -> String? {
        guard let sid = a["sid"] as? String, let id = a["id"] as? String, let key = a["key"] as? String else { return nil }
        var url = "/api/sessions/\(escaped(sid))/asks/\(escaped(id))?via=push&key=\(escaped(key))"
        if let host = a["host"] as? String, !host.isEmpty { url += "&host=\(escaped(host))" }
        return url
    }

    private static func escaped(_ s: String) -> String { s.addingPercentEncoding(withAllowedCharacters: .alphanumerics) ?? s }

    private static func note(_ about: UNNotificationContent, _ body: String) {
        let c = UNMutableNotificationContent()
        c.title = about.title
        c.body = body
        c.threadIdentifier = about.threadIdentifier
        c.userInfo = about.userInfo
        UNUserNotificationCenter.current().add(UNNotificationRequest(identifier: UUID().uuidString, content: c, trigger: nil))
    }
}
