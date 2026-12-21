import Foundation

/// Healthz from `GET /healthz`.
public struct RemoteHealthz: Decodable, Sendable, Equatable {
    public let ok: Bool
    public let ledger: Bool?
    public let snapshotPresent: Bool?
    public let conductorLastRun: String?

    public static func decode(_ data: Data) throws -> RemoteHealthz {
        let d = JSONDecoder()
        d.keyDecodingStrategy = .convertFromSnakeCase
        return try d.decode(RemoteHealthz.self, from: data)
    }
}

/// Snapshot fetch result with ETag support.
public enum RemoteFetchResult: Sendable {
    case notModified
    case success(data: Data, etag: String?)
    case failure(status: Int, body: String)
}

/// Thin URLSession wrapper for the Tailscale-only VCTO read API.
/// Sends `X-Temper-Remote: 1` and supports `If-None-Match`.
public struct RemoteSnapshotStore: Sendable {
    public let baseURL: URL
    public var timeout: TimeInterval = 8
    public var session: URLSession

    public init(baseURL: URL, timeout: TimeInterval = 8, session: URLSession = .shared) {
        self.baseURL = baseURL
        self.timeout = timeout
        self.session = session
    }

    /// Build a request with required headers.
    public func makeRequest(path: String, etag: String? = nil) -> URLRequest? {
        guard let url = URL(string: path, relativeTo: baseURL) else { return nil }
        var req = URLRequest(url: url, timeoutInterval: timeout)
        req.httpMethod = "GET"
        req.setValue("1", forHTTPHeaderField: "X-Temper-Remote")
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        if let etag, !etag.isEmpty {
            req.setValue(etag, forHTTPHeaderField: "If-None-Match")
        }
        return req
    }

    public func fetchHealthz() async -> Result<RemoteHealthz, Error> {
        guard let req = makeRequest(path: "/healthz") else {
            return .failure(URLError(.badURL))
        }
        do {
            let (data, resp) = try await session.data(for: req)
            guard let http = resp as? HTTPURLResponse, (200..<300).contains(http.statusCode) else {
                let code = (resp as? HTTPURLResponse)?.statusCode ?? -1
                return .failure(URLError(.badServerResponse, userInfo: ["status": code]))
            }
            let h = try RemoteHealthz.decode(data)
            return .success(h)
        } catch {
            return .failure(error)
        }
    }

    public func fetchSnapshot(etag: String? = nil) async -> RemoteFetchResult {
        guard let req = makeRequest(path: "/v1/snapshot", etag: etag) else {
            return .failure(status: -1, body: "bad url")
        }
        do {
            let (data, resp) = try await session.data(for: req)
            guard let http = resp as? HTTPURLResponse else {
                return .failure(status: -1, body: "no http response")
            }
            if http.statusCode == 304 { return .notModified }
            guard (200..<300).contains(http.statusCode) else {
                return .failure(status: http.statusCode, body: String(data: data, encoding: .utf8) ?? "")
            }
            // Case-insensitive ETag lookup.
            let etagValue: String? = {
                for (k, v) in http.allHeaderFields {
                    if let ks = k as? String, ks.lowercased() == "etag", let vs = v as? String { return vs }
                }
                return nil
            }()
            return .success(data: data, etag: etagValue)
        } catch {
            return .failure(status: -1, body: error.localizedDescription)
        }
    }
}

/// Helper for TemperCLI fetch path — also exposed for callers that have a raw base string.
public extension TemperCLI {
    static func remoteRequest(url: URL, etag: String? = nil, timeout: TimeInterval = 8) -> URLRequest {
        var req = URLRequest(url: url, timeoutInterval: timeout)
        req.httpMethod = "GET"
        req.setValue("1", forHTTPHeaderField: "X-Temper-Remote")
        req.setValue("application/json", forHTTPHeaderField: "Accept")
        if let etag, !etag.isEmpty {
            req.setValue(etag, forHTTPHeaderField: "If-None-Match")
        }
        return req
    }

    /// Fetch helper with timeout, ETag, and X-Temper-Remote header.
    static func fetchRemote(url: URL, etag: String? = nil, timeout: TimeInterval = 8, session: URLSession = .shared) async throws -> (Data?, HTTPURLResponse) {
        let req = remoteRequest(url: url, etag: etag, timeout: timeout)
        let (data, resp) = try await session.data(for: req)
        guard let http = resp as? HTTPURLResponse else { throw URLError(.badServerResponse) }
        if http.statusCode == 304 { return (nil, http) }
        return (data, http)
    }
}
