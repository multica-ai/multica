import Foundation
import Security

enum Keychain {
  static func attributes(_ key: String) -> [String: Any] {
    [
      kSecClass as String: kSecClassGenericPassword,
      kSecAttrService as String: Bundle.main.bundleIdentifier! + ".native",
      kSecAttrAccount as String: key,
    ]
  }
  static func load(_ key: String) -> Data? {
    var query = attributes(key)
    query[kSecReturnData as String] = true
    var item: CFTypeRef?
    guard SecItemCopyMatching(query as CFDictionary, &item) == errSecSuccess else { return nil }
    return item as? Data
  }
  @discardableResult static func put(_ key: String, _ data: Data?) -> Bool {
    let query = attributes(key) as CFDictionary
    guard let data else {
      let status = SecItemDelete(query)
      return status == errSecSuccess || status == errSecItemNotFound
    }
    let changes = [
      kSecValueData as String: data as Any,
      kSecAttrAccessible as String: kSecAttrAccessibleWhenUnlockedThisDeviceOnly,
    ]
    let status = SecItemUpdate(query, changes as CFDictionary)
    if status == errSecItemNotFound {
      return SecItemAdd(attributes(key).merging(changes) { _, new in new } as CFDictionary, nil)
        == errSecSuccess
    }
    return status == errSecSuccess
  }
}

struct Failure: Error, LocalizedError {
  let status: Int
  var code: String? = nil
  var denied: Bool { status == 403 || status == 404 }
  var ambiguous: Bool { status == 0 || status >= 500 || status == 408 }
  var errorDescription: String? {
    switch status {
    case 401: return tr("Please sign in again.", "请重新登录。")
    case 403: return tr("You don’t have permission for this action.", "没有执行此操作的权限。")
    case 404: return tr("Unavailable or no longer accessible.", "内容不存在或无权查看。")
    case 429: return tr("Please try again later.", "请求过于频繁，请稍后重试。")
    case 400, 422: return tr("Check your input and try again.", "请检查输入后重试。")
    default: return tr("Couldn’t sync. Check your connection.", "同步失败，请检查网络。")
    }
  }
}

// Do not forward authorization or workspace headers to object storage.
private final class RedirectPolicy: NSObject, URLSessionTaskDelegate {
  func urlSession(
    _ session: URLSession, task: URLSessionTask,
    willPerformHTTPRedirection response: HTTPURLResponse, newRequest request: URLRequest,
    completionHandler: @escaping (URLRequest?) -> Void
  ) {
    guard task.originalRequest?.url?.path.hasPrefix("/api/attachments/") == true,
      let url = request.url, url.scheme == "https"
    else {
      completionHandler(nil)
      return
    }
    completionHandler(URLRequest(url: url))
  }
}

struct Cursor: Equatable { let before, id: String }
struct Page<T> {
  let value: T
  let next: Cursor?
}
struct Client {
  static var server: URL {
    #if DEBUG && targetEnvironment(simulator)
      if let s = ProcessInfo.processInfo.environment["MULTICA_TEST_PORT"], let port = UInt16(s) {
        return URL(string: "http://127.0.0.1:\(port)")!
      }
    #endif
    let host =
      Bundle.main.object(forInfoDictionaryKey: "MulticaAPIHost") as? String ?? "api.multica.ai"
    return URL(string: "https://" + host)!
  }
  static let transport: URLSession = {
    let config = URLSessionConfiguration.ephemeral
    config.timeoutIntervalForRequest = 18
    config.timeoutIntervalForResource = 40
    config.httpShouldSetCookies = false
    config.urlCache = nil
    config.urlCredentialStorage = nil
    return URLSession(configuration: config, delegate: RedirectPolicy(), delegateQueue: nil)
  }()
  var token: String? = nil
  var workspace: String? = nil
  var unauthorized: @MainActor (String) -> Void = { _ in }
  var transport: URLSession = Self.transport

  func request(
    _ path: String, query: [String: String] = [:], body: [String: String]? = nil, key: String? = nil
  ) throws -> URLRequest {
    var parts = URLComponents(url: Self.server, resolvingAgainstBaseURL: false)!
    parts.path = path
    if !query.isEmpty {
      parts.queryItems = query.map { URLQueryItem(name: $0.key, value: $0.value) }
      parts.percentEncodedQuery = parts.percentEncodedQuery?.replacingOccurrences(
        of: "+", with: "%2B")
    }
    guard let url = parts.url else { throw Failure(status: 400) }
    var req = URLRequest(url: url)
    if let token { req.setValue("Bearer " + token, forHTTPHeaderField: "Authorization") }
    if let workspace { req.setValue(workspace, forHTTPHeaderField: "X-Workspace-ID") }
    if let key { req.setValue(key, forHTTPHeaderField: "Idempotency-Key") }
    if let body {
      req.httpMethod = "POST"
      req.setValue("application/json", forHTTPHeaderField: "Content-Type")
      req.httpBody = try JSONEncoder().encode(body)
    }
    return req
  }
  func fetch(_ req: URLRequest) async throws -> (Data, HTTPURLResponse) {
    let (data, response) = try await transport.data(for: req)
    try Task.checkCancellation()
    guard let http = response as? HTTPURLResponse else { throw Failure(status: 0) }
    if http.statusCode == 401, let token { await unauthorized(token) }
    guard (200..<300).contains(http.statusCode) else {
      let object = (try? JSONSerialization.jsonObject(with: data)) as? [String: Any]
      throw Failure(
        status: http.statusCode, code: object?["code"] as? String ?? object?["reason"] as? String)
    }
    return (data, http)
  }
  func page<T: Decodable>(
    _ path: String, _ query: [String: String] = [:], body: [String: String]? = nil,
    key: String? = nil
  ) async throws -> Page<T> {
    let (data, http) = try await fetch(request(path, query: query, body: body, key: key))
    let decoder = JSONDecoder()
    decoder.keyDecodingStrategy = .convertFromSnakeCase
    let decoded = try decoder.decode(T.self, from: data)
    var next: Cursor?
    if let before = http.value(forHTTPHeaderField: "X-Multica-Next-Before"),
      let id = http.value(forHTTPHeaderField: "X-Multica-Next-Before-Id")
    {
      next = Cursor(before: before, id: id)
    }
    return Page(value: decoded, next: next)
  }
  func read<T: Decodable>(_ path: String, _ query: [String: String] = [:], key: String? = nil)
    async throws -> T
  {
    let result: Page<T> = try await page(path, query, key: key)
    return result.value
  }
  func post<T: Decodable>(_ path: String, _ body: [String: String] = [:], key: String? = nil)
    async throws -> T
  {
    let result: Page<T> = try await page(path, body: body, key: key)
    return result.value
  }
  func write(_ path: String, _ body: [String: String] = [:]) async throws {
    _ = try await fetch(request(path, body: body))
  }
}

extension Error {
  var unclear: Bool { (self as? Failure)?.ambiguous ?? true }
  var feedback: String {
    (self as? Failure)?.localizedDescription ?? Failure(status: 0).localizedDescription
  }
}
