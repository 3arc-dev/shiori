import Darwin
import Foundation
import ShioriShared

public enum ServerProcessError: LocalizedError, Sendable {
    case message(String)

    public var errorDescription: String? {
        switch self {
        case .message(let text): text
        }
    }
}

public struct ServerLaunchInfo: Sendable {
    public let socketFD: Int32
    public let daemonStateRoot: String?
    public let localVersion: String?

    public init(socketFD: Int32, daemonStateRoot: String? = nil, localVersion: String? = nil) {
        self.socketFD = socketFD
        self.daemonStateRoot = daemonStateRoot
        self.localVersion = localVersion
    }
}

public func extractPathMarker(_ output: String) -> String? {
    let begin = "__SHIORI_PATH__"
    let end = "__END__"
    guard let startRange = output.range(of: begin),
          let endRange = output.range(of: end, range: startRange.upperBound..<output.endIndex)
    else {
        return nil
    }
    let extracted = String(output[startRange.upperBound..<endRange.lowerBound])
    return extracted.isEmpty ? nil : extracted
}

public func verifyLocalPeerCredential(fd: Int32) throws {
    var cred = xucred()
    var len = socklen_t(MemoryLayout<xucred>.size)
    let rc = withUnsafeMutablePointer(to: &cred) { ptr in
        getsockopt(fd, SOL_LOCAL, LOCAL_PEERCRED, ptr, &len)
    }
    guard rc == 0 else {
        throw ServerProcessError.message(String(format: UIString.peerCredentials.text(UILanguage.stored()), Int64(errno)))
    }
    guard cred.cr_uid == getuid() else {
        throw ServerProcessError.message(UIString.peerUID.text(UILanguage.stored()))
    }
}

public final class ServerProcess: @unchecked Sendable {
    private let lock = NSLock()
    private var process: Process?
    private var stderrBuffer = ""
    private var stderrLineBuffer = ""
    private var stopped = false
    public var onUnexpectedExit: (@Sendable (String) -> Void)?
    /// Called for each line on the core's stderr, including new state root warnings, webhook failures, and history diagnostics.
    public var onStderrLine: (@Sendable (String) -> Void)?

    public init() {}

    public func start() throws -> ServerLaunchInfo {
        let root = try Self.stateRoot()
        let configURL = URL(fileURLWithPath: root).appendingPathComponent("local/config.json")
        if FileManager.default.fileExists(atPath: configURL.path) {
            let data = try Data(contentsOf: configURL)
            guard let config = try JSONSerialization.jsonObject(with: data) as? [String: Any] else {
                throw ServerProcessError.message(UIString.invalidConfig.text(UILanguage.stored()))
            }
            if let value = config["daemon"] {
                guard let daemon = value as? [String: Any] else {
                    throw ServerProcessError.message(UIString.invalidDaemonConfig.text(UILanguage.stored()))
                }
                if let enabledValue = daemon["enabled"] {
                    guard let enabled = enabledValue as? Bool else {
                        throw ServerProcessError.message(UIString.daemonBoolean.text(UILanguage.stored()))
                    }
                    if enabled {
                        let coreURL = try resolveCoreBinary()
                        let version = try Self.localCoreVersion(coreURL)
                        return try Self.connectDaemon(root: root, localVersion: version, launchBinary: coreURL)
                    }
                }
            }
        }
        let coreURL = try resolveCoreBinary()
        let path = Self.loginPath()

        var fds: [Int32] = [-1, -1]
        guard Darwin.socketpair(AF_UNIX, SOCK_STREAM, 0, &fds) == 0 else {
            throw ServerProcessError.message(String(format: UIString.uiSocketPair.text(UILanguage.stored()), Int64(errno)))
        }
        let uiFD = fds[0]
        let coreFD = fds[1]
        for fd in [uiFD, coreFD] {
            if fcntl(fd, F_SETFD, FD_CLOEXEC) != 0 {
                Darwin.close(uiFD)
                Darwin.close(coreFD)
                throw ServerProcessError.message(String(format: UIString.socketCloexec.text(UILanguage.stored()), Int64(errno)))
            }
        }
        var noSigPipe: Int32 = 1
        _ = setsockopt(uiFD, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))

        do {
            try verifyLocalPeerCredential(fd: uiFD)
        } catch {
            Darwin.close(uiFD)
            Darwin.close(coreFD)
            throw error
        }

