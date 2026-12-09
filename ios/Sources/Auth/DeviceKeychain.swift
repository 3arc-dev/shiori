import Foundation
import Security

public struct PairedDevice: Codable, Sendable {
    public let origin: URL
    let pin: String
    let token: String

    init(origin: URL, pin: String, token: String) {
        self.origin = origin
        self.pin = pin
        self.token = token
    }

    func validate() throws {
        guard validOrigin(origin.absoluteString) != nil, validToken(pin), validToken(token) else {
            throw PairingError.invalidOffer
        }
    }
}

public enum DeviceKeychain {
    private static let service = "com.3arc-dev.shiori.remote"
    private static let account = "paired-device"
    private static var query: [String: Any] {
        [kSecClass as String: kSecClassGenericPassword, kSecAttrService as String: service, kSecAttrAccount as String: account]
    }

    public static func load() throws -> PairedDevice? {
        var request = query
        request[kSecReturnData as String] = true
        request[kSecMatchLimit as String] = kSecMatchLimitOne
        var result: CFTypeRef?
        let status = SecItemCopyMatching(request as CFDictionary, &result)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess else { throw KeychainError(status: status) }
        guard let data = result as? Data else { throw KeychainError(status: errSecDecode) }
        let device = try JSONDecoder().decode(PairedDevice.self, from: data)
        try device.validate()
        return device
    }

    public static func save(_ device: PairedDevice) throws {
        try device.validate()
        let data = try JSONEncoder().encode(device)
        let attributes: [String: Any] = [kSecValueData as String: data, kSecAttrAccessible as String: kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly]
        let status = SecItemUpdate(query as CFDictionary, attributes as CFDictionary)
        if status == errSecItemNotFound {
            var item = query
            attributes.forEach { item[$0.key] = $0.value }
            let addStatus = SecItemAdd(item as CFDictionary, nil)
            guard addStatus == errSecSuccess else { throw KeychainError(status: addStatus) }
        } else if status != errSecSuccess { throw KeychainError(status: status) }
    }

    public static func clear() throws {
        let status = SecItemDelete(query as CFDictionary)
        guard status == errSecSuccess || status == errSecItemNotFound else { throw KeychainError(status: status) }
    }
}

public struct KeychainError: Error {
    public let status: OSStatus
}
