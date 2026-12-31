import Foundation
import XCTest
import ShioriShared
@testable import ShioriApp

private actor JudgeTransport: TestRPCTransport {
    var snapshots: [JudgeJSON] = []
    var failures: [APIError] = []
    func prepare(_ snapshots: [JudgeJSON] = [], failures: [APIError] = []) {
        self.snapshots = snapshots
        self.failures = failures
    }
    var conflict = false
    func conflictOnce() { conflict = true }
    private var requests: [(method: String, params: JudgeJSON)] = []
    func call(method: String, params: Data) async throws -> Data {
        requests.append((method, try JSONDecoder().decode(JudgeJSON.self, from: params)))
        if method.hasSuffix(".set"), !failures.isEmpty { throw failures.removeFirst() }
        let result: JudgeJSON
        switch method {
        case "autoApproval.set" where conflict:
            conflict = false
            throw APIError.rpc(code: "invalid_params", message: "Approval rules have changed. Reopen settings")
        case "judgeSettings.get":
            result = .object(["settings": snapshots.isEmpty ? .object([:]) : snapshots.removeFirst(),
                              "revision": .string("r" + String(snapshots.count)), "keyConfigured": .bool(false)])
        case "judgeSettings.set":
            guard case .object(let fields) = requests.last?.params else { throw APIError.invalidResponse("Missing settings") }
            result = .object(["settings": fields["settings"] ?? .object([:]), "keyConfigured": .bool(true)])
        case "approvalSettings.get":
            result = .object(["patterns": .array([.string("removed"), .string("remote")]),
                              "commands": .array([]), "mcp": .array([]), "exactCommands": .array([])])
        case "autoApproval.test":
            result = .object(["allow": .bool(false), "summary": .string("Review"), "reason": .string("excluded"), "durationMs": .number(8),
                              "route": .string("local")])
        case "autoApproval.history":
            result = .object(["entries": .array([.object([
                "id": .string("e1"), "title": .string("git status"), "source": .string("manual"),
                "operations": .array([.string("shell git status")]), "outcome": .string("denied"),
                "ruleLines": .array([.number(2)]), "reason": .string("excluded"),
                "suggestions": .array([.string("shell git status")]),
            ])])])
        case "autoApproval.organize":
            result = .object(["patterns": .array([.string("shell git diff --(stat|check)")])])
        case "autoApproval.matches":
            result = .object(["matchedIds": .array([.string("e1")]), "deniedIds": .array([.string("e1")])])
        default:
            result = .object(["settings": .object([:]), "keyConfigured": .bool(true)])
        }
        return try JSONEncoder().encode(result)
    }
    func close() {}
    func captured() -> [(method: String, params: JudgeJSON)] { requests }
}

final class JudgeSettingsTests: XCTestCase {
    func testApprovalLanguageTracksResolvedDisplayLanguage() throws {
        let root = FileManager.default.temporaryDirectory.appendingPathComponent(UUID().uuidString)
        try FileManager.default.createDirectory(at: root.appendingPathComponent("local"), withIntermediateDirectories: true)
        defer { try? FileManager.default.removeItem(at: root) }
        let file = root.appendingPathComponent("local/approval-language")
        for language in [UILanguage.japanese, .english, .system] {
            try language.writeApprovalLanguage(root: root)
            XCTAssertEqual(try String(contentsOf: file, encoding: .utf8), language.resolved().rawValue)
        }
    }