        let coreHandle = FileHandle(fileDescriptor: coreFD, closeOnDealloc: false)
        let proc = Process()
        proc.executableURL = coreURL
        proc.arguments = ["_serve-ui"]
        var env = ProcessInfo.processInfo.environment
        env["PATH"] = path
        proc.environment = env
        let home = FileManager.default.homeDirectoryForCurrentUser
        if FileManager.default.fileExists(atPath: home.path) {
            proc.currentDirectoryURL = home
        }

        let outPipe = Pipe()
        let errPipe = Pipe()
        proc.standardInput = coreHandle
        proc.standardOutput = outPipe
        proc.standardError = errPipe

        do {
            try proc.run()
        } catch {
            Darwin.close(coreFD)
            Darwin.close(uiFD)
            throw ServerProcessError.message(String(format: UIString.startCore.text(UILanguage.stored()), error.localizedDescription, coreURL.path))
        }
        // Close the parent's copy of the core socket immediately so only the core holds it.
        Darwin.close(coreFD)

        lock.lock()
        self.process = proc
        self.stopped = false
        self.stderrBuffer = ""
        self.stderrLineBuffer = ""
        lock.unlock()

        let errHandle = errPipe.fileHandleForReading
        DispatchQueue.global(qos: .utility).async { [weak self] in
            while true {
                let data = errHandle.availableData
                if data.isEmpty { break }
                if let chunk = String(data: data, encoding: .utf8) {
                    self?.appendStderr(chunk)
                }
            }
        }

        let outHandle = outPipe.fileHandleForReading
        DispatchQueue.global(qos: .utility).async {
            while true {
                let data = outHandle.availableData
                if data.isEmpty { break }
            }
        }

        proc.terminationHandler = { [weak self] terminated in
            guard let self else { return }
            self.lock.lock()
            let wasStopped = self.stopped
            self.lock.unlock()
            if !wasStopped {
                let stderr = self.currentStderr()
                let detail = stderr.isEmpty ? "" : "\n\(stderr)"
                self.onUnexpectedExit?(String(format: UIString.coreExited.text(UILanguage.stored()), Int64(terminated.terminationStatus), detail))
            }
        }

