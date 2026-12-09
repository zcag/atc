import SwiftUI
import UIKit
import WebKit

/// The web client in a web view, with what a browser tab lacks around it: the server's address asked once, its
/// private certificate trusted once, an offline screen that retries on its own, and links to other hosts opened
/// outside.
@MainActor
final class Shell: UIViewController, WKNavigationDelegate, WKUIDelegate, WKDownloadDelegate {
    private var web: WKWebView?
    private var cover: UIViewController?
    private let bridge = Bridge()
    private var retry: Timer?
    private var pending: String?

    var origin: String? { Prefs.server.flatMap(URL.init(string:)).map { u in
        let port = u.port.map { ":\($0)" } ?? ""
        return "\(u.scheme ?? "https")://\(u.host ?? "")\(port)"
    } }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = UIColor(named: "Board")
        bridge.shell = self
        NotificationCenter.default.addObserver(forName: UserDefaults.didChangeNotification, object: nil, queue: .main) { [weak self] _ in
            MainActor.assumeIsolated { self?.rescale() }
        }
        if let server = Prefs.server { browse(server + (pending ?? "/")) } else { setup() }
        pending = nil
    }

    override var keyCommands: [UIKeyCommand]? {
        [UIKeyCommand(title: "Reload", action: #selector(reload), input: "r", modifierFlags: .command),
         UIKeyCommand(title: "Larger", action: #selector(larger), input: "=", modifierFlags: .command),
         UIKeyCommand(title: "Smaller", action: #selector(smaller), input: "-", modifierFlags: .command),
         UIKeyCommand(title: "Actual Size", action: #selector(actualSize), input: "0", modifierFlags: .command)]
    }

    @objc func larger() { Prefs.zoom = ((Prefs.zoom + 0.05) * 100).rounded() / 100 }
    @objc func smaller() { Prefs.zoom = ((Prefs.zoom - 0.05) * 100).rounded() / 100 }
    @objc func actualSize() { Prefs.zoom = 1 }

    private static func scale(_ z: Double) -> String {
        """
        (() => { const z = '\(z)';
        document.querySelector('meta[name=viewport]')?.setAttribute('content', `width=device-width, initial-scale=${z}, minimum-scale=${z}, maximum-scale=${z}, viewport-fit=cover, interactive-widget=resizes-content`) })()
        """
    }

    private func scripts(on c: WKUserContentController) {
        if let origin { bridge.install(on: c, origin: origin) }
        c.addUserScript(WKUserScript(source: Shell.scale(Prefs.zoom), injectionTime: .atDocumentEnd, forMainFrameOnly: true))
    }

    private func rescale() {
        guard let web else { return }
        scripts(on: web.configuration.userContentController)
        js(Shell.scale(Prefs.zoom))
    }

    @objc func reload() { web?.reload() }

    func js(_ code: String) { web?.evaluateJavaScript(code) }

    /// Opens path on the server: a route of the page in place when it is loaded, else as a page.
    func open(_ path: String) {
        guard path.hasPrefix("/"), !path.hasPrefix("//") else { return }
        guard let server = Prefs.server, let web else { pending = path; return }
        if let hash = path.wholeMatch(of: /\/(#.*)/)?.1, web.url?.absoluteString.hasPrefix(server) == true {
            js("location.hash = \(json(String(hash)))")
        } else {
            web.load(URLRequest(url: URL(string: server + path)!))
        }
    }

    /// An atc://pair link: claims the code, then signs the web view in with the token it gives.
    func pair(_ p: Pairing) {
        Task {
            do {
                let (token, anchor) = try await p.claim()
                adopt(p.url, anchor: anchor, token: token)
            } catch {
                let a = UIAlertController(title: "Pairing failed", message: error.localizedDescription, preferredStyle: .alert)
                a.addAction(UIAlertAction(title: "OK", style: .default))
                topmost.present(a, animated: true)
            }
        }
    }

    /// One of atc's own files, fetched with the sign-in and handed to the share sheet.
    func download(_ url: URL) {
        web?.startDownload(using: URLRequest(url: url)) { [weak self] d in d.delegate = self }
    }

    // MARK: Setup

    func setup() {
        web?.removeFromSuperview()
        web = nil
        present(SetupView(current: Prefs.server) { [weak self] url in self?.adopt(url) })
    }

    private func adopt(_ url: String, anchor: Data? = nil, token: String? = nil) {
        if Prefs.server != url {
            Push.forget()
            Prefs.anchor = nil
            Prefs.cookie = nil
            Prefs.registered = nil
        }
        Prefs.server = url
        if let anchor { Prefs.anchor = anchor }
        dismissCover()
        Push.start()
        var props: [HTTPCookiePropertyKey: Any] = [.name: "atc", .value: token ?? "", .domain: Trust.host(url) ?? "", .path: "/",
                                                   .expires: Date().addingTimeInterval(400 * 86400), .sameSitePolicy: "Strict"]
        if url.hasPrefix("https://") { props[.secure] = "TRUE" }
        guard let token, let cookie = HTTPCookie(properties: props) else { return browse(url + "/") }
        Prefs.cookie = "atc=\(token)"
        WKWebsiteDataStore.default().httpCookieStore.setCookie(cookie) { [weak self] in self?.browse(url + "/") }
    }

    private func browse(_ url: String) {
        let config = WKWebViewConfiguration()
        config.allowsInlineMediaPlayback = true
        config.mediaTypesRequiringUserActionForPlayback = []
        config.applicationNameForUserAgent = "AtcAppIOS/\(Bundle.main.infoDictionary?["CFBundleVersion"] ?? "0")"
        scripts(on: config.userContentController)
        let w = WKWebView(frame: view.bounds, configuration: config)
        w.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        w.isOpaque = false
        w.backgroundColor = view.backgroundColor
        w.scrollView.contentInsetAdjustmentBehavior = .never
        w.scrollView.bounces = false
        w.isInspectable = true
        w.navigationDelegate = self
        w.uiDelegate = self
        view.insertSubview(w, at: 0)
        web = w
        w.load(URLRequest(url: URL(string: url)!))
    }

    // MARK: Navigation

    func webView(_ w: WKWebView, respondTo c: URLAuthenticationChallenge) async -> (URLSession.AuthChallengeDisposition, URLCredential?) {
        guard let trust = c.protectionSpace.serverTrust else { return (.performDefaultHandling, nil) }
        if Trust.accepts(c) { return (.useCredential, URLCredential(trust: trust)) }
        guard c.protectionSpace.host.lowercased() == Trust.host(Prefs.server), let server = Prefs.server,
              let ca = await Trust.candidates(server: server, trust: trust).first, await askTrust(ca) else { return (.cancelAuthenticationChallenge, nil) }
        Prefs.anchor = ca
        return Trust.validates(trust, ca) ? (.useCredential, URLCredential(trust: trust)) : (.cancelAuthenticationChallenge, nil)
    }

    private func askTrust(_ ca: Data) async -> Bool {
        await withCheckedContinuation { done in
            let a = UIAlertController(title: "Trust this server?", message: "\(Trust.host(Prefs.server) ?? "") is signed by \(Trust.subject(ca)), which this device does not know.\n\nSHA-256 \(Trust.fingerprint(ca))\n\nTrust it only if this is your server's authority. Every certificate it signs will be accepted, so renewals keep working.", preferredStyle: .alert)
            a.addAction(UIAlertAction(title: "Cancel", style: .cancel) { _ in done.resume(returning: false) })
            a.addAction(UIAlertAction(title: "Trust", style: .default) { _ in done.resume(returning: true) })
            topmost.present(a, animated: true)
        }
    }

    func webView(_ w: WKWebView, decidePolicyFor a: WKNavigationAction) async -> WKNavigationActionPolicy {
        guard let url = a.request.url else { return .cancel }
        if a.shouldPerformDownload { return .download }
        let ours = url.host?.lowercased() == Trust.host(Prefs.server) || url.scheme == "about" || url.scheme == "blob" || url.scheme == "data"
        if a.targetFrame?.isMainFrame != false && !ours {
            await UIApplication.shared.open(url)
            return .cancel
        }
        return .allow
    }

    func webView(_ w: WKWebView, decidePolicyFor r: WKNavigationResponse) async -> WKNavigationResponsePolicy {
        let attachment = ((r.response as? HTTPURLResponse)?.value(forHTTPHeaderField: "Content-Disposition") ?? "").lowercased().hasPrefix("attachment")
        return attachment || !r.canShowMIMEType ? .download : .allow
    }

    func webView(_ w: WKWebView, navigationAction: WKNavigationAction, didBecome d: WKDownload) { d.delegate = self }
    func webView(_ w: WKWebView, navigationResponse: WKNavigationResponse, didBecome d: WKDownload) { d.delegate = self }

    func webView(_ w: WKWebView, didFinish n: WKNavigation!) {
        reachable()
        w.configuration.websiteDataStore.httpCookieStore.getAllCookies { cookies in
            let host = Trust.host(Prefs.server) ?? ""
            let mine = cookies.filter { host.hasSuffix($0.domain.trimmingCharacters(in: CharacterSet(charactersIn: "."))) }
            Prefs.cookie = mine.isEmpty ? nil : mine.map { "\($0.name)=\($0.value)" }.joined(separator: "; ")
            Push.sync()
        }
    }

    func webView(_ w: WKWebView, didFailProvisionalNavigation n: WKNavigation!, withError e: Error) {
        let code = (e as NSError).code
        if code == NSURLErrorCancelled || code == 102 { return }
        unreachable(e.localizedDescription)
    }

    func webViewWebContentProcessDidTerminate(_ w: WKWebView) { w.reload() }

    // MARK: Windows and panels

    func webView(_ w: WKWebView, createWebViewWith c: WKWebViewConfiguration, for a: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        if let url = a.request.url { UIApplication.shared.open(url) }
        return nil
    }

    func webView(_ w: WKWebView, runJavaScriptAlertPanelWithMessage m: String, initiatedByFrame f: WKFrameInfo) async {
        await withCheckedContinuation { done in
            let a = UIAlertController(title: nil, message: m, preferredStyle: .alert)
            a.addAction(UIAlertAction(title: "OK", style: .default) { _ in done.resume() })
            topmost.present(a, animated: true)
        }
    }

    func webView(_ w: WKWebView, runJavaScriptConfirmPanelWithMessage m: String, initiatedByFrame f: WKFrameInfo) async -> Bool {
        await withCheckedContinuation { done in
            let a = UIAlertController(title: nil, message: m, preferredStyle: .alert)
            a.addAction(UIAlertAction(title: "Cancel", style: .cancel) { _ in done.resume(returning: false) })
            a.addAction(UIAlertAction(title: "OK", style: .default) { _ in done.resume(returning: true) })
            topmost.present(a, animated: true)
        }
    }

    func webView(_ w: WKWebView, decideMediaCapturePermissionsFor o: WKSecurityOrigin, initiatedBy f: WKFrameInfo, type: WKMediaCaptureType) async -> WKPermissionDecision {
        originOf(o) == origin ? .grant : .prompt
    }

    // MARK: Downloads, handed to the share sheet

    private var downloads: [WKDownload: URL] = [:]

    func download(_ d: WKDownload, decideDestinationUsing r: URLResponse, suggestedFilename name: String) async -> URL? {
        let dir = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try? FileManager.default.createDirectory(at: dir, withIntermediateDirectories: true)
        let to = dir.appendingPathComponent(name)
        downloads[d] = to
        return to
    }

    func downloadDidFinish(_ d: WKDownload) {
        guard let file = downloads.removeValue(forKey: d) else { return }
        let share = UIActivityViewController(activityItems: [file], applicationActivities: nil)
        share.popoverPresentationController?.sourceView = view
        share.popoverPresentationController?.sourceRect = CGRect(x: view.bounds.midX, y: view.bounds.midY, width: 0, height: 0)
        topmost.present(share, animated: true)
    }

    func download(_ d: WKDownload, didFailWithError e: Error, resumeData: Data?) { downloads[d] = nil }

    // MARK: Offline

    private func unreachable(_ why: String) {
        retry?.invalidate()
        retry = Timer.scheduledTimer(withTimeInterval: 10, repeats: false) { [weak self] _ in Task { @MainActor in self?.web?.reload() } }
        guard cover == nil else { return }
        present(OfflineView(host: Trust.host(Prefs.server) ?? "", why: why, retry: { [weak self] in self?.web?.reload() }, change: { [weak self] in self?.setup() }))
    }

    private func reachable() {
        retry?.invalidate()
        if cover != nil, Prefs.server != nil { dismissCover() }
    }

    private func present<V: View>(_ v: V) {
        dismissCover()
        let h = UIHostingController(rootView: v)
        h.overrideUserInterfaceStyle = .dark
        h.view.backgroundColor = view.backgroundColor
        addChild(h)
        h.view.frame = view.bounds
        h.view.autoresizingMask = [.flexibleWidth, .flexibleHeight]
        view.addSubview(h.view)
        h.didMove(toParent: self)
        cover = h
    }

    private func dismissCover() {
        cover?.willMove(toParent: nil)
        cover?.view.removeFromSuperview()
        cover?.removeFromParent()
        cover = nil
    }

    private var topmost: UIViewController {
        var c: UIViewController = self
        while let p = c.presentedViewController { c = p }
        return c
    }
}

/// The server's address, a URL with http or https and no trailing slash.
func serverUrl(_ input: String) -> String? {
    var s = input.trimmingCharacters(in: .whitespacesAndNewlines)
    while s.hasSuffix("/") { s.removeLast() }
    return s.wholeMatch(of: /https?:\/\/[^\/\s?#]+(\/\S*)?/) != nil ? s : nil
}

struct SetupView: View {
    let current: String?
    let done: (String) -> Void
    @State private var text = ""
    @State private var bad = false
    @FocusState private var focused: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("atc server").font(.title.bold())
            Text("Scan the QR code from Settings › Devices or `atc pair` with the Camera app, which pairs this device. Or enter the address you open atc at and sign in with a token on the next screen.").foregroundStyle(.secondary)
            TextField("https://atc.example", text: $text)
                .textContentType(.URL).keyboardType(.URL).textInputAutocapitalization(.never).autocorrectionDisabled()
                .textFieldStyle(.roundedBorder).focused($focused).onSubmit(go)
            if bad { Text("Enter a URL starting with https:// or http://").foregroundStyle(.red).font(.footnote) }
            Button("Continue", action: go).buttonStyle(.borderedProminent)
        }
        .frame(maxWidth: 480)
        .padding(24)
        .onAppear {
            text = current ?? "https://"
            focused = true
        }
    }

    private func go() {
        guard let url = serverUrl(text) else { bad = true; return }
        done(url)
    }
}

struct OfflineView: View {
    let host: String
    let why: String
    let retry: () -> Void
    let change: () -> Void

    var body: some View {
        VStack(spacing: 16) {
            Text("Can't reach atc").font(.title.bold())
            Text("\(host) did not answer (\(why)).\n\nIf you reach it over Tailscale, check that Tailscale is connected. atc retries on its own and opens as soon as the server answers.")
                .multilineTextAlignment(.center).foregroundStyle(.secondary)
            Button("Retry now", action: retry).buttonStyle(.borderedProminent)
            Button("Change server", action: change)
        }
        .frame(maxWidth: 480)
        .padding(24)
    }
}