    func testSparseSettingsPreserveBackendRecords() throws {
        let input = Data(#"{"settings":{"enabled":false,"candidates":[{"projectId":"p","verified":false}],"projects":{"p":{"enabled":false}}},"keyConfigured":false}"#.utf8)
        let response = try JSONDecoder().decode(JudgeSettingsResponse.self, from: input)
        XCTAssertFalse(response.keyConfigured)
        let data = try JSONEncoder().encode(response.settings)
        XCTAssertEqual(try JSONDecoder().decode([String: JudgeJSON].self, from: data), response.settings)
        XCTAssertNil(response.settings["evidence"])
    }

    func testProjectOverridesInheritAndDestinationBinding() {
        var draft = JudgeDraft(settings: ["preset": .string("custom"), "baseURL": .string("https://example.com/v1")])
        XCTAssertEqual(draft.effective("enabled", project: "p"), .bool(false))
        XCTAssertEqual(draft.effective("timeoutSeconds", project: "p"), .number(30))
        XCTAssertEqual(draft.effective("dangerThreshold", project: "p"), .number(50))
        draft.set("dangerThreshold", value: .number(100), project: "")
        draft.set("dangerThreshold", value: .number(0), project: "p")
        XCTAssertEqual(draft.effective("dangerThreshold", project: "p"), .number(0))
        XCTAssertTrue(draft.isWellFormed)
        draft.set("dangerThreshold", value: nil, project: "p")
        XCTAssertNil(draft.overrides("p")["dangerThreshold"])
        XCTAssertEqual(draft.effective("dangerThreshold", project: "p"), .number(100))
        XCTAssertTrue(draft.destinationMatchesGlobal(project: "p"))
        draft.set("baseURL", value: .string("https://example.org/v1"), project: "p")
        XCTAssertFalse(draft.destinationMatchesGlobal(project: "p"))
        draft.set("baseURL", value: nil, project: "p")
        XCTAssertTrue(draft.destinationMatchesGlobal(project: "p"))
        draft.set("enabled", value: .bool(false), project: "p")
        XCTAssertEqual(draft.overrides("p")["enabled"], .bool(false))
        XCTAssertTrue(draft.isWellFormed)
        draft.settings["projects"] = .object(["p": .bool(true)])
        XCTAssertFalse(draft.isWellFormed)
    }

    func testExplicitProjectPresetWithPinnedURL() {
        var draft = JudgeDraft(settings: ["preset": .string("custom"), "baseURL": .string("https://example.com/v1")])
        for (preset, url) in [("opencodeGo", "https://opencode.ai/inference/go/v1"), ("openRouter", "https://openrouter.ai/api/v1")] {
            draft.set("preset", value: .string(preset), project: "p")
            draft.set("baseURL", value: .string(url), project: "p")
            XCTAssertEqual(draft.effective("preset", project: "p"), .string(preset))
            XCTAssertEqual(draft.effective("baseURL", project: "p"), .string(url))
            XCTAssertFalse(draft.destinationMatchesGlobal(project: "p"))
        }
        draft.set("baseURL", value: .string("https://example.org/v1"), project: "p")
        XCTAssertEqual(draft.effective("preset", project: "p"), .string("custom"))
    }

    func testEnglishAndJapaneseText() {
        XCTAssertEqual(UIString.judgeGlobalSettings.text(.english), "Global settings")
        XCTAssertEqual(UIString.judgeGlobalSettings.text(.japanese), "全体設定")
        XCTAssertEqual(UIString.judgeCustom.text(.english), "Custom")
        XCTAssertEqual(UIString.judgeCustom.text(.japanese), "カスタム")
    }

    func testTurningOffSuggestionsRestoresOnlySavedConsent() {
        let form = AutoApprovalForm()
        form.draft.settings["suggestNext"] = .bool(true)
        form.draft.settings["suggestConsentProvider"] = .string("pi")
        XCTAssertEqual(form.togglingSuggestions(false).settings, form.saved.settings)
        form.saved.settings["suggestConsentProvider"] = .string("codex")
        form.saved.settings["suggestNext"] = .bool(true)
        let disabled = form.togglingSuggestions(false)
        XCTAssertFalse(disabled.suggests)
        XCTAssertEqual(disabled.string("suggestConsentProvider"), "codex")
    }

    func testPresetSwitchesAndConsentForGlobalAndProject() {
        var draft = JudgeDraft(settings: ["preset": .string("custom"), "baseURL": .string("https://example.com/v1")])
        draft.settings["enabled"] = .bool(true)
        draft.set("enabled", value: .bool(true), project: "p")
        let form = AutoApprovalForm()
        form.draft = draft
        form.confirmed = draft.destinations
        draft.set("dangerThreshold", value: .number(100), project: "p")
        XCTAssertFalse(form.needsConsent(draft))
        draft.selectPreset("opencodeGo", project: "")
        XCTAssertTrue(form.needsConsent(draft))
        XCTAssertEqual(draft.effective("baseURL", project: ""), .string("https://opencode.ai/inference/go/v1"))
        form.confirmed = draft.destinations
        draft.selectPreset("openRouter", project: "")
        XCTAssertTrue(form.needsConsent(draft))
        XCTAssertEqual(draft.effective("baseURL", project: ""), .string("https://openrouter.ai/api/v1"))
        form.confirmed = draft.destinations
        draft.editURL("https://example.org/v1", project: "p")
        XCTAssertTrue(form.needsConsent(draft))
        XCTAssertEqual(draft.effective("preset", project: "p"), .string("custom"))
        form.confirmed = draft.destinations
        draft.selectPreset("opencodeGo", project: "p")
        XCTAssertTrue(form.needsConsent(draft))
        XCTAssertEqual(draft.effective("preset", project: "p"), .string("opencodeGo"))
        XCTAssertEqual(draft.effective("baseURL", project: "p"), .string("https://opencode.ai/inference/go/v1"))
        XCTAssertNil(draft.overrides("p")["baseURL"])
        XCTAssertFalse(draft.destinationMatchesGlobal(project: "p"))
        form.confirmed = draft.destinations
        draft.selectPreset("openRouter", project: "p")
        XCTAssertFalse(form.needsConsent(draft))
        XCTAssertEqual(draft.effective("baseURL", project: "p"), .string("https://openrouter.ai/api/v1"))
        XCTAssertTrue(draft.destinationMatchesGlobal(project: "p"))
    }

    func testKeyOperationsUseGlobalDestinationAndNeverReturnKey() async throws {
        let transport = JudgeTransport()
        let client = APIClient(transport: transport)
        let response = try await client.setJudgeKey("synthetic-key", baseURL: "https://example.com/v1", preset: "custom")
        XCTAssertTrue(response.keyConfigured)
        XCTAssertTrue(response.settings.isEmpty)
        _ = try await client.clearJudgeKey()
        let requests = await transport.captured()
        XCTAssertEqual(requests[0].method, "judgeKey.set")
        XCTAssertEqual(requests[0].params, .object(["key": .string("synthetic-key"), "baseURL": .string("https://example.com/v1"), "preset": .string("custom")]))
        XCTAssertEqual(requests[1].method, "judgeKey.clear")
        XCTAssertEqual(requests[1].params, .object([:]))
    }

    @MainActor
    func testSaveRejectsOutOfRangeDangerThresholdBeforeRPC() async {
        let transport = JudgeTransport()
        let store = AppStore(api: APIClient(transport: transport))
        for (scope, value) in [("", -1.0), ("p", 101.0), ("p", 49.5)] {
            let form = AutoApprovalForm()
            form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
            form.draft.set("dangerThreshold", value: .number(value), project: scope)
            do {
                try await form.save(using: store)
                XCTFail("Expected threshold validation to fail")
            } catch {
                XCTAssertEqual(UILanguage.japanese.approvalMessage(error.localizedDescription),
                               "危険度の閾値は0〜100の整数で入力してください。")
            }
        }
        let requests = await transport.captured()
        XCTAssertTrue(requests.isEmpty)
    }

    @MainActor
    func testDangerThresholdSaveOnlySendsChangedJudgeField() async throws {
        let transport = JudgeTransport()
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: ["existing"]))
        form.saved = JudgeDraft(settings: ["enabled": .bool(false), "dangerThreshold": .number(50)])
        form.draft = form.saved
        form.draft.settings["dangerThreshold"] = .number(0)
        try await form.save(using: AppStore(api: APIClient(transport: transport)))
        let requests = await transport.captured()
        XCTAssertEqual(requests.map(\.method), ["judgeSettings.set"])
        XCTAssertEqual(requests.first?.params, .object(["settings": .object(["dangerThreshold": .number(0)])]))
    }

    @MainActor
    func testChangingModelOrEffortPersistsDefaultProvider() async throws {
        for (key, value) in [("model", "new"), ("effort", "high")] {
            let transport = JudgeTransport()
            let form = AutoApprovalForm()
            form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
            form.saved = JudgeDraft(settings: ["provider": .string("codex"), "model": .string("old"),
                                               "effort": .string("low")])
            form.draft = form.saved
            form.draft.settings[key] = .string(value)
            let expected = form.draft.settings
            try await form.save(using: AppStore(api: APIClient(transport: transport)))
            let calls = await transport.captured()
            guard case .object(let params) = calls.last?.params else { return XCTFail() }
            XCTAssertEqual(params["settings"], .object(expected))
            XCTAssertEqual(form.saved.settings, expected)
            XCTAssertFalse(form.changed)
        }
    }

    @MainActor
    func testSparseSaveKeepsSessionSelectionForEnable() async throws {
        let transport = JudgeTransport()
        let store = AppStore(api: APIClient(transport: transport))
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
        form.saved = JudgeDraft(settings: ["preset": .string("session"), "provider": .string("codex"),
                                           "model": .string("test"), "effort": .string("low")])
        form.draft = form.saved
        form.draft.settings["dangerThreshold"] = .number(51)
        try await form.save(using: store)
        XCTAssertFalse(form.changed)
        let thresholdCalls = await transport.captured()
        XCTAssertEqual(thresholdCalls.last?.params, .object(["settings": .object(["dangerThreshold": .number(51)])]))
        form.draft.settings["enabled"] = .bool(true)
        form.draft.confirm()
        try await form.save(using: store)
        let calls = await transport.captured()
        guard case .object(let params) = calls.last?.params,
              case .object(let patch) = params["settings"] else { return XCTFail() }
        XCTAssertEqual(params["expectedRevision"], .string("r0"))
        XCTAssertEqual(patch["provider"], .string("codex"))
        XCTAssertEqual(patch["consentProvider"], .string("codex"))
        XCTAssertEqual(patch["model"], .string("test"))
        XCTAssertEqual(patch["effort"], .string("low"))
    }

    @MainActor
    func testTimeoutAndEditAfterFailure() async {
        let transport = JudgeTransport()
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
        for value in [0, 15.5, 31] {
            form.draft.settings["timeoutSeconds"] = .number(value)
            do {
                try await form.save(using: AppStore(api: APIClient(transport: transport)))
                XCTFail()
            } catch {
                XCTAssertTrue(error.localizedDescription.contains("whole number"))
                form.error = error.localizedDescription
            }
            form.draft = form.saved
            XCTAssertNil(form.error)
        }
        let calls = await transport.captured()
        XCTAssertTrue(calls.isEmpty)
    }

    @MainActor
    func testProjectEnableRejectsChangedDestinationAfterConflict() async {
        let transport = JudgeTransport()
        await transport.prepare([.object(["provider": .string("codex")]), .object(["provider": .string("claude")])],
                                failures: [.rpc(code: "conflict", message: "Changed")])
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
        form.saved = JudgeDraft(settings: ["provider": .string("codex"), "consentProvider": .string("codex")])
        form.draft = form.saved
        form.draft.set("enabled", value: .bool(true), project: "p")
        do {
            try await form.save(using: AppStore(api: APIClient(transport: transport)))
            XCTFail()
        } catch {
            XCTAssertTrue(error.localizedDescription.contains("destination changed"))
        }
        let calls = await transport.captured()
        XCTAssertEqual(calls.map(\.method), ["judgeSettings.get", "judgeSettings.set", "judgeSettings.get"])
    }

    @MainActor
    func testAssistantModelEditRejectsConcurrentProviderChange() async throws {
        let transport = JudgeTransport()
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
        let data = Data(#"{"keyConfigured":false,"settings":{"preset":"openRouter","assistantProvider":"pi","assistantModel":"old"}}"#.utf8)
        form.apply(try JSONDecoder().decode(JudgeSettingsResponse.self, from: data))
        form.draft.settings["assistantModel"] = .string("new")
        await transport.prepare([.object(["preset": .string("openRouter"), "assistantProvider": .string("codex")])])
        do {
            try await form.save(using: AppStore(api: APIClient(transport: transport)))
            XCTFail("Saved the model under a different provider")
        } catch {
            XCTAssertTrue(error.localizedDescription.contains("destination changed"))
        }
        let calls = await transport.captured()
        XCTAssertEqual(calls.map(\.method), ["judgeSettings.get"])
    }

    @MainActor
    func testSessionEditsRejectRemoteSwitchToHTTP() async throws {
        for key in ["provider", "model", "effort"] {
            let transport = JudgeTransport()
            await transport.prepare([.object([
                "enabled": .bool(true), "preset": .string("custom"),
                "baseURL": .string("https://example.com"), "model": .string("http-model"),
            ])], failures: [])
            let form = AutoApprovalForm()
            form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
            let data = Data("""
            {"keyConfigured":false,"settings":{"enabled":true,"preset":"session",
            "provider":"codex","consentProvider":"codex","model":"session-model"}}
            """.utf8)
            form.apply(try JSONDecoder().decode(JudgeSettingsResponse.self, from: data))
            if key == "provider" {
                form.draft.settings["provider"] = .string("claude")
                form.draft.settings["consentProvider"] = .string("claude")
            } else {
                form.draft.settings[key] = .string(key == "model" ? "new" : "high")
            }
            do {
                try await form.save(using: AppStore(api: APIClient(transport: transport)))
                XCTFail(key)
            } catch {
                XCTAssertTrue(error.localizedDescription.contains("destination changed"), key)
            }
            let calls = await transport.captured()
            XCTAssertEqual(calls.map(\.method), ["judgeSettings.get"], key)
        }
    }

    @MainActor
    func testExclusionsMergeOnRetry() async throws {
        let transport = JudgeTransport()
        let remote: JudgeJSON = .array([.string("old"), .string("remote")])
        await transport.prepare([.object([:]), .object([
            "enabled": .bool(true), "exclusions": remote, "projects": .object(["p": .object(["exclusions": remote, "prompt": .string("keep")])]),
        ])], failures: [.rpc(code: "conflict", message: "Changed")])
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: []))
        for scope in ["", "p"] {
            form.saved.set("exclusions", value: .array([.string("old")]), project: scope)
            form.draft.set("exclusions", value: .array([.string("local")]), project: scope)
        }
        try await form.save(using: AppStore(api: APIClient(transport: transport)))
        let calls = await transport.captured()
        guard case .object(let params) = calls.last?.params,
              case .object(let patch) = params["settings"] else { return XCTFail() }
        XCTAssertEqual(params["expectedRevision"], .string("r0"))
        let merged: JudgeJSON = .array([.string("remote"), .string("local")])
        XCTAssertEqual(patch["exclusions"], merged)
        XCTAssertEqual(patch["projects"], .object(["p": .object(["exclusions": merged, "prompt": .string("keep")])]))
    }

    @MainActor
    func testRulesRetryShowsMergedLinesAndStopsAfterSecondFailure() async {
        for message in ["Invalid approval expression on line 3", "Approval rules have changed. Reopen settings"] {
            let transport = JudgeTransport()
            await transport.prepare(failures: [
                .rpc(code: "invalid_params", message: "Exact-match rules have changed. Reopen settings"),
                .rpc(code: "invalid_params", message: message),
            ])
            let form = AutoApprovalForm()
            form.loadRules(ApprovalSettings(mcp: [], commands: [], exactCommands: ["date"], patterns: ["removed"]))
            form.patternText = "removed\nshell [bad"
            do {
                try await form.save(using: AppStore(api: APIClient(transport: transport)))
                XCTFail()
            } catch {
                XCTAssertEqual(error.localizedDescription, message)
            }
            XCTAssertEqual(form.patternText, "removed\nremote\nshell [bad")
            XCTAssertTrue(form.changed)
            let calls = await transport.captured()
            XCTAssertEqual(calls.map(\.method), ["approvalSettings.set", "approvalSettings.get", "approvalSettings.set"])
        }
    }

    @MainActor
    func testCombinedSaveReappliesRuleEditsAfterConflict() async throws {
        let transport = JudgeTransport()
        await transport.conflictOnce()
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], patterns: ["removed", "deletedRemotely"]))
        form.patternText = "deletedRemotely\nlocal"
        form.draft.settings["dangerThreshold"] = .number(0)
        try await form.save(using: AppStore(api: APIClient(transport: transport)))
        let requests = await transport.captured()
        XCTAssertEqual(requests.map(\.method), ["autoApproval.set", "approvalSettings.get", "autoApproval.set"])
        guard case .object(let params) = requests.last?.params,
              case .object(let rules) = params["settings"] else { return XCTFail("Missing rules") }
        XCTAssertEqual(rules["previousPatterns"], .array([.string("removed"), .string("remote")]))
        XCTAssertEqual(rules["patterns"], .array([.string("remote"), .string("local")]))
        XCTAssertEqual(params["judge"], .object(["dangerThreshold": .number(0)]))
        XCTAssertFalse(form.changed)
    }

    func testSettingsRPCUsesExpectedMethodsAndParams() async throws {
        let transport = JudgeTransport()
        let client = APIClient(transport: transport)
        _ = try await client.fetchJudgeSettings()
        _ = try await client.saveJudgeSettings(["enabled": .bool(false), "projects": .object([:])])
        let requests = await transport.captured()
        XCTAssertEqual(requests[0].method, "judgeSettings.get")
        XCTAssertEqual(requests[0].params, .object([:]))
        XCTAssertEqual(requests[1].method, "judgeSettings.set")
        XCTAssertEqual(requests[1].params, .object(["settings": .object(["enabled": .bool(false), "projects": .object([:])])]))
    }

    func testSessionConsentTracksDestinationAndNewlyEnabledProjects() throws {
        let form = AutoApprovalForm()
        XCTAssertTrue(form.draft.session)
        var next = form.draft
        next.settings["provider"] = .string("codex")
        next.settings["model"] = .string("model-a")
        next.set("enabled", value: .bool(true), project: "p")
        XCTAssertTrue(form.needsConsent(next))
        next.confirm()
        XCTAssertEqual(next.settings["consentProvider"], .string("codex"))
        let data = try JSONEncoder().encode(JudgeJSON.object([
            "settings": .object(next.settings), "keyConfigured": .bool(false),
        ]))
        form.apply(try JSONDecoder().decode(JudgeSettingsResponse.self, from: data))
        XCTAssertFalse(form.needsConsent(next))
        next.settings["prompt"] = .string("global")
        next.set("prompt", value: .string("extra"), project: "p")
        XCTAssertEqual(next.string("prompt", project: "p"), "global\nextra")
        XCTAssertFalse(form.needsConsent(next))
        next.settings["model"] = .string("model-b")
        next.settings["effort"] = .string("low")
        XCTAssertFalse(form.needsConsent(next))
        next.settings["provider"] = .string("pi")
        XCTAssertFalse(next.hasProviderConsent)
        XCTAssertTrue(form.needsConsent(next))
        next = form.draft
        next.settings["enabled"] = .bool(true)
        XCTAssertTrue(form.needsConsent(next))
        form.draft = next
        next.set("exclusions", value: .array([.string("git push")]), project: "inherited")
        XCTAssertFalse(form.needsConsent(next))
        next.set("enabled", value: .bool(false), project: "disabled")
        XCTAssertFalse(form.needsConsent(next))
        form.draft = next
        next.set("enabled", value: nil, project: "disabled")
        XCTAssertTrue(form.needsConsent(next))
    }

    func testCombinedRulesAndExplicitEmptyExclusions() {
        let form = AutoApprovalForm()
        let rules = ApprovalSettings(mcp: [.init(server: "server", tool: "tool")],
                                     commands: ["^ls$"], exactCommands: ["pwd"], patterns: ["shell pwd", "shell ls"])
        form.loadRules(rules)
        XCTAssertFalse(form.changed)
        XCTAssertEqual(form.patternText, "shell pwd\nshell ls")
        form.patternText = "shell pwd\n\nshell git status\n"
        XCTAssertTrue(form.changed)
        XCTAssertEqual(form.rules, ApprovalSettings(mcp: [], commands: [], exactCommands: [],
                                                   patterns: ["shell pwd", "shell git status"],
                                                   previousPatterns: rules.patterns))
        XCTAssertEqual(form.savedRules?.exactCommands, ["pwd"])
        form.project = "p"
        XCTAssertEqual(form.patternText, "")
        form.addPatterns("shell pwd\ntool Read .*\nmcp shiori read_session .*")
        XCTAssertEqual(form.effectivePatterns, ["shell pwd", "shell git status", "tool Read .*", "mcp shiori read_session .*"])
        XCTAssertEqual(form.rules.patterns, ["shell pwd", "shell git status"])
        XCTAssertNil(form.draft.settings["patterns"])
        form.patternText += "\n"
        form.project = "q"
        XCTAssertEqual(form.effectivePatterns, ["shell pwd", "shell git status"])
        form.draft.settings["exclusions"] = .array([.string("ls"), .string("")])
        form.draft.set("exclusions", value: .array([.string("")]), project: "p")
        let clean = JudgeDraft(settings: form.draft.cleanedSettings)
        XCTAssertEqual(clean.effective("exclusions", project: ""), .array([.string("ls")]))
        XCTAssertEqual(clean.effective("exclusions", project: "p"), .array([]))
        XCTAssertEqual(clean.overrides("p")["patterns"], .array([.string("tool Read .*"), .string("mcp shiori read_session .*")]))
    }

    func testBulkSuggestionsUseOnlyUnmatchedManualApprovalsAndPreserveEdits() throws {
        func entry(_ id: String, _ rules: [String], source: String = "manual", outcome: String = "allowed") throws -> ApprovalHistoryEntry {
            let object: [String: Any] = [
                "id": id, "title": "Run", "operations": [], "source": source, "outcome": outcome,
                "ruleLines": [], "reason": "", "suggestions": rules
            ]
            return try JSONDecoder().decode(ApprovalHistoryEntry.self, from: JSONSerialization.data(withJSONObject: object))
        }
        let entries = try [
            entry("first", ["shell pwd", "shell cat [a-z]+[.]txt"]),
            entry("second", ["shell cat [a-z]+[.]txt"]),
            entry("covered", ["shell git status"]),
            entry("denied", ["shell rm"], outcome: "denied"),
            entry("secret", ["hidden"], source: "secret"),
            entry("model", ["shell ls"], source: "model"),
            entry("empty", [])
        ]
        var selection = ApprovalRuleSelection()
        selection.append(entries, excluding: ["covered"], existing: ["shell pwd"])
        XCTAssertEqual(selection.ids, ["first", "second"])
        XCTAssertEqual(selection.text, "shell cat [a-z]+[.]txt")
        selection.text = "shell cat a[.]txt"
        selection.append([entries[0], entries[2]])
        XCTAssertEqual(selection.text, "shell cat a[.]txt\nshell git status")
    }

    func testOrganizeApprovalsRPC() async throws {
        let transport = JudgeTransport()
        let client = APIClient(transport: transport)
        let result = try await client.organizeApprovals(patterns: ["shell git diff --stat", "shell git diff --check"],
                                                        existing: ["shell pwd"], projectID: "p", provider: "codex", model: "m")
        XCTAssertEqual(result, ["shell git diff --(stat|check)"])
        let requests = await transport.captured()
        XCTAssertEqual(requests.count, 1)
        XCTAssertEqual(requests[0].method, "autoApproval.organize")
        XCTAssertEqual(requests[0].params, .object([
            "patterns": .array([.string("shell git diff --stat"), .string("shell git diff --check")]),
            "existing": .array([.string("shell pwd")]), "projectID": .string("p"),
            "provider": .string("codex"), "model": .string("m")
        ]))
    }

    func testHistoryAndMatchesRPC() async throws {
        let transport = JudgeTransport()
        let client = APIClient(transport: transport)
        let entries = try await client.approvalHistory()
        let entry = try XCTUnwrap(entries.first)
        XCTAssertEqual(entry.operations, ["shell git status"])
        XCTAssertEqual(entry.ruleLines, [2])
        XCTAssertEqual(entry.outcome, "denied")
        XCTAssertNil(entry.model)
        XCTAssertNil(entry.latencyMs)
        let matches = try await client.approvalMatches(entries: entries, patterns: entry.suggestions)
        XCTAssertEqual(matches.matchedIds, [entry.id])
        XCTAssertEqual(matches.deniedIds, [entry.id])
        let requests = await transport.captured()
        XCTAssertEqual(requests[0].params, .object([:]))
        XCTAssertEqual(requests[1].params, .object([
            "entries": .array([.object([
                "id": .string("e1"), "operations": .array([.string("shell git status")]), "outcome": .string("denied")
            ])]),
            "patterns": .array([.string("shell git status")])
        ]))
    }

    func testPreviewRequiresACompleteModelScore() throws {
        func preview(_ fields: String) throws -> AutoApprovalTestResult {
            let json = #"{"allow":false,"summary":"","reason":"Review","durationMs":0,"route":"model",\#(fields)}"#
            return try JSONDecoder().decode(AutoApprovalTestResult.self, from: Data(json.utf8))
        }
        XCTAssertEqual(try preview(#""danger":0,"dangerThreshold":0"#).score, ApprovalDanger(0, threshold: 0))
        XCTAssertNil(try preview(#""danger":90"#).score)
        XCTAssertNil(try preview(#""danger":90,"dangerThreshold":101"#).score)
    }

    func testModelApprovalHistoryDetails() throws {
        let data = Data(#"{"id":"x","title":"Model decision","operations":[],"source":"model","outcome":"allowed","ruleLines":[],"reason":"The reviewer classified this as a routine test.","suggestions":[],"summary":"shell go test …","model":"gpt-6-luna","latencyMs":42,"execution":"response_sent","approvalDanger":49,"approvalDangerThreshold":50}"#.utf8)
        let entry = try JSONDecoder().decode(ApprovalHistoryEntry.self, from: data)
        XCTAssertEqual(entry.summary, "shell go test …")
        XCTAssertEqual(publicApprovalModel(entry.model), "gpt-6-luna")
        XCTAssertEqual(entry.latencyMs, 42)
        XCTAssertEqual(entry.danger, ApprovalDanger(49, threshold: 50))
        XCTAssertEqual(UILanguage.japanese.approvalHistoryLabel(try XCTUnwrap(entry.execution)), UIString.approvalOutcomeSent.text(.japanese))
        XCTAssertEqual(UILanguage.japanese.approvalMessage(entry.reason), "モデルが通常のテストと判定しました。")
        XCTAssertEqual(UILanguage.english.approvalMessage(entry.reason), entry.reason)
    }

    func testPermissionHistoryFields() throws {
        let data = Data(#"{"type":"permission","approvalOperations":["shell pwd"],"approvalSource":"rule","approvalOutcome":"allowed","approvalRuleLines":[1]}"#.utf8)
        let event = try JSONDecoder().decode(AgentEventItem.self, from: data)
        XCTAssertEqual(event.approvalOperations, ["shell pwd"])
        XCTAssertEqual(event.approvalSource, "rule")
        XCTAssertEqual(event.approvalOutcome, "allowed")
        XCTAssertEqual(event.approvalRuleLines, [1])
    }

    func testCombinedSaveAndTestRPCUseCurrentDraft() async throws {
        let transport = JudgeTransport()
        let client = APIClient(transport: transport)
        let form = AutoApprovalForm()
        form.loadRules(ApprovalSettings(mcp: [], commands: [], exactCommands: ["date"], patterns: ["shell date"]))
        form.patternText = "shell ls"
        let rules = form.rules
        let judge: [String: JudgeJSON] = [
            "preset": .string("session"), "provider": .string("pi"), "effort": .string("low"),
            "model": .string("test"), "consentProvider": .string("pi"), "enabled": .bool(true),
            "prompt": .string("extra"), "timeoutSeconds": .number(30),
        ]
        let result = try await client.testAutoApproval(rules, judge: judge, projectID: "p", command: "ls | cat")
        XCTAssertFalse(result.allow)
        XCTAssertEqual(result.summary, "Review")
        XCTAssertEqual(result.reason, "excluded")
        XCTAssertEqual(result.durationMs, 8)
        XCTAssertEqual(result.route, "local")
        XCTAssertNil(result.score)
        _ = try await client.saveAutoApproval(rules, previousExactCommands: form.savedRules?.exactCommands ?? [], judge: judge)
        let requests = await transport.captured()
        let settings: JudgeJSON = .object([
            "mcp": .array([]), "commands": .array([]), "exactCommands": .array([]),
            "patterns": .array([.string("shell ls")]), "previousPatterns": .array([.string("shell date")]),
        ])
        XCTAssertEqual(requests.count, 2)
        XCTAssertEqual(requests[0].method, "autoApproval.test")
        XCTAssertEqual(requests[0].params, .object([
            "settings": settings, "judge": .object(judge), "projectID": .string("p"), "command": .string("ls | cat"),
        ]))
        XCTAssertEqual(requests[1].method, "autoApproval.set")
        XCTAssertEqual(requests[1].params, .object([
            "settings": settings, "judge": .object(judge), "previousExactCommands": .array([.string("date")]),
        ]))
    }
}