        return ServerLaunchInfo(socketFD: uiFD)
    }

    public static func stateRoot() throws -> String {
        let env = ProcessInfo.processInfo.environment
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        if let root = env["SHIORI_STATE_DIR"], !root.isEmpty {
            return URL(fileURLWithPath: root, relativeTo: URL(fileURLWithPath: home, isDirectory: true)).standardizedFileURL.path
        }
        let base = env["XDG_STATE_HOME"].flatMap { $0.hasPrefix("/") ? $0 : nil } ?? "\(home)/.local/state"
        let root = URL(fileURLWithPath: base).appendingPathComponent("shiori").standardizedFileURL.path
        if !FileManager.default.fileExists(atPath: root), FileManager.default.fileExists(atPath: "\(base)/agent-desk") {
            throw ServerProcessError.message(UIString.legacyState.text(UILanguage.stored()))
        }
        return root
    }

    private static func localCoreVersion(_ coreURL: URL) throws -> String {
        let proc = Process()
        proc.executableURL = coreURL
        proc.arguments = ["--version"]
        let output = Pipe()
        proc.standardOutput = output
        try proc.run()
        proc.waitUntilExit()
        guard proc.terminationStatus == 0,
              let version = String(data: output.fileHandleForReading.readDataToEndOfFile(), encoding: .utf8)?.trimmingCharacters(in: .whitespacesAndNewlines),
              !version.isEmpty else { throw ServerProcessError.message(UIString.coreVersion.text(UILanguage.stored())) }
        return version
    }

    public static func connectDaemon() throws -> ServerLaunchInfo {
        try connectDaemon(root: stateRoot(), localVersion: nil)
    }

    private static func startDaemon(_ coreURL: URL) throws {
        let proc = Process()
        proc.executableURL = coreURL
        proc.arguments = ["daemon", "start"]
        proc.standardInput = FileHandle.nullDevice
        let output = Pipe()
        proc.standardOutput = output
        proc.standardError = output
        try proc.run()
        let data = output.fileHandleForReading.readDataToEndOfFile()
        proc.waitUntilExit()
        guard proc.terminationStatus == 0 else {
            let detail = String(decoding: data, as: UTF8.self).trimmingCharacters(in: .whitespacesAndNewlines)
            throw ServerProcessError.message(String(format: UIString.daemonStart.text(UILanguage.stored()), Int64(proc.terminationStatus), detail))
        }
    }

    private static func connectDaemon(root: String, localVersion: String?, launchBinary: URL? = nil) throws -> ServerLaunchInfo {
        let path = "\(root)/local/run/ui.sock"
        let bytes = Array(path.utf8CString)
        var address = sockaddr_un()
        guard bytes.count <= MemoryLayout.size(ofValue: address.sun_path) else {
            throw ServerProcessError.message(String(format: UIString.socketPathLong.text(UILanguage.stored()), path))
        }
        address.sun_family = sa_family_t(AF_UNIX)
        withUnsafeMutableBytes(of: &address.sun_path) { dest in
            bytes.withUnsafeBytes { src in dest.copyBytes(from: src) }
        }
        address.sun_len = UInt8(MemoryLayout<sockaddr_un>.size)
        var pendingLaunch = launchBinary
        var startError: String?
        let clock = ContinuousClock()
        var deadline = clock.now + .seconds(3)
        var lastError: Int32 = 0
        repeat {
            let fd = Darwin.socket(AF_UNIX, SOCK_STREAM, 0)
            guard fd >= 0 else { throw ServerProcessError.message(String(format: UIString.createSocket.text(UILanguage.stored()), Int64(errno))) }
            _ = fcntl(fd, F_SETFD, FD_CLOEXEC)
            let result = withUnsafePointer(to: &address) {
                $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { Darwin.connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) }
            }
            if result == 0 {
                do { try verifyLocalPeerCredential(fd: fd) } catch { Darwin.close(fd); throw error }
                var noSigPipe: Int32 = 1
                _ = setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &noSigPipe, socklen_t(MemoryLayout<Int32>.size))
                return ServerLaunchInfo(socketFD: fd, daemonStateRoot: root, localVersion: localVersion)
            }
            lastError = errno
            Darwin.close(fd)
            guard lastError == ENOENT || lastError == ECONNREFUSED else { break }
            if let coreURL = pendingLaunch {
                pendingLaunch = nil
                do {
                    try startDaemon(coreURL)
                    // launchd can throttle startup before the daemon recovers state and opens its socket.
                    deadline = clock.now + .seconds(15)
                } catch {
                    startError = error.localizedDescription
                    // Another launcher may have started the service concurrently.
                    deadline = clock.now + .seconds(3)
                }
                continue
            }
            Thread.sleep(forTimeInterval: 0.1)
        } while clock.now < deadline
        let detail = startError.map { "\n\($0)" } ?? ""
        throw ServerProcessError.message(String(format: UIString.connectDaemon.text(UILanguage.stored()), path, Int64(lastError), detail))
    }

    public func stop() {
        lock.lock()
        if stopped {
            lock.unlock()
            return
        }
        stopped = true
        let proc = process
        process = nil
        lock.unlock()

        if let proc {
            let deadline = Date().addingTimeInterval(15.0)
            while proc.isRunning && Date() < deadline {
                Thread.sleep(forTimeInterval: 0.05)
            }
            if proc.isRunning {
                proc.terminate()
                let termDeadline = Date().addingTimeInterval(1.0)
                while proc.isRunning && Date() < termDeadline {
                    Thread.sleep(forTimeInterval: 0.05)
                }
                if proc.isRunning {
                    kill(proc.processIdentifier, SIGKILL)
                    proc.waitUntilExit()
                }
            }
        }
    }

    public func latestStderr() -> String {
        currentStderr()
    }

    private func appendStderr(_ chunk: String) {
        lock.lock()
        stderrBuffer.append(chunk)
        if stderrBuffer.count > 16384 {
            stderrBuffer = String(stderrBuffer.suffix(16384))
        }
        stderrLineBuffer.append(chunk)
        var lines: [String] = []
        while let newline = stderrLineBuffer.firstIndex(of: "\n") {
            lines.append(String(stderrLineBuffer[stderrLineBuffer.startIndex..<newline]))
            stderrLineBuffer.removeSubrange(stderrLineBuffer.startIndex...newline)
        }
        let handler = onStderrLine
        lock.unlock()
        for line in lines {
            handler?(line)
        }
    }

    private func currentStderr() -> String {
        lock.lock()
        defer { lock.unlock() }
        return stderrBuffer.trimmingCharacters(in: .whitespacesAndNewlines)
    }

    private func resolveCoreBinary() throws -> URL {
        let fm = FileManager.default
        if Bundle.main.object(forInfoDictionaryKey: "ShioriRelease") != nil {
            guard let url = Bundle.main.resourceURL?.appendingPathComponent("bin/shiori"),
                  fm.isExecutableFile(atPath: url.path) else {
                throw ServerProcessError.message(UIString.bundledBinary.text(UILanguage.stored()))
            }
            return url
        }
        if let overrideBin = ProcessInfo.processInfo.environment["SHIORI_BIN"], !overrideBin.isEmpty {
            let candidate = URL(fileURLWithPath: overrideBin)
            if fm.isExecutableFile(atPath: candidate.path) { return candidate }
            throw ServerProcessError.message(String(format: UIString.specifiedBinary.text(UILanguage.stored()), candidate.path))
        }
        if let overrideDir = ProcessInfo.processInfo.environment["SHIORI_SERVER_DIR"], !overrideDir.isEmpty {
            let base = URL(fileURLWithPath: overrideDir)
            for rel in ["shiori", "bin/shiori"] {
                let candidate = base.appendingPathComponent(rel)
                if fm.isExecutableFile(atPath: candidate.path) { return candidate }
            }
            throw ServerProcessError.message(String(format: UIString.binaryInDir.text(UILanguage.stored()), overrideDir))
        }
        if let resourceURL = Bundle.main.resourceURL {
            for rel in ["bin/shiori", "shiori"] {
                let bundled = resourceURL.appendingPathComponent(rel)
                if fm.isExecutableFile(atPath: bundled.path) { return bundled }
            }
        }
        let cwd = URL(fileURLWithPath: fm.currentDirectoryPath)
        for base in [cwd, cwd.deletingLastPathComponent()] {
            let candidate = base.appendingPathComponent("shiori")
            if fm.isExecutableFile(atPath: candidate.path) { return candidate }
        }
        throw ServerProcessError.message(UIString.bundledBinary.text(UILanguage.stored()))
    }

    private static func loginPath() -> String {
        let shellEnv = ProcessInfo.processInfo.environment["SHELL"] ?? ""
        let shell = !shellEnv.isEmpty ? shellEnv : (FileManager.default.fileExists(atPath: "/bin/zsh") ? "/bin/zsh" : "/bin/sh")
        let name = URL(fileURLWithPath: shell).lastPathComponent
        let script = name == "fish"
            ? "printf '\\n__SHIORI_PATH__%s__END__\\n' (string join : $PATH)"
            : "printf '\\n__SHIORI_PATH__%s__END__\\n' \"$PATH\""
        let flags = name == "zsh" ? "-ilc" : "-lc"

        let proc = Process()
        proc.executableURL = URL(fileURLWithPath: shell)
        proc.arguments = [flags, script]
        proc.standardInput = FileHandle.nullDevice
        proc.standardError = FileHandle.nullDevice
        let outPipe = Pipe()
        proc.standardOutput = outPipe

        var extracted: String?
        if (try? proc.run()) != nil {
            let sema = DispatchSemaphore(value: 0)
            final class OutputBox: @unchecked Sendable {
                var data = Data()
            }
            let box = OutputBox()
            DispatchQueue.global(qos: .utility).async {
                box.data = outPipe.fileHandleForReading.readDataToEndOfFile()
                sema.signal()
            }
            if sema.wait(timeout: .now() + .seconds(3)) == .success {
                proc.waitUntilExit()
                if let text = String(data: box.data, encoding: .utf8) {
                    extracted = extractPathMarker(text)
                }
            } else {
                proc.terminate()
                kill(proc.processIdentifier, SIGKILL)
            }
        }

        var parts = (extracted ?? ProcessInfo.processInfo.environment["PATH"] ?? "/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin")
            .split(separator: ":").map(String.init)
        let home = FileManager.default.homeDirectoryForCurrentUser.path
        let extras = [
            "\(home)/.local/bin",
            "\(home)/.local/share/mise/shims",
            "/opt/homebrew/bin",
            "/usr/local/bin",
            "/usr/bin",
            "/bin",
        ]
        for extra in extras where !parts.contains(extra) {
            parts.append(extra)
        }
        return parts.joined(separator: ":")
    }
}
