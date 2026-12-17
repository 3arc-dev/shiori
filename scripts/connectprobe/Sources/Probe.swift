import Connect
import Foundation
import SwiftProtobuf

struct ProbeError: Error, CustomStringConvertible {
    let description: String
    init(_ text: String) { description = text }
}

private func dial(_ path: String) throws -> Int32 {
    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    addr.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
    guard path.utf8CString.count <= MemoryLayout.size(ofValue: addr.sun_path) else {
        throw ProbeError("Unix path too long")
    }
    withUnsafeMutableBytes(of: &addr.sun_path) { dest in path.utf8CString.withUnsafeBytes { dest.copyBytes(from: $0) } }
    let fd = socket(AF_UNIX, SOCK_STREAM, 0)
    guard fd >= 0 else { throw ProbeError("socket failed") }
    let result = withUnsafePointer(to: &addr) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
            Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size))
        }
    }
    guard result == 0 else { close(fd); throw ProbeError("connect failed: \(path)") }
    return fd
}

private func verifyUnix(_ fd: Int32, name: String) async throws {
    let http = try await UnixHTTP.adopt(fd)
    let rpc = ProtocolClient(httpClient: http, config: .init(host: "http://localhost", networkProtocol: .connect,
                                                            codec: ProtoCodec(), responseCompressionPools: []))
    typealias Value = Google_Protobuf_StringValue
    let input = Value.with { $0.value = UUID().uuidString }
    let service = "/probe.v1.ProbeService/"
    func check(_ method: String, denied: Bool = false) async throws {
        let result: ResponseMessage<Value> = await rpc.unary(path: service + method, idempotencyLevel: .unknown,
                                                             request: input, headers: [:])
        if denied {
            guard result.error?.code == .unimplemented else { throw ProbeError("Expected rejection: \(method), \(result)") }
        } else if try result.result.get().value != input.value {
            throw ProbeError("Unexpected reply: \(method)")
        }
    }
    if name == "shiori.sock" {
        try await check("Echo")
        try await check("SetTitle", denied: true)
        try await check("AddProject", denied: true)
        try await check("Notify")
        try await check("NotifySubsessionQueue")
        try await http.connection.close()
        print("PASS shiori.sock rejects UI and management, permits notifications")
        return
    }
    let watch: any ServerOnlyAsyncStreamInterface<Value, Value> = rpc.serverOnlyStream(path: service + "Watch", headers: [:])
    try watch.send(input)
    for await result in watch.results() {
        switch result {
        case .headers: continue
        case .complete(_, let error, _): throw error ?? ProbeError("Early Watch completion")
        case .message(let output):
            guard output.value == input.value else { throw ProbeError("Unexpected Watch response") }
            try await check("Echo")
            watch.cancel()
            try await check("Canceled")
            try await check("SetTitle")
            try await check("AddProject")
            try await http.connection.close()
            print("PASS \(name) concurrent HTTP/2, server cancellation, method boundaries")
            return
        }
    }
    throw ProbeError("No Watch response")
}

@main
struct Probe {
    static func main() async {
        do { try await run() } catch {
            print("FAIL: \(error)")
            exit(1)
        }
    }

    static func run() async throws {
        guard CommandLine.arguments.count == 2 else { throw ProbeError("Expected path to Go probe") }
        alarm(45)
        var pair: [Int32] = [-1, -1]
        guard socketpair(AF_UNIX, SOCK_STREAM, 0, &pair) == 0 else { throw ProbeError("socketpair failed") }
        let child = Process()
        child.executableURL = URL(fileURLWithPath: CommandLine.arguments[1]).standardizedFileURL
        let stdin = FileHandle(fileDescriptor: pair[1], closeOnDealloc: true)
        child.standardInput = stdin
        let output = Pipe()
        child.standardOutput = output
        try child.run()
        defer { if child.isRunning { child.terminate() } }
        try stdin.close()
        var lines = output.fileHandleForReading.bytes.lines.makeAsyncIterator()
        guard let args = try await lines.next()?.split(separator: " "), args.count == 2,
              let url = URL(string: String(args[0])), let root = try await lines.next() else {
            throw ProbeError("Server failed to start")
        }
        try await verifyHTTPS(origin: url, pin: String(args[1]))
        print("PASS HTTPS TLS 1.3, CA pin, wrong pin, redirect, server cancellation")
        for name in ["shiori.sock", "ui.sock"] {
            try await verifyUnix(dial(root + "/local/run/" + name), name: name)
        }
        try await verifyUnix(pair[0], name: "socketpair")
        alarm(5)
        child.waitUntilExit()
        guard child.terminationStatus == 0, !FileManager.default.fileExists(atPath: root) else {
            throw ProbeError("Child failed or left resources behind")
        }
        print("PASS child exit and cleanup")
    }
}
