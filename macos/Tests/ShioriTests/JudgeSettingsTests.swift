import Foundation
import XCTest
import ShioriShared
@testable import ShioriApp

private actor JudgeTransport: RPCTransport {
    private var requests: [[String: JudgeJSON]] = []
    func send(requestBody: Data) async throws -> Data {
        let request = try JSONDecoder().decode([String: JudgeJSON].self, from: requestBody)
        requests.append(request)
        let id = request["id"] ?? .number(0)
        let result: JudgeJSON = request["method"] == .string("autoApproval.test")
            ? .object(["allow": .bool(false), "summary": .string("Review"), "reason": .string("excluded"), "durationMs": .number(8)])
            : .object(["settings": .object([:]), "keyConfigured": .bool(true)])
        return try JSONEncoder().encode(JudgeJSON.object([
            "v": .number(1), "id": id,
            "result": result
        ]))
    }
    func close() {}
    func captured() -> [[String: JudgeJSON]] { requests }
}

final class JudgeSettingsTests: XCTestCase {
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
        XCTAssertEqual(draft.effective("minConfidence", project: "p"), .number(0.95))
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

    func testPresetSwitchesAndConsentForGlobalAndProject() {
        var draft = JudgeDraft(settings: ["preset": .string("custom"), "baseURL": .string("https://example.com/v1")])
        draft.settings["enabled"] = .bool(true)
        draft.set("enabled", value: .bool(true), project: "p")
        let form = AutoApprovalForm()
        form.draft = draft
        form.confirmed = draft.destinations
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
        XCTAssertEqual(requests[0]["method"], .string("judgeKey.set"))
        XCTAssertEqual(requests[0]["params"], .object(["key": .string("synthetic-key"), "baseURL": .string("https://example.com/v1"), "preset": .string("custom")]))
        XCTAssertEqual(requests[1]["method"], .string("judgeKey.clear"))
        XCTAssertEqual(requests[1]["params"], .object([:]))
    }

    func testSettingsRPCUsesAgreedEnvelope() async throws {
        let transport = JudgeTransport()
        let client = APIClient(transport: transport)
        _ = try await client.fetchJudgeSettings()
        _ = try await client.saveJudgeSettings(["enabled": .bool(false), "projects": .object([:])])
        let requests = await transport.captured()
        XCTAssertEqual(requests[0]["method"], .string("judgeSettings.get"))
        XCTAssertEqual(requests[0]["params"], .object([:]))
        XCTAssertEqual(requests[1]["method"], .string("judgeSettings.set"))
        XCTAssertEqual(requests[1]["params"], .object(["settings": .object(["enabled": .bool(false), "projects": .object([:])])]))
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
                                     commands: ["^ls$"], exactCommands: ["pwd"])
        form.loadRules(rules)
        XCTAssertEqual(form.rules, rules)
        form.commands[0].exact = false
        XCTAssertEqual(form.rules.exactCommands, [])
        XCTAssertEqual(form.rules.commands, ["pwd", "^ls$"])
        form.draft.settings["exclusions"] = .array([.string("ls"), .string("")])
        form.draft.set("exclusions", value: .array([.string("")]), project: "p")
        let clean = JudgeDraft(settings: form.draft.cleanedSettings)
        XCTAssertEqual(clean.effective("exclusions", project: ""), .array([.string("ls")]))
        XCTAssertEqual(clean.effective("exclusions", project: "p"), .array([]))
    }

    func testCombinedSaveAndTestRPCUseCurrentDraft() async throws {
        let transport = JudgeTransport()
        let client = APIClient(transport: transport)
        let rules = ApprovalSettings(mcp: [], commands: ["^ls$"], exactCommands: ["pwd"])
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
        _ = try await client.saveAutoApproval(rules, previousExactCommands: ["date"], judge: judge)
        let requests = await transport.captured()
        let settings: JudgeJSON = .object([
            "mcp": .array([]), "commands": .array([.string("^ls$")]), "exactCommands": .array([.string("pwd")]),
        ])
        XCTAssertEqual(requests.count, 2)
        XCTAssertEqual(requests[0]["method"], .string("autoApproval.test"))
        XCTAssertEqual(requests[0]["params"], .object([
            "settings": settings, "judge": .object(judge), "projectID": .string("p"), "command": .string("ls | cat"),
        ]))
        XCTAssertEqual(requests[1]["method"], .string("autoApproval.set"))
        XCTAssertEqual(requests[1]["params"], .object([
            "settings": settings, "judge": .object(judge), "previousExactCommands": .array([.string("date")]),
        ]))
    }
}
