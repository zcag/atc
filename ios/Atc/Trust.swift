import CryptoKit
import Foundation
import Security

/// The server's certificate: trusted by the system, or by the authority the user chose once (Caddy's internal CA),
/// so every certificate it signs later, renewals included, is accepted.
enum Trust {
    static func host(_ server: String?) -> String? { server.flatMap { URL(string: $0)?.host?.lowercased() } }

    /// Whether challenge's chain is trusted: by the system, or for server's host by anchor.
    static func accepts(_ challenge: URLAuthenticationChallenge, server: String? = Prefs.server, anchor: Data? = Prefs.anchor) -> Bool {
        guard challenge.protectionSpace.authenticationMethod == NSURLAuthenticationMethodServerTrust,
              let trust = challenge.protectionSpace.serverTrust else { return false }
        if SecTrustEvaluateWithError(trust, nil) { return true }
        guard challenge.protectionSpace.host.lowercased() == host(server), let anchor else { return false }
        return validates(trust, anchor)
    }

    static func validates(_ trust: SecTrust, _ anchor: Data) -> Bool {
        guard let cert = SecCertificateCreateWithData(nil, anchor as CFData) else { return false }
        SecTrustSetAnchorCertificates(trust, [cert] as CFArray)
        SecTrustSetAnchorCertificatesOnly(trust, true)
        return SecTrustEvaluateWithError(trust, nil)
    }

    static func chain(_ trust: SecTrust) -> [Data] {
        (SecTrustCopyCertificateChain(trust) as? [SecCertificate] ?? []).map { SecCertificateCopyData($0) as Data }
    }

    /// The authorities the server offers: its /app/ca.crt, then the chain it sends, top first.
    static func candidates(server: String, trust: SecTrust) async -> [Data] {
        var out = chain(trust).reversed().map { $0 }
        if let url = URL(string: server + "/app/ca.crt"),
           let (body, res) = try? await URLSession(configuration: .ephemeral, delegate: AnyCert(), delegateQueue: nil).data(from: url),
           (res as? HTTPURLResponse)?.statusCode == 200, let ca = pemOrDer(body) {
            out.insert(ca, at: 0)
        }
        return out.filter { validates(trust, $0) }
    }

    /// The server's chain, fetched without trusting it, to check against a pairing's fingerprint or show the user.
    static func serverTrust(_ server: String) async -> SecTrust? {
        guard let url = URL(string: server + "/app/version.json") else { return nil }
        let seen = AnyCert()
        _ = try? await URLSession(configuration: .ephemeral, delegate: seen, delegateQueue: nil).data(from: url)
        return seen.trust
    }

    static func sha256(_ der: Data) -> String { SHA256.hash(data: der).map { String(format: "%02x", $0) }.joined() }

    static func fingerprint(_ der: Data) -> String {
        SHA256.hash(data: der).map { String(format: "%02X", $0) }.joined(separator: ":")
    }

    static func subject(_ der: Data) -> String {
        SecCertificateCreateWithData(nil, der as CFData).flatMap { SecCertificateCopySubjectSummary($0) as String? } ?? "certificate"
    }

    private static func pemOrDer(_ b: Data) -> Data? {
        guard let s = String(data: b, encoding: .utf8), s.contains("BEGIN CERTIFICATE") else { return b }
        let base64 = s.components(separatedBy: "-----").filter { !$0.isEmpty }.dropFirst().first?.filter { !$0.isWhitespace }
        return base64.flatMap { Data(base64Encoded: $0) }
    }

    /// Takes any certificate and keeps the chain it saw; what it fetches is checked before it counts.
    private final class AnyCert: NSObject, URLSessionDelegate, @unchecked Sendable {
        var trust: SecTrust?
        func urlSession(_ s: URLSession, didReceive c: URLAuthenticationChallenge) async -> (URLSession.AuthChallengeDisposition, URLCredential?) {
            guard let t = c.protectionSpace.serverTrust else { return (.performDefaultHandling, nil) }
            trust = t
            return (.useCredential, URLCredential(trust: t))
        }
    }
}

/// Calls to the server with the sign-in cookie, trusting what the web view trusts.
enum Api {
    struct Failure: LocalizedError {
        let status: Int
        let said: String
        var errorDescription: String? { status == 401 ? "this device is signed out of atc" : said.isEmpty ? "HTTP \(status)" : said }
    }

    private final class Delegate: NSObject, URLSessionDelegate {
        let server: String
        let anchor: Data?
        init(server: String, anchor: Data?) { self.server = server; self.anchor = anchor }
        func urlSession(_ s: URLSession, didReceive c: URLAuthenticationChallenge) async -> (URLSession.AuthChallengeDisposition, URLCredential?) {
            Trust.accepts(c, server: server, anchor: anchor) ? (.useCredential, URLCredential(trust: c.protectionSpace.serverTrust!)) : (.performDefaultHandling, nil)
        }
    }

    /// POSTs body to path on server (a full URL when path has a scheme), trusting anchor for it.
    @discardableResult
    static func post(_ path: String, _ body: [String: Any] = [:], server: String? = Prefs.server, anchor: Data? = Prefs.anchor, cookie: Bool = true) async throws -> Data {
        guard let server, let url = URL(string: path.hasPrefix("http") ? path : server + path) else { throw Failure(status: 0, said: "no server") }
        var r = URLRequest(url: url)
        r.httpMethod = "POST"
        if cookie { r.setValue(Prefs.cookie, forHTTPHeaderField: "Cookie") }
        r.setValue(server, forHTTPHeaderField: "Origin")
        r.setValue("application/json", forHTTPHeaderField: "Content-Type")
        r.httpBody = try JSONSerialization.data(withJSONObject: body)
        let session = URLSession(configuration: .ephemeral, delegate: Delegate(server: server, anchor: anchor), delegateQueue: nil)
        defer { session.finishTasksAndInvalidate() }
        let (data, res) = try await session.data(for: r)
        let status = (res as? HTTPURLResponse)?.statusCode ?? 0
        guard status < 300 else { throw Failure(status: status, said: String(data: data, encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines) ?? "") }
        return data
    }
}
