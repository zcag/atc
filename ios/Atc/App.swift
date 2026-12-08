import UIKit
import UserNotifications

@main
final class AppDelegate: UIResponder, UIApplicationDelegate, UNUserNotificationCenterDelegate {
    func application(_ app: UIApplication, didFinishLaunchingWithOptions options: [UIApplication.LaunchOptionsKey: Any]?) -> Bool {
        UNUserNotificationCenter.current().delegate = self
        if Prefs.server != nil { Push.start() }
        return true
    }

    func application(_ app: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken token: Data) { Push.token(token) }
    func application(_ app: UIApplication, didFailToRegisterForRemoteNotificationsWithError error: Error) { Push.failed(error) }

    /// The page shows what waits on you itself, so a push for an open app only lands in the list.
    func userNotificationCenter(_ c: UNUserNotificationCenter, willPresent n: UNNotification) async -> UNNotificationPresentationOptions {
        n.request.content.categoryIdentifier == "ring" ? [.banner, .sound, .list] : [.list]
    }

    func userNotificationCenter(_ c: UNUserNotificationCenter, didReceive r: UNNotificationResponse) async {
        guard let path = await Push.act(r) else { return }
        await MainActor.run { SceneDelegate.shell?.open(path) }
    }
}

final class SceneDelegate: UIResponder, UIWindowSceneDelegate {
    var window: UIWindow?
    @MainActor static weak var shell: Shell?

    func scene(_ scene: UIScene, willConnectTo session: UISceneSession, options: UIScene.ConnectionOptions) {
        guard let scene = scene as? UIWindowScene else { return }
        let shell = Shell()
        Self.shell = shell
        let w = UIWindow(windowScene: scene)
        w.rootViewController = shell
        w.makeKeyAndVisible()
        window = w
        if let item = options.shortcutItem { shortcut(item) }
        options.urlContexts.first.map { link($0.url) }
    }

    func scene(_ scene: UIScene, openURLContexts contexts: Set<UIOpenURLContext>) {
        contexts.first.map { link($0.url) }
    }

    func windowScene(_ s: UIWindowScene, performActionFor item: UIApplicationShortcutItem, completionHandler: @escaping (Bool) -> Void) {
        shortcut(item)
        completionHandler(true)
    }

    /// atc://pair pairs this device, atc://open opens a page on the server it uses.
    @MainActor private func link(_ url: URL) {
        if let p = Pairing(url) { Self.shell?.pair(p) } else if let path = Pairing.openPath(url) { Self.shell?.open(path) }
    }

    /// Home Screen quick actions: a page, or Change server.
    @MainActor private func shortcut(_ item: UIApplicationShortcutItem) {
        if item.type == "server" { Self.shell?.setup() } else { Self.shell?.open(item.type) }
    }
}
