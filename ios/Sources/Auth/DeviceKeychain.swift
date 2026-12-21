import Foundation
import Security

public struct PairedDevice: Codable, Sendable {
    public let origin: URL
    let pin: String
    let deviceID: String
    let token: String
    let machineID: String
    let scope: String
    private let version: Int

    init(origin: URL, pin: String, deviceID: String, token: String, machineID: String, scope: String) throws {
        version = 2
        self.origin = origin
        self.pin = pin
        self.deviceID = deviceID
        self.token = token
        self.machineID = machineID
        self.scope = scope
        try validate()
    }

    func validate() throws {
        // Match domain.ValidMachineID, including UUID versions 1 through 8 and the RFC variant.
        let machinePattern = #/(?i)[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}/#
        guard version == 2, validOrigin(origin.absoluteString) != nil, validToken(pin),
              validToken(deviceID), validToken(token), deviceID != token,
              machineID.utf8.count == 36, machineID.wholeMatch(of: machinePattern) != nil,
              ["read-only", "execute", "full"].contains(scope) else {
            throw PairingError.invalidResponse
        }
    }

    static func restore(from data: Data) throws -> PairedDevice? {
        struct Marker: Decodable { let version: Int? }
        let decoder = JSONDecoder()
        guard let version = try decoder.decode(Marker.self, from: data).version, version >= 2 else { return nil }
        let device = try decoder.decode(PairedDevice.self, from: data)
        try device.validate()
        return device
    }
}

public enum DeviceKeychain {
    private static let service = "dev.3arc.shiori.remote"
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
        guard let device = try PairedDevice.restore(from: data) else {
            try clear()
            return nil
        }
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
