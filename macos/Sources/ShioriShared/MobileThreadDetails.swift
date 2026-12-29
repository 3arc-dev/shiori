import Foundation

public struct MobileAttachment: Decodable, Equatable, Sendable {
    public let type: String
    public let size: Int

    public init(type: String, size: Int) {
        self.type = type
        self.size = size
    }
}

public extension Collection where Element == MobileAttachment {
    var imageCount: Int {
        reduce(0) { $0 + ($1.type == "image" ? 1 : 0) }
    }

    var textCount: Int {
        reduce(0) { $0 + ($1.type == "text" ? 1 : 0) }
    }

    var attachmentSummaryText: String? {
        guard !isEmpty else { return nil }
        let images = imageCount
        let texts = textCount
        let others = count - images - texts
        var parts: [String] = []
        if images > 0 { parts.append(images == 1 ? UIString.sharedOneImage.text(UILanguage.stored()) : String(format: UIString.sharedImages.text(UILanguage.stored()), Int64(images))) }
        if texts > 0 { parts.append(texts == 1 ? UIString.sharedOneTextAttachment.text(UILanguage.stored()) : String(format: UIString.sharedTextAttachments.text(UILanguage.stored()), Int64(texts))) }
        if others > 0 { parts.append(others == 1 ? UIString.sharedOneAttachment.text(UILanguage.stored()) : String(format: UIString.sharedAttachments.text(UILanguage.stored()), Int64(others))) }
        return parts.joined(separator: ", ")
    }

    var attachmentSummarySymbol: String {
        let images = imageCount
        return images > 0 && images == count ? "photo" : "paperclip"
    }
}

public struct MobileDraft: Decodable, Equatable, Sendable {
    public let prompt: String
    public let provider: ProviderKind
    public let model: String?
    public let effort: EffortLevel?
    public let fast: Bool?
    public let attachments: [MobileAttachment]?
}

public struct MobileTurn: Decodable, Equatable, Sendable, Identifiable {
    public let id: String
    public let prompt: String
    public let sentAt: String
    public let events: [AgentEventItem]
    public let status: String
    public let errorKind: ErrorKind?
    public let error: String?
    public let errorResetAt: String?
    public let attachments: [MobileAttachment]?
    public let truncated: Bool?
}

public struct MobileTurnPage: Decodable, Equatable, Sendable {
    public let threadId: String
    public let turns: [MobileTurn]
    public let hasMoreTurns: Bool
    public let nextCursor: String?

    public init(threadId: String, turns: [MobileTurn], hasMoreTurns: Bool, nextCursor: String? = nil) {
        self.threadId = threadId
        self.turns = turns
        self.hasMoreTurns = hasMoreTurns
        self.nextCursor = nextCursor
    }
}

public struct MobileThreadDetails: Decodable, Sendable {
    public let thread: ThreadItem
    public let draft: MobileDraft?
    public let turns: [MobileTurn]
    public let truncated: Bool?
    public let hasMoreTurns: Bool?
    public let nextCursor: String?

    public let deviceScope: String?
    public let executionBlock: String?

    private enum CodingKeys: String, CodingKey { case deviceScope, executionBlock, draft, turns, truncated, hasMoreTurns, nextCursor }
    public init(from decoder: Decoder) throws {
        thread = try ThreadItem(from: decoder)
        let container = try decoder.container(keyedBy: CodingKeys.self)
        deviceScope = try container.decodeIfPresent(String.self, forKey: .deviceScope)
        executionBlock = try container.decodeIfPresent(String.self, forKey: .executionBlock)
        draft = try container.decodeIfPresent(MobileDraft.self, forKey: .draft)
        turns = try container.decode([MobileTurn].self, forKey: .turns)
        truncated = try container.decodeIfPresent(Bool.self, forKey: .truncated)
        hasMoreTurns = try container.decodeIfPresent(Bool.self, forKey: .hasMoreTurns)
        nextCursor = try container.decodeIfPresent(String.self, forKey: .nextCursor)
    }
}

/// Data returned by the Mac; paths are never opened on the iPhone.
public struct MobileFilePreview: Decodable, Sendable {
    public let path: String
    public let kind: String
    public let data: Data
}
