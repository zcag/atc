import Foundation
import UIKit
import Security

/// What the app keeps between starts. The sign-in cookie lives in the Keychain, so notification actions can
/// sign their requests while the web view is not running.
enum Prefs {
    private static let d = UserDefaults.standard

    static var server: String? {
        get { d.string(forKey: "server") }
        set { d.set(newValue, forKey: "server") }
    }
    /// The certificate authority trusted for the server, DER.
    static var anchor: Data? {
        get { d.data(forKey: "anchor") }
        set { d.set(newValue, forKey: "anchor") }
    }
    static var deviceToken: String? {
        get { d.string(forKey: "deviceToken") }
        set { d.set(newValue, forKey: "deviceToken") }
    }
    /// The server and endpoint last stored with /api/push/register.
    static var registered: String? {
        get { d.string(forKey: "registered") }
        set { d.set(newValue, forKey: "registered") }
    }
    static var pushError: String? {
        get { d.string(forKey: "pushError") }
        set { d.set(newValue, forKey: "pushError") }
    }
    static var zoom: Double {
        get { d.object(forKey: "zoom") as? Double ?? (UIDevice.current.userInterfaceIdiom == .pad ? 0.85 : 1) }
        set { d.set(min(max(newValue, 0.5), 2), forKey: "zoom") }
    }
    static var cookie: String? {
        get { Keychain.get("cookie").flatMap { String(data: $0, encoding: .utf8) } }
        set { Keychain.set("cookie", newValue?.data(using: .utf8)) }
    }
}

enum Keychain {
    private static func query(_ key: String) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: "atc", kSecAttrAccount as String: key]
    }

    static func set(_ key: String, _ data: Data?) {
        SecItemDelete(query(key) as CFDictionary)
        guard let data else { return }
        var q = query(key)
        q[kSecValueData as String] = data
        q[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        SecItemAdd(q as CFDictionary, nil)
    }

    static func get(_ key: String) -> Data? {
        var q = query(key)
        q[kSecReturnData as String] = true
        var out: AnyObject?
        return SecItemCopyMatching(q as CFDictionary, &out) == errSecSuccess ? out as? Data : nil
    }
}
