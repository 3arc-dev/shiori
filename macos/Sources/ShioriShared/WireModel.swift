import Foundation
import SwiftProtobuf

// JSON is confined to the boundary with the UI's Codable models.
enum WireModel {
    private typealias Object = [String: Any]
    private static let approvalLists = ["patterns", "previousPatterns", "mcp", "commands", "exactCommands"]
    private static let judgeLists = ["exclusions", "candidates", "evidence"]
    private static let overrideLists = ["patterns", "exclusions"]

    static func request<Input: Message>(method: String, params: Data, remote: Bool) throws -> Input {
        let data = params.isEmpty ? Data("{}".utf8) : params
        do {
            let keys: [String]
            switch method {
            case "threads.enqueue": keys = ["attachments"]
            case "projects.add", "projects.update": keys = ["additionalDirs"]
            case "autoApproval.matches": keys = ["entries"]
            case "defaultPermissionModes.set": keys = ["modes"]
            case "approvalSettings.set", "autoApproval.set": keys = ["previousExactCommands"]
            case "autoApproval.test", "judgeSettings.set": keys = []
            default: return try Input(jsonUTF8Bytes: data)
            }
            guard var object = try JSONSerialization.jsonObject(with: data) as? Object else {
                throw APIError.rpc(code: "invalid_params", message: "Expected an object")
            }
            // ProtoJSON would silently erase a null attachment list before HTTPS validation.
            if remote, method == "threads.enqueue", object["attachments"] != nil {
                throw APIError.rpc(code: "invalid_params", message: "Remote enqueue does not accept attachments")
            }
            wrap(keys, in: &object)
            if method != "judgeSettings.set", var settings = object["settings"] as? Object {
                wrap(approvalLists, in: &settings)
                object["settings"] = settings
            }
            let judgeKey = method == "judgeSettings.set" ? "settings" : "judge"
            if let value = object[judgeKey] {
                guard var judge = value as? Object, !containsNull(judge) else {
                    throw APIError.rpc(code: "invalid_params", message: "Invalid judge settings")
                }
                if let projects = judge["projects"] as? [String: Object] {
                    judge["projects"] = projects.mapValues { project in
                        var project = project
                        wrap(overrideLists, in: &project)
                        return project
                    }
                }
                wrap(judgeLists + ["projects"], in: &judge)
                object[judgeKey] = judge
            }
            return try Input(jsonUTF8Bytes: encode(object))
        } catch let error as APIError {
            throw error
        } catch {
            throw APIError.rpc(code: "invalid_params", message: "Invalid parameters for \(method)")
        }
    }

    private static func containsNull(_ value: Any) -> Bool {
        if let object = value as? Object { return object.values.contains(where: containsNull) }
        if let array = value as? [Any] { return array.contains(where: containsNull) }
        return value is NSNull
    }

    // An empty collection must still set the wrapper's presence bit.
    private static func wrap(_ keys: [String], in object: inout Object) {
        for key in keys {
            if let value = object[key], !(value is NSNull) { object[key] = ["items": value] }
        }
    }

    private static func unwrapLists(_ keys: [String], in object: inout Object) {
        for key in keys {
            if let wrapper = object[key] as? Object { object[key] = wrapper["items"] ?? [] }
        }
    }

    private static func restoreLists(_ keys: [String], in object: inout Object) {
        for key in keys where object[key] == nil { object[key] = [] }
    }

    private static func encode(_ value: Any) throws -> Data {
        try JSONSerialization.data(withJSONObject: value, options: .withoutEscapingSlashes)
    }

