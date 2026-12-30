import ShioriCore
import SwiftUI

private struct UpdateStatus: Decodable, Sendable {
    var installed, target, phase, id, channel, checks, message: String
    var bytes, total, runs, approvals, queued: Int
    var withdrawn: Bool

    var watching: Bool {
        ["authorizing recovery", "confirming", "downloading", "verifying", "waiting for idle",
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
            let recovery = arguments == ["update", "recover"]
            process.executableURL = recovery
                ? FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".local/lib/shiori/shiori-recovery")
                : url
            process.arguments = (recovery ? ["launch-recovery"] : arguments) + ["--json"]
            let pipe = Pipe()
            process.standardOutput = pipe
            process.standardError = FileHandle.nullDevice
            try process.run()
            let data = pipe.fileHandleForReading.readDataToEndOfFile()
            process.waitUntilExit()
            let result = try JSONDecoder().decode(UpdateStatus.self, from: data)
            if process.terminationStatus != 0 && result.phase == "saved" {
                throw CocoaError(.executableRuntimeMismatch)
            }
            return result
        }.value
    }

    static func showOutcome(_ store: AppStore) async {
        for _ in 0..<60 {
            guard let result = try? await command(["update", "status"]) else { return }
            if ["updated", "rolled back", "recovery required"].contains(result.phase) {
                store.alertMessage = "\(result.phase) · \(result.installed) \(result.message)"
                return
            }
            do { try await Task.sleep(for: .seconds(1)) } catch { return }
        }
    }

    private func request(_ arguments: [String]) async {
        guard !loading else { return }
        loading = true
        defer { loading = false }
        error = nil
        do {
            let report = try await Self.command(arguments)
            if report.phase == "unavailable" {
                error = report.message
                if arguments != ["update", "status"] {
                    let fresh = try await Self.command(["update", "status"])
                    if fresh.phase != "unavailable" { status = fresh }
                }
                return
            }
            if status == nil {
                preview = report.channel == "preview"
                daily = report.checks == "daily"
            }
            status = report
        } catch {
            self.error = title("Could not reach the local updater.", "更新ツールに接続できませんでした。")
        }
    }

    private func action(_ title: String, _ args: [String]) -> some View {
        Button(title) { Task { await request(args) } }.disabled(loading)
    }

    private func title(_ english: String, _ japanese: String) -> String {
        language.resolved() == .japanese ? japanese : english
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
                if s.phase != "saved" {
                    Text(s.target.isEmpty ? s.phase : "\(s.phase) · \(s.target)").font(.headline)
                }
                if s.withdrawn { Text(title("Installed release withdrawn", "インストール済みの版は撤回済みです")).foregroundStyle(.red) }
                if !s.message.isEmpty { Text(s.message).textSelection(.enabled) }
                if s.runs + s.approvals + s.queued > 0 {
                    Text("\(s.runs) running, \(s.approvals) approvals, \(s.queued) queued")
                }
                if s.phase == "downloading" {
                    ProgressView(value: Double(min(s.bytes, s.total)), total: Double(max(s.total, 1))) {
                        Text("\(s.bytes) / \(s.total) bytes")
                    }
                }
                if s.phase == "available" {
                    Toggle(title("Wait for running sessions and approvals", "セッションと承認待ちが終わるまで待つ"), isOn: $whenIdle)
                    Toggle(title("Open app afterward", "更新後にアプリを開く"), isOn: $open)
                    action(title("Install and restart", "インストールして再起動"), ["update", "--version", s.target]
                           + (whenIdle ? ["--when-idle"] : []) + (open ? ["--open"] : []))
                } else if s.phase == "awaiting confirmation" {
                    action(title("Confirm installation", "インストールを承認"), ["update", "confirm", s.id])
                } else if s.phase == "recovery required" {
                    action(title("Retry recovery", "復旧を再試行"), ["update", "recover"])
                } else if !s.watching && s.phase != "unmanaged" && s.phase != "confirmation interrupted" {
                    action(title("Check for updates", "更新を確認"), ["update", "check"])
                }
                if ["awaiting confirmation", "confirmation interrupted", "downloading", "verifying", "waiting for idle"].contains(s.phase) {
                    action(title("Cancel", "キャンセル"), ["update", "cancel", s.id])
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
            Section(title("Update preferences", "更新設定")) {
                Toggle(title("Include preview releases", "プレビュー版を含める"), isOn: $preview)
                Toggle(title("Check GitHub daily and notify me", "毎日 GitHub で確認し、更新を通知する"), isOn: $daily)
                Text(title("Checks are manual by default. Installation always requires approval.", "既定では手動で確認します。インストールには毎回承認が必要です。"))
                    .foregroundStyle(.secondary)
                SettingsSaveRow(language: language, state: $saveState,
                                changed: preview != (s.channel == "preview") || daily != (s.checks == "daily")) {
                    let channel = preview ? "preview" : "stable"
                    let checks = daily ? "daily" : "manual"
                    saveState = .saving
                    Task {
                        if channel != s.channel {
                            await request(["settings", "set", "update.channel", channel])
                            guard error == nil, status?.phase == "saved", status?.channel == channel else { saveState = .failed; return }
                        }
                        if checks != s.checks {
                            await request(["settings", "set", "update.checks", checks])
                            guard error == nil, status?.phase == "saved", status?.checks == checks else { saveState = .failed; return }
                        }
                        await request(["update", "status"])
                        saveState = error == nil && status?.checks == checks && status?.channel == channel ? .saved : .failed
                    }
                }
            }
            .disabled(loading || s.watching || s.phase == "awaiting confirmation" || s.phase == "confirmation interrupted" || s.phase == "unmanaged" || s.phase == "recovery required" || Bundle.main.object(forInfoDictionaryKey: "ShioriRelease") == nil)
        }
    }
}
