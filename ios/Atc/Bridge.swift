import UIKit
import WebKit

/// window.AtcApp for the page, what it routes through the app (CLAUDE.md, "Inside the app"): links to other
/// hosts open outside, atc's own files download into the share sheet. Only the server's own origin gets it,
/// and the app checks the frame's origin again on every message.
@MainActor
final class Bridge: NSObject, WKScriptMessageHandler {
    static let name = "atc"
    weak var shell: Shell?

    func install(on c: WKUserContentController, origin: String) {
        c.removeAllUserScripts()
        c.removeScriptMessageHandler(forName: Self.name)
        c.add(self, name: Self.name)
        let script = """
        (() => {
          if (self.origin !== \(json(origin))) return;
          const post = (name, args) => webkit.messageHandlers.\(Self.name).postMessage({ name, args: args.map(String) });
          const app = {};
          for (const n of ['openExternal', 'openInBrowser']) app[n] = (...a) => post(n, a);
          Object.defineProperty(self, 'AtcApp', { value: Object.freeze(app) });
        })();
        """
        c.addUserScript(WKUserScript(source: script, injectionTime: .atDocumentStart, forMainFrameOnly: true))
    }

    func userContentController(_ c: WKUserContentController, didReceive m: WKScriptMessage) {
        guard m.frameInfo.isMainFrame, originOf(m.frameInfo.securityOrigin) == shell?.origin,
              let body = m.body as? [String: Any], let name = body["name"] as? String,
              let url = (body["args"] as? [String])?.first.flatMap(URL.init(string:)) else { return }
        switch name {
        case "openExternal" where url.host?.lowercased() == Trust.host(Prefs.server):
            shell?.download(url)
        case "openExternal", "openInBrowser":
            UIApplication.shared.open(url)
        default:
            break
        }
    }
}

func originOf(_ o: WKSecurityOrigin) -> String {
    let port = o.port == 0 || o.port == (o.protocol == "https" ? 443 : 80) ? "" : ":\(o.port)"
    return "\(o.protocol)://\(o.host)\(port)"
}

func json(_ v: Any) -> String {
    let data = try? JSONSerialization.data(withJSONObject: v, options: [.fragmentsAllowed])
    return data.flatMap { String(data: $0, encoding: .utf8) } ?? "null"
}
