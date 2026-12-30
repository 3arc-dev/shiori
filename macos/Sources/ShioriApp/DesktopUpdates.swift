import ShioriCore
import SwiftUI

private struct UpdateStatus: Decodable, Sendable {
    var installed, target, phase, id, channel, checks, message: String
    var bytes, total, runs, approvals, queued: Int
    var withdrawn: Bool

    var watching: Bool {
        ["confirming", "downloading", "verifying", "waiting for idle",
         "restarting", "checking startup", "restoring"].contains(phase)
    }
}

struct DesktopUpdates: View {
    let language: UILanguage
    let coreVersion: String?
    @State private var status: UpdateStatus?
    @State private var preview = false
    @State private var daily = false
    @State private var whenIdle = false
    @State private var open = true
    @State private var loading = false
    @State private var saveState = SettingsSaveState.idle
    @State private var error: String?

    private nonisolated static func command(_ arguments: [String]) async throws -> UpdateStatus {
        try await Task.detached {
            guard let url = Bundle.main.resourceURL?.appendingPathComponent("bin/shiori") else {
                throw CocoaError(.fileNoSuchFile)
            }
            let process = Process()
            process.executableURL = url
            process.arguments = arguments + ["--json"]
            let pipe = Pipe()
            process.standardOutput = pipe
            process.standardError = FileHandle.nullDevice
            try process.run()
            let data = pipe.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()
            return try JSONDecoder().decode(UpdateStatus.self, from: data)
        }.value
    }

    private func request(_ arguments: [String]) async {
        guard !loading else { return }
        loading = true
        defer { loading = false }
        error = nil
        do {
            let report = try await Self.command(arguments)
            if status == nil || report.phase == "saved" {
                preview = report.channel == "preview"
                daily = report.checks == "daily"
            }
            status = report
        } catch {
            self.error = "Could not reach the local updater."
        }
    }

    private func action(_ title: String, _ args: [String]) -> some View {
        Button(title) { Task { await request(args) } }.disabled(loading)
    }

    var body: some View {
        Section {
            let tag = Bundle.main.object(forInfoDictionaryKey: "ShioriRelease") as? String ?? "dev"
            let commit = Bundle.main.object(forInfoDictionaryKey: "ShioriCommit") as? String ?? ""
            Text("Shiori for Mac · \(tag) \(commit)")
            Text("Core · \(coreVersion ?? "—")").foregroundStyle(.secondary)
            if loading { ProgressView().controlSize(.small) }
            if let error { Text(error).foregroundStyle(.red) }
            if let s = status {
                Text(s.target.isEmpty ? s.phase : "\(s.phase) · \(s.target)").font(.headline)
                if s.withdrawn { Text("Installed release withdrawn").foregroundStyle(.red) }
                if !s.message.isEmpty { Text(s.message).textSelection(.enabled) }
                if s.runs + s.approvals + s.queued > 0 {
                    Text("\(s.runs) running, \(s.approvals) approvals, \(s.queued) queued")
                }
                if s.phase == "downloading" {
                    ProgressView(value: Double(s.bytes), total: Double(max(s.total, 1))) {
                        Text("\(s.bytes) / \(s.total) bytes")
                    }
                }
                if s.phase == "available" {
                    Toggle("Wait for running sessions and approvals", isOn: $whenIdle)
                    Toggle("Open app afterward", isOn: $open)
                    action("Install and restart", ["update", "--version", s.target]
                           + (whenIdle ? ["--when-idle"] : []) + (open ? ["--open"] : []))
                } else if s.phase == "awaiting confirmation" {
                    action("Confirm installation", ["update", "confirm", s.id])
                } else if s.phase == "recovery required" {
                    action("Retry recovery", ["update", "recover"])
                } else if !s.watching {
                    action("Check for updates", ["update", "check"])
                }
                if ["awaiting confirmation", "downloading", "verifying", "waiting for idle"].contains(s.phase) {
                    action("Cancel", ["update", "cancel", s.id])
                }
            }
        }
        .task {
            await request(["update", "status"])
            while !Task.isCancelled {
                do { try await Task.sleep(for: .seconds(1)) } catch { break }
                if status?.watching == true { await request(["update", "status"]) }
            }
        }
        if let s = status {
            Section("Update preferences") {
                Toggle("Include preview releases", isOn: $preview)
                Toggle("Check GitHub daily and notify me", isOn: $daily)
                Text("Checks are manual by default. Installation always requires approval.")
                    .foregroundStyle(.secondary)
                SettingsSaveRow(language: language, state: $saveState,
                                changed: preview != (s.channel == "preview") || daily != (s.checks == "daily")) {
                    let channel = preview ? "preview" : "stable"
                    let checks = daily ? "daily" : "manual"
                    saveState = .saving
                    Task {
                        if channel != s.channel {
                            await request(["settings", "set", "update.channel", channel])
                            guard status?.channel == channel else { saveState = .failed; return }
                        }
                        if checks != s.checks { await request(["settings", "set", "update.checks", checks]) }
                        saveState = status?.checks == checks && error == nil ? .saved : .failed
                    }
                }
            }
            .disabled(loading || s.watching || s.phase == "awaiting confirmation" || s.phase == "unmanaged" || Bundle.main.object(forInfoDictionaryKey: "ShioriRelease") == nil)
        }
    }
}
