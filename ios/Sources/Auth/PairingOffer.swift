import Darwin
import Foundation

public enum PairingError: Error {
    case invalidOffer
    case invalidResponse
    case invalidName
}

// Only QR scanning should construct an offer; external URL handling must not invoke pairing.
public struct PairingOffer: Sendable {
    public let origin: URL
    let pin: String
    let code: String

    public init(uri: String) throws {
        guard uri.utf8.count <= 2048,
              let parts = URLComponents(string: uri), parts.scheme == "shiori-pair",
              parts.host == "v1", parts.user == nil, parts.password == nil, parts.port == nil,
              parts.percentEncodedPath.isEmpty, parts.fragment == nil,
              let items = parts.queryItems, items.count == 3,
              Set(items.map(\.name)) == Set(["url", "pin", "code"]),
              let originString = items.first(where: { $0.name == "url" })?.value,
              let pin = items.first(where: { $0.name == "pin" })?.value,
              let code = items.first(where: { $0.name == "code" })?.value,
              validToken(pin), validToken(code), let origin = validOrigin(originString)
        else { throw PairingError.invalidOffer }
        self.origin = origin
        self.pin = pin
        self.code = code
    }
}

func validDeviceName(_ name: String) -> Bool {
    guard !name.isEmpty, name.utf8.count <= 128,
          name == name.trimmingCharacters(in: .whitespacesAndNewlines) else { return false }
    return name.unicodeScalars.allSatisfy { scalar in
        switch scalar.properties.generalCategory {
        case .format: return scalar.value == 0x200C || scalar.value == 0x200D
        case .control, .lineSeparator, .paragraphSeparator, .privateUse, .unassigned, .surrogate: return false
        default: return true
        }
    }
}

func validToken(_ value: String) -> Bool {
    guard value.utf8.count == 43,
          value.utf8.allSatisfy({ (65...90).contains($0) || (97...122).contains($0) || (48...57).contains($0) || $0 == 45 || $0 == 95 }),
          let data = Data(base64Encoded: value.replacingOccurrences(of: "-", with: "+").replacingOccurrences(of: "_", with: "/") + "="),
          data.count == 32 else { return false }
    return data.base64EncodedString().replacingOccurrences(of: "+", with: "-").replacingOccurrences(of: "/", with: "_").replacingOccurrences(of: "=", with: "") == value
}

func validOrigin(_ string: String) -> URL? {
    guard string.utf8.count <= 512, string.hasPrefix("https://"),
          let components = URLComponents(string: string), components.scheme == "https",
          components.user == nil, components.password == nil, components.query == nil,
          components.fragment == nil, components.percentEncodedPath.isEmpty,
          let port = components.port, (1...65535).contains(port),
          let rawHost = components.host, !rawHost.isEmpty,
          !string.contains("%"), let url = components.url else { return nil }
    let host = rawHost.trimmingCharacters(in: CharacterSet(charactersIn: "[]"))
    var ipv4 = in_addr()
    var ipv6 = in6_addr()
    if host.withCString({ inet_pton(AF_INET, $0, &ipv4) }) == 1 {
        let bytes = withUnsafeBytes(of: &ipv4) { Array($0) }
        let tailscale = bytes[0] == 100 && (64...127).contains(bytes[1])
        let lan = bytes[0] == 10 || (bytes[0] == 172 && (16...31).contains(bytes[1])) ||
            (bytes[0] == 192 && bytes[1] == 168)
        guard tailscale || lan else { return nil }
    } else if host.withCString({ inet_pton(AF_INET6, $0, &ipv6) }) == 1 {
        let bytes = withUnsafeBytes(of: &ipv6) { Array($0) }
        guard Array(bytes.prefix(6)) == [0xfd, 0x7a, 0x11, 0x5c, 0xa1, 0xe0] else { return nil }
    } else {
        let labels = host.split(separator: ".", omittingEmptySubsequences: false)
        guard host.utf8.count <= 253, labels.count >= 3,
              labels.suffix(2).map(String.init) == ["ts", "net"],
              labels.allSatisfy({ label in
                  !label.isEmpty && label.utf8.count <= 63 && label.first != "-" && label.last != "-" &&
                  label.utf8.allSatisfy { (97...122).contains($0) || (48...57).contains($0) || $0 == 45 }
              }) else { return nil }
    }
    // Reject alternate spellings, empty ports, and URL parser normalization.
    let authority = String(string.dropFirst("https://".count))
    guard authority == "\(rawHost):\(port)" || authority == "[\(host)]:\(port)" else { return nil }
    return url
}