    static func result<Output: Message>(method: String, response: Output) throws -> Data {
        var options = JSONEncodingOptions()
        options.alwaysPrintInt64sAsNumbers = true
        let data = try response.jsonUTF8Data(options: options)
        func object() throws -> Object {
            guard let value = try JSONSerialization.jsonObject(with: data) as? Object else {
                throw APIError.invalidResponse("Expected an object for \(method)")
            }
            return value
        }

        var result: Object
        switch method {
        case "skills.list", "remote.devices", "remote.pending":
            return try encode(object()["items"] ?? [])
        case "projects.list":
            var projects = try object()["items"] as? [Object] ?? []
            for i in projects.indices { restoreLists(["additionalDirs"], in: &projects[i]) }
            return try encode(projects)
        case "threads.list":
            var threads = try object()["items"] as? [Object] ?? []
            for i in threads.indices { restoreSummary(&threads[i]) }
            return try encode(threads)
        case "threads.get", "threads.getMobile", "threads.getMobileTurns", "targets.live":
            result = try object()
            let mobile = method != "threads.get"
            if method == "targets.live" {
                if var models = result["models"] as? Object {
                    restoreModels(&models)
                    result["models"] = models
                }
            } else if method != "threads.getMobileTurns" {
                restoreLists(["additionalDirs", "availableCommands", "queuedMessages"], in: &result)
                if mobile { restoreSummary(&result) }
                else { restoreLists(["handoffTo", "subagentTo"], in: &result) }
                if var draft = result["draft"] as? Object {
                    restoreLists(["attachments"], in: &draft)
                    result["draft"] = draft
                }
                if !mobile, var messages = result["queuedMessages"] as? [Object] {
                    for i in messages.indices { restoreLists(["attachments"], in: &messages[i]) }
                    result["queuedMessages"] = messages
                }
            }
            var turns = result["turns"] as? [Object] ?? []
            for i in turns.indices {
                restoreLists(["attachments"], in: &turns[i])
                var events = turns[i]["events"] as? [Object] ?? []
                for j in events.indices { try restoreEvent(&events[j], mobile: mobile) }
                turns[i]["events"] = events
            }
            result["turns"] = turns
        case "threads.dequeue":
            result = try object()
            if var message = result["message"] as? Object {
                restoreLists(["attachments"], in: &message)
                result["message"] = message
            }
        case "models.list":
            result = try object()
            restoreModels(&result)
        case "approvalSettings.get":
            result = try object()
            restoreLists(approvalLists, in: &result)
        case "autoApproval.history":
            result = try object()
            var entries = result["entries"] as? [Object] ?? []
            for i in entries.indices { restoreLists(["operations", "ruleLines", "suggestions"], in: &entries[i]) }
            result["entries"] = entries
        case "autoApproval.matches":
            result = try object()
            restoreLists(["matchedIds", "deniedIds"], in: &result)
        case "autoApproval.organize":
            result = try object()
            restoreLists(["patterns"], in: &result)
        case "autoApproval.set", "judgeSettings.get", "judgeSettings.set", "judgeKey.set", "judgeKey.clear":
            result = try object()
            if var settings = result["settings"] as? Object {
                unwrapLists(judgeLists, in: &settings)
                if let wrapper = settings["projects"] as? Object {
                    var projects = wrapper["items"] as? [String: Object] ?? [:]
                    for id in projects.keys { unwrapLists(overrideLists, in: &projects[id, default: [:]]) }
                    settings["projects"] = projects
                }
                if var candidates = settings["candidates"] as? [Object] {
                    for i in candidates.indices { restoreLists(["verifiedConditions"], in: &candidates[i]) }
                    settings["candidates"] = candidates
                }
                result["settings"] = settings
            }
        case "defaultPermissionModes.get", "defaultPermissionModes.set":
            result = try object()
            result["modes"] = result["modes"] ?? [:]
        case "app.status":
            result = try object()
            restoreLists(["capabilities"], in: &result)
        case "providers.diagnostics":
            result = try object()
            restoreLists(["providers"], in: &result)
        case "quota.get":
            result = try object()
            restoreLists(["rows"], in: &result)
        case "threads.approvalRecovery":
            result = try object()
            restoreLists(["requests"], in: &result)
        default: return data
        }
        return try encode(result)
    }

    private static func restoreModels(_ result: inout Object) {
        for provider in ["codex", "pi", "agy", "claude", "cursor"] {
            var models = result[provider] as? [Object] ?? []
            for i in models.indices { unwrapLists(["efforts"], in: &models[i]) }
            result[provider] = models
        }
        result["errors"] = result["errors"] ?? [:]
    }

    private static func restoreSummary(_ thread: inout Object) {
        restoreLists(["handoffTo", "subagentTo"], in: &thread)
        var tools = thread["runningTools"] as? [Object] ?? []
        for i in tools.indices { unwrapProjection(&tools[i]) }
        thread["runningTools"] = tools
    }

    private static func restoreEvent(_ event: inout Object, mobile: Bool) throws {
        restoreLists(["options"], in: &event)
        if mobile {
            unwrapProjection(&event)
            return
        }
        // Extra provider keys are opaque to the Swift view model. The
        // complete local payload remains available to the CLI.
        event.removeValue(forKey: "extraJson")
        restoreLists(["commandCandidates", "approvalOperations", "approvalRuleLines"], in: &event)
        for key in ["input", "output"] {
            guard let encoded = event[key] as? String else { continue }
            guard let bytes = Data(base64Encoded: encoded),
                  let value = try? JSONSerialization.jsonObject(with: bytes, options: .fragmentsAllowed) else {
                throw APIError.invalidResponse("Invalid event \(key)")
            }
            event[key] = value
        }
    }

    // Project only the known oneofs. Arbitrary local tool JSON must remain untouched.
    private static func unwrapProjection(_ event: inout Object) {
        for key in ["input", "output"] {
            guard let value = event[key] as? Object else { continue }
            if var fields = value["fields"] as? Object {
                if let changes = fields["changes"] as? [Object] {
                    fields["changes"] = fileChanges(changes)
                }
                event[key] = fields
            } else if let changes = value["changes"] as? Object {
                event[key] = fileChanges(changes["items"] as? [Object] ?? [])
            } else {
                event[key] = value["text"] ?? value["number"] ?? value["flag"]
            }
        }
    }

    private static func fileChanges(_ changes: [Object]) -> [Object] {
        changes.map { change in
            var change = change
            if let kind = change["kind"] as? Object { change["kind"] = kind["text"] ?? kind["object"] }
            return change
        }
    }
}
