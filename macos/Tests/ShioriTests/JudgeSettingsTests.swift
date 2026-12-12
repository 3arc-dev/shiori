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
        return try JSONEncoder().encode(JudgeJSON.object([
            "v": .number(1), "id": id,
            "result": .object(["settings": .object([:]), "keyConfigured": .bool(true)])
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
        XCTAssertEqual(draft.effective("timeoutSeconds", project: "p"), .number(5))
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
        var consent = true
        draft.selectPreset("opencodeGo", project: "", consent: &consent)
        XCTAssertFalse(consent)
        XCTAssertEqual(draft.effective("baseURL", project: ""), .string("https://opencode.ai/inference/go/v1"))
        consent = true
        draft.selectPreset("openRouter", project: "", consent: &consent)
        XCTAssertFalse(consent)
        XCTAssertEqual(draft.effective("baseURL", project: ""), .string("https://openrouter.ai/api/v1"))
        consent = true
        draft.editURL("https://example.org/v1", project: "p", consent: &consent)
        XCTAssertFalse(consent)
        XCTAssertEqual(draft.effective("preset", project: "p"), .string("custom"))
        consent = true
        draft.selectPreset("opencodeGo", project: "p", consent: &consent)
        XCTAssertFalse(consent)
        XCTAssertEqual(draft.effective("preset", project: "p"), .string("opencodeGo"))
        XCTAssertEqual(draft.effective("baseURL", project: "p"), .string("https://opencode.ai/inference/go/v1"))
        XCTAssertNil(draft.overrides("p")["baseURL"])
        XCTAssertFalse(draft.destinationMatchesGlobal(project: "p"))
        consent = true
        draft.selectPreset("openRouter", project: "p", consent: &consent)
        XCTAssertFalse(consent)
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
}
