import UIKit

/// An atc://pair link (the QR code from `atc pair` or Settings › Devices, read by the Camera app): the server, a
/// one-time code, and the SHA-256 of the authority to trust when the server's certificate is a private one.
struct Pairing {
    let url: String
    let code: String
    let ca: String?

    init?(_ link: URL) {
        guard link.scheme == "atc", link.host == "pair", let q = URLComponents(url: link, resolvingAgainstBaseURL: false)?.queryItems,
              let url = q.first(where: { $0.name == "url" })?.value.flatMap(serverUrl),
              let code = q.first(where: { $0.name == "code" })?.value, code.wholeMatch(of: /[A-Za-z0-9_-]{8,128}/) != nil else { return nil }
        let ca = q.first(where: { $0.name == "ca" })?.value?.lowercased()
        if let ca, !ca.isEmpty, ca.wholeMatch(of: /[0-9a-f]{64}/) == nil { return nil }
        self.url = url
        self.code = code
        self.ca = ca?.isEmpty == false ? ca : nil
    }

    /// The page an atc://open link names; "/" when it names none.
    static func openPath(_ link: URL) -> String? {
        guard link.scheme == "atc", link.host == "open" else { return nil }
        let path = URLComponents(url: link, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "path" })?.value ?? "/"
        return path.hasPrefix("/") && !path.hasPrefix("//") ? path : nil
    }

    /// Checks the fingerprint first, so the code never reaches a server that fails it; returns the token and the
    /// authority to trust.
    func claim() async throws -> (token: String, anchor: Data?) {
        var anchor: Data?
        if let ca, url.hasPrefix("https://") {
            guard let trust = await Trust.serverTrust(url),
                  let match = await Trust.candidates(server: url, trust: trust).first(where: { Trust.sha256($0) == ca }) else {
                throw Api.Failure(status: 0, said: "\(Trust.host(url) ?? url) does not present the certificate this pairing names, so the code was not sent")
            }
            anchor = match
        }
        let body = try await Api.post("/api/pair/claim", ["code": code, "name": UIDevice.current.name], server: url, anchor: anchor, cookie: false)
        guard let token = (try JSONSerialization.jsonObject(with: body) as? [String: Any])?["token"] as? String else {
            throw Api.Failure(status: 0, said: "the server sent no token")
        }
        return (token, anchor)
    }
}
