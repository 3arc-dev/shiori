import SwiftUI
import ShioriShared

struct RunningBannerState: Equatable, Sendable {
    var expandedTurnID: String?
    func isExpanded(turnID: String?) -> Bool { turnID != nil && expandedTurnID == turnID }
    mutating func toggle(turnID: String?) {
        guard let turnID else { return }
        expandedTurnID = expandedTurnID == turnID ? nil : turnID
    }
    mutating func syncLatestTurnID(_ turnID: String?) {
        if expandedTurnID != nil && expandedTurnID != turnID { expandedTurnID = nil }
    }
    mutating func reset() { expandedTurnID = nil }
}

func stableToolRowKey(turnID: String, index: Int, event: AgentEventItem) -> String {
    "\(turnID):tool:\(index):\(event.name ?? event.title ?? event.type)"
}

/// A decided model audit event: the judge auto-approved the request and the
/// core recorded the decision. These are records only — they never render as
/// pending approvals, never offer an answer, and never reuse read-only styling.
func isModelDecisionAudit(_ event: AgentEventItem) -> Bool {
    event.type == "permission" && event.autoApproved == true && event.autoApprovedReason == "model"
}

/// Localized audit labels. The core sends sanitized values only; the raw event
/// title is never rendered — audits always use this fixed label.
enum ModelAuditText {
    static func language() -> UILanguage { UILanguage.stored().resolved() }

    static func sectionTitle(_ language: UILanguage) -> String {
        language == .japanese ? "モデル判定" : "Model Decisions"
    }
    static func decision(_ language: UILanguage) -> String {
        language == .japanese ? "モデル判定" : "Model decision"
    }
    static func allowed(_ language: UILanguage) -> String {
        language == .japanese ? "許可" : "Allowed"
    }
    static func model(_ language: UILanguage) -> String {
        language == .japanese ? "モデル" : "Model"
    }
    static func latency(_ language: UILanguage, _ value: Int) -> String {
        language == .japanese ? "\(value)ミリ秒" : "\(value) ms"
    }
    static func outcome(_ language: UILanguage, _ outcome: String?) -> String {
        switch outcome {
        case "decision_recorded": language == .japanese ? "判定を記録" : "Decision recorded"
        case "response_sent": language == .japanese ? "応答を送信" : "Response sent"
        case "completed": language == .japanese ? "完了" : "Completed"
        case "outcome_unknown": language == .japanese ? "結果は不明" : "Outcome unknown"
        // Manual fallback: the decision was routed back to a human and has not
        // been answered yet.
        case "manual": language == .japanese ? "人の回答待ち" : "Awaiting human answer"
        default: ""
        }
    }
}

/// Projection of a model decision audit event.
struct MobileModelDecisionAudit: Equatable, Sendable {
    let command: String?
    let model: String?
    let reasonCode: String?
    let outcome: String?
    let latencyMS: Int?
    let timestamp: Date?

    init?(event: AgentEventItem) {
        // A record without a decision can never be shown as decided.
        guard isModelDecisionAudit(event), event.decision != nil else { return nil }
        let trimmedCommand = event.command?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        command = trimmedCommand.isEmpty ? nil : trimmedCommand
        let trimmedModel = event.model?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        model = trimmedModel.isEmpty ? nil : trimmedModel
        let trimmedReason = event.reasonCode?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        reasonCode = trimmedReason.isEmpty ? nil : trimmedReason
        let trimmedOutcome = event.outcome?.trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
        outcome = trimmedOutcome.isEmpty ? nil : trimmedOutcome
        latencyMS = event.latencyMs.flatMap { $0 >= 0 && $0 <= 86400000 ? $0 : nil }
        timestamp = event.timestamp.flatMap(parseISO8601Date)
    }

    /// Audit icons distinguish states without asserting a successful result.
    /// A terminal `completed` outcome proves only that the provider reported a
    /// result for the correlated operation; the result itself may be a failure,
    /// so audits never use success styling.
    var statusIconName: String {
        switch outcome {
        case "completed": "checkmark.circle"
        case "outcome_unknown": "exclamationmark.circle"
        case "manual": "hourglass"
        default: "circle.dashed"
        }
    }
}

struct ConversationScrollMetrics: Equatable, Sendable {
    static let nearBottomThreshold = 8
    let distanceFromBottom: Int
    let scrollOffset: Int
    let tailHeight: Int
    let latestTurnID: String?
    var isNearBottom: Bool { distanceFromBottom <= Self.nearBottomThreshold }
}

struct ConversationScrollTracker: Equatable, Sendable {
    private(set) var isNearBottom = true
    private(set) var lastMetrics: ConversationScrollMetrics?
    var showsJumpToLatest: Bool { !isNearBottom }

    mutating func reset() { isNearBottom = true; lastMetrics = nil }
    mutating func jumpToLatest() { isNearBottom = true }

    /// Returns true when the scroll view should auto-follow to the bottom.
    mutating func update(_ metrics: ConversationScrollMetrics) -> Bool {
        let previous = lastMetrics
        let wasFollowing = isNearBottom
        lastMetrics = metrics
        guard let previous else {
            isNearBottom = metrics.isNearBottom
            return false
        }
        let grewTail = metrics.tailHeight > previous.tailHeight || metrics.latestTurnID != previous.latestTurnID
        let scrolledUp = metrics.scrollOffset < previous.scrollOffset
        if wasFollowing && !metrics.isNearBottom && !scrolledUp && grewTail {
            isNearBottom = true
            return true
        }
        isNearBottom = metrics.isNearBottom
        return false
    }
}

struct MobileRunningBannerModel: Equatable, Sendable {
    let title: String
    let isMonospacedTitle: Bool
    let isWaitingReview: Bool
    let thoughtSummary: String?
    let startedAt: Date?
    let historyEvents: [AgentEventItem]
}

func resolveRunningActivity(for detail: MobileThreadDetails) -> RunningActivity? {
    if let activity = runningActivity(for: detail.thread) { return activity }
    guard detail.thread.status == .running, detail.thread.runningTools?.isEmpty == false else { return nil }
    var fallback = detail.thread
    fallback.turns = []
    return runningActivity(for: fallback)
}

func makeRunningBannerModel(for detail: MobileThreadDetails) -> MobileRunningBannerModel? {
    guard detail.thread.status == .running else { return nil }
    let activity = resolveRunningActivity(for: detail)
    let thinkingStart = thinkingStartedAt(for: detail.thread)
    let fallbackStart = detail.turns.last.flatMap { parseISO8601Date($0.sentAt) }
    let thoughtSummary: String? = if activity == nil,
                                     let lastTurn = detail.turns.last,
                                     let thought = organizeTurnEvents(lastTurn.events, provider: detail.thread.provider).thought {
        extractLatestThoughtSummary(thought, maxLength: 120)
    } else {
        nil
    }
    let isWaitingReview = activity?.isWaitingReview == true
    return MobileRunningBannerModel(
        title: activity?.displayText ?? (thinkingStart == nil ? "Working" : "Thinking"),
        isMonospacedTitle: !isWaitingReview && activity?.command != nil,
        isWaitingReview: isWaitingReview,
        thoughtSummary: thoughtSummary,
        startedAt: activity == nil ? (thinkingStart ?? fallbackStart) : (activity?.startedAt ?? fallbackStart),
        historyEvents: runningActivityEvents(detail.turns.last?.events ?? [])
    )
}

private struct PromptOrigins: PreferenceKey {
    static let defaultValue: [Int: CGFloat] = [:]

    static func reduce(value: inout [Int: CGFloat], nextValue: () -> [Int: CGFloat]) {
        value.merge(nextValue(), uniquingKeysWith: { _, new in new })
    }
}

private extension View {
    @ViewBuilder func conversationScrollAnchor() -> some View {
        if #available(iOS 18, *) {
            defaultScrollAnchor(.bottom, for: .initialOffset)
        } else {
            defaultScrollAnchor(.bottom)
        }
    }

    func promptOrigin(_ index: Int) -> some View {
        background {
            GeometryReader { geometry in
                Color.clear.preference(key: PromptOrigins.self, value: [index: geometry.frame(in: .scrollView).minY])
            }
        }
    }
}

func mobilePromptTarget(in turns: [MobileTurn], origins: [Int: CGFloat], forward: Bool) -> String? {
    guard let first = origins.keys.min() else { return nil }
    // The last card is always mounted, even when intervening lazy rows are offscreen.
    // Lazy paragraph heights can settle a few points away from the requested anchor.
    let tolerance = CGFloat(ConversationScrollMetrics.nearBottomThreshold)
    var index = forward
        ? (origins.filter { $0.value <= tolerance }.keys.max() ?? max(0, first - 1)) + 1
        : origins.filter { $0.value < -tolerance }.keys.max() ?? first - 1
    while turns.indices.contains(index) {
        let id = turns[index].id
        if !id.hasPrefix("subagent-result-") { return id }
        index += forward ? 1 : -1
    }
    return nil
}

struct ThreadConversationView: View {
    let detail: MobileThreadDetails
    let previous: AppStore.PreviousSession?
    let allowRewind: Bool
    let onFileLink: (FileLinkTarget) -> Void
    @EnvironmentObject private var store: AppStore
    @State private var bannerState = RunningBannerState()
    @State private var jumpToEnd = false
    @State private var scrollTracker = ConversationScrollTracker()
    @State private var scrollTask: Task<Void, Never>?

    private var rewind: AppStore.OwnerPrompt? {
        guard allowRewind, previous == nil, detail.thread.rewindTurnId == nil,
              store.selectedID == detail.thread.id else { return nil }
        return store.rewindAction
    }

    private let bottomID = "mobile-conversation-bottom"
    private let contentSpace = "mobile-conversation-content"

    var body: some View {
        let turns = previous.map { $0.olderTurns + detail.turns } ?? store.displayedTurns
        let latestTurnID = detail.turns.last?.id
        let runningBanner = makeRunningBannerModel(for: detail)

        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    VStack(alignment: .leading, spacing: 4) {
                        if !detail.thread.isArchived {
                            let status = detail.thread.displayStatus
                            Label(status.label(store.language, error: detail.thread.resolvedErrorKind), systemImage: status.symbol)
                                .font(.caption).foregroundStyle(.secondary)
                        }
                        if detail.thread.executionOwner == "cli" && detail.thread.status.isActive {
                            Text("Stop this run on the computer running the CLI.").font(.footnote)
                        }
                        if detail.truncated == true {
                            Text("Some content has been omitted.").font(.footnote).foregroundStyle(.secondary)
                        }
                        ThreadStatusBannerView(thread: detail.thread, latestTurn: detail.turns.last)
                        ThreadExecutionInfo(thread: detail.thread)
                        if store.ownerRef == nil { RelatedThreadsSection(thread: detail.thread) }
                    }

                    OlderTurnsLoadView(
                        hasMore: previous?.hasMore ?? store.hasMoreOlderTurns,
                        isLoading: previous == nil && store.loadingOlderTurns,
                        error: previous == nil ? store.olderTurnsError : nil,
                        disabled: store.connection != .online
                    ) {
                        Task { await store.loadOlderTurns() }
                    }
                    LazyVStack(alignment: .leading, spacing: 16) {
                        ForEach(Array(turns.dropLast().enumerated()), id: \.element.id) { index, turn in
                            MobileTurnCardView(turn: turn, cwd: detail.thread.cwd, provider: detail.thread.provider, rewind: rewind, onFileLink: onFileLink)
                                .promptOrigin(index)
                        }
                    }

                    VStack(alignment: .leading, spacing: 16) {
                        if let lastTurn = turns.last {
                            MobileTurnCardView(turn: lastTurn, cwd: detail.thread.cwd, provider: detail.thread.provider, rewind: rewind, onFileLink: onFileLink)
                                .promptOrigin(turns.count - 1)
                                .id(lastTurn.id)
                        }
                        if let runningBanner {
                            MobileRunningStatusBanner(
                                model: runningBanner,
                                turnID: latestTurnID ?? detail.thread.id,
                                cwd: detail.thread.cwd,
                                updatedAt: detail.thread.updatedAt,
                                isExpanded: Binding(
                                    get: { bannerState.isExpanded(turnID: latestTurnID) },
                                    set: { _ in bannerState.toggle(turnID: latestTurnID) }
                                )
                            )
                        }
                        Color.clear.frame(height: 92).id(bottomID)
                    }
                    .onGeometryChange(for: ConversationScrollMetrics?.self) { geometry in
                        guard let bounds = geometry.bounds(of: .scrollView) else { return nil }
                        let frame = geometry.frame(in: .scrollView)
                        let contentY = geometry.frame(in: .named(contentSpace)).minY
                        return ConversationScrollMetrics(
                            distanceFromBottom: Int((frame.maxY - bounds.height).rounded()),
                            scrollOffset: Int((contentY - frame.minY).rounded()),
                            tailHeight: Int(geometry.size.height.rounded()),
                            latestTurnID: latestTurnID
                        )
                    } action: { metrics in
                        guard let metrics, scrollTracker.update(metrics) else { return }
                        scheduleScrollToBottom(proxy: proxy, onlyIfFollowing: true)
                    }
                }
                .padding([.horizontal, .top])
                .frame(maxWidth: .infinity, alignment: .leading)
                .coordinateSpace(name: contentSpace)
                .environment(\.messageThreadLinks, MessageThreadLinks(store.ownerRef == nil ? store.threads : []) { id in
                    Task { await store.select(id) }
                })
            }
            .conversationScrollAnchor()
            .id(jumpToEnd)
            .onAppear {
                guard scrollTracker.lastMetrics == nil else { return }
                scrollTracker.reset()
                scheduleScrollToBottom(proxy: proxy, onlyIfFollowing: false)
            }
            .onDisappear { scrollTask?.cancel(); scrollTask = nil }
            .onChange(of: detail.thread.id) {
                bannerState.reset()
                scrollTracker.reset()
                scheduleScrollToBottom(proxy: proxy, onlyIfFollowing: false)
            }
            .onChange(of: latestTurnID) { _, newTurnID in
                bannerState.syncLatestTurnID(newTurnID)
                if scrollTracker.isNearBottom { scheduleScrollToBottom(proxy: proxy, onlyIfFollowing: true) }
            }
            .overlayPreferenceValue(PromptOrigins.self) { origins in
                if !turns.isEmpty {
                    promptControls(turns: turns, origins: origins, proxy: proxy)
                }
            }
        }
        .id(detail.thread.id)
    }

    private func promptControls(turns: [MobileTurn], origins: [Int: CGFloat], proxy: ScrollViewProxy) -> some View {
        let up = mobilePromptTarget(in: turns, origins: origins, forward: false)
        let down = mobilePromptTarget(in: turns, origins: origins, forward: true)
        let canLoad = previous == nil && store.hasMoreOlderTurns && !store.loadingOlderTurns && store.connection == .online
        let latestTitle = store.language == .japanese ? "最新へ移動" : "Jump to Latest"
        func latest() {
            scrollTracker.jumpToLatest()
            if down != nil {
                // Start at the bottom again instead of jumping across unmeasured replies.
                jumpToEnd.toggle()
            } else {
                proxy.scrollTo(bottomID, anchor: .bottom)
            }
        }

        return VStack(spacing: 8) {
            if scrollTracker.showsJumpToLatest, down != nil {
                Button(latestTitle, systemImage: "chevron.down.2", action: latest)
                    .accessibilityIdentifier("jump-to-latest")
            }
            Button(UIString.previousPrompt.text(store.language), systemImage: "arrow.up") {
                if let up {
                    proxy.scrollTo(up, anchor: .top)
                } else if canLoad, let first = turns.first {
                    Task {
                        await store.loadOlderTurns()
                        guard store.selectedID == detail.thread.id else { return }
                        let loaded = store.displayedTurns
                        guard let index = loaded.firstIndex(where: { $0.id == first.id }),
                              let target = mobilePromptTarget(in: loaded, origins: [index: 0], forward: false) else { return }
                        proxy.scrollTo(target, anchor: .top)
                    }
                }
            }
            .disabled(up == nil && !canLoad)
            Button(down == nil ? latestTitle : UIString.nextPrompt.text(store.language), systemImage: "arrow.down") {
                if let down {
                    proxy.scrollTo(down, anchor: .top)
                } else {
                    latest()
                }
            }
            .disabled(scrollTracker.isNearBottom)
        }
        .labelStyle(.iconOnly)
        .buttonStyle(.bordered)
        .buttonBorderShape(.circle)
        .controlSize(.large)
        .padding(12)
        .frame(maxWidth: .infinity, maxHeight: .infinity, alignment: .bottomTrailing)
    }

    private func scheduleScrollToBottom(proxy: ScrollViewProxy, onlyIfFollowing: Bool) {
        guard scrollTask == nil else { return }
        scrollTask = Task { @MainActor in
            await Task.yield()
            scrollTask = nil
            if onlyIfFollowing && !scrollTracker.isNearBottom { return }
            proxy.scrollTo(bottomID, anchor: .bottom)
        }
    }
}

private struct MobileTurnCardView: View {
    @Environment(\.messageThreadLinks) private var threadLinks
    @EnvironmentObject private var store: AppStore
    @State private var confirming: AppStore.OwnerPrompt?
    let turn: MobileTurn
    let cwd: String
    let provider: ProviderKind
    let rewind: AppStore.OwnerPrompt?
    let onFileLink: (FileLinkTarget) -> Void
    @State private var isThoughtExpanded = false
    @State private var isToolsExpanded = false

    var body: some View {
        let organized = organizeTurnEvents(turn.events, provider: provider)
        let errorEvents = organized.activity.filter { $0.type == "error" }
        let modelDecisions = organized.activity.compactMap(MobileModelDecisionAudit.init)
        let toolEvents = organized.activity.filter { !isModelDecisionAudit($0) && $0.type != "error" && $0.type != "permission" }
        let responseSegments = organized.segments
            .map { $0.messages.compactMap(\.text).joined() }
            .filter { !$0.isEmpty }

        VStack(alignment: .leading, spacing: 10) {
            VStack(alignment: .leading, spacing: 4) {
                if !turn.prompt.isEmpty {
                    Text(threadLinks.prompt(turn.prompt))
                        .environment(\.openURL, OpenURLAction { threadLinks.open($0) ? .handled : .discarded })
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                TurnAttachmentsSummaryView(attachments: turn.attachments)
                HStack {
                    if let rewind {
                        Button(UIString.rewindToHere.text(store.language), systemImage: "arrow.uturn.backward") {
                            confirming = rewind
                        }
                        .font(.caption)
                        .disabled(store.busy || store.connection != .online)
                        .confirmationDialog(UIString.rewindToHere.text(store.language),
                                            isPresented: Binding(get: { confirming != nil }, set: { if !$0 { confirming = nil } }),
                                            presenting: confirming) { expected in
                            Button(UIString.rewindToHere.text(store.language)) {
                                Task { await store.changeRewind(expected, target: turn.id) }
                            }
                        } message: { _ in
                            Text("Sending a replacement will remove this turn and later turns from the session. Files will not be restored.")
                        }
                    }
                    Spacer()
                    if let sentAt = parseISO8601Date(turn.sentAt) {
                        Text(UILanguage.stored().timestamp(sentAt, date: .omitted, time: .shortened))
                            .font(.caption2).foregroundStyle(.secondary)
                    }
                }
            }
            .padding(10)
            .background(Color.accentColor.opacity(0.10), in: RoundedRectangle(cornerRadius: 10))

            if let thought = organized.thought, !thought.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {
                DisclosureGroup(isExpanded: $isThoughtExpanded) {
                    Text(verbatim: thought)
                        .font(.callout).foregroundStyle(.secondary).textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading).padding(.top, 6)
                } label: {
                    HStack(spacing: 6) {
                        Text("Thoughts").font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                        if !isThoughtExpanded, let summary = extractLatestThoughtSummary(thought, maxLength: 60) {
                            Text("· \(summary)").font(.caption).foregroundStyle(.tertiary).lineLimit(1)
                        }
                    }
                }
                .padding(10)
                .background(Color.secondary.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
            }

            if !modelDecisions.isEmpty {
                ModelDecisionsSection(decisions: modelDecisions)
            }

            if !toolEvents.isEmpty || organized.usage != nil {
                let parts = [toolEvents.isEmpty ? nil : "\(toolEvents.count) events", organized.usage?.displayText].compactMap { $0 }
                DisclosureGroup(isExpanded: $isToolsExpanded) {
                    VStack(alignment: .leading, spacing: 6) {
                        ForEach(Array(toolEvents.enumerated()), id: \.offset) { index, event in
                            MobileToolEventRow(event: event, cwd: cwd)
                                .id(stableToolRowKey(turnID: turn.id, index: index, event: event))
                            if index + 1 < toolEvents.count { Divider() }
                        }
                    }
                    .padding(.top, 6)
                } label: {
                    Text(parts.isEmpty ? "Tools" : "Tools · \(parts.joined(separator: " · "))")
                        .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                }
                .padding(10)
                .background(Color.secondary.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
            }

            ForEach(Array(responseSegments.enumerated()), id: \.offset) { _, segmentText in
                MobileMarkdownView(content: segmentText, cwd: cwd, onFileLink: onFileLink)
            }

            ForEach(Array(errorEvents.enumerated()), id: \.offset) { _, event in
                if let message = event.message ?? event.text, !message.isEmpty {
                    Text(message).font(.footnote).foregroundStyle(.red).textSelection(.enabled)
                }
            }
            if errorEvents.isEmpty {
                TurnErrorView(turn: turn)
            }
            if turn.truncated == true {
                Text("Some content in this turn has been omitted.").font(.footnote).foregroundStyle(.secondary)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
    }
}

/// Distinct audit section for model decisions: decided records only, no
/// pending cards and no answer affordances.
private struct ModelDecisionsSection: View {
    let decisions: [MobileModelDecisionAudit]
    @State private var isExpanded = false

    var body: some View {
        DisclosureGroup(isExpanded: $isExpanded) {
            VStack(alignment: .leading, spacing: 6) {
                ForEach(Array(decisions.enumerated()), id: \.offset) { _, decision in
                    MobileModelDecisionRow(decision: decision)
                    Divider()
                }
            }
            .padding(.top, 6)
        } label: {
            HStack(spacing: 6) {
                Image(systemName: "sparkles").font(.caption).foregroundStyle(.purple)
                Text(verbatim: ModelAuditText.sectionTitle(ModelAuditText.language()))
                    .font(.caption.weight(.semibold)).foregroundStyle(.secondary)
                Text("\(decisions.count)").font(.caption2).foregroundStyle(.tertiary).monospacedDigit()
            }
        }
        .padding(10)
        .background(Color.purple.opacity(0.08), in: RoundedRectangle(cornerRadius: 10))
        .accessibilityIdentifier("model-decisions-section")
    }
}

private struct MobileModelDecisionRow: View {
    let decision: MobileModelDecisionAudit

    var body: some View {
        let language = ModelAuditText.language()
        VStack(alignment: .leading, spacing: 3) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Image(systemName: "sparkles").font(.caption2).foregroundStyle(.purple)
                Text(verbatim: decision.command ?? ModelAuditText.decision(language))
                    .font(decision.command == nil ? .caption : .caption.monospaced())
                    .lineLimit(2).truncationMode(.middle)
                    .frame(maxWidth: .infinity, alignment: .leading)
                // All outcomes stay neutral: a terminal result may be a
                // failure, so no success styling is applied to audits.
                Image(systemName: decision.statusIconName)
                    .font(.caption2)
                    .foregroundStyle(Color.secondary)
            }
            Text(verbatim: auditMeta(language))
                .font(.caption2).foregroundStyle(.secondary)
                .lineLimit(2)
        }
    }

    private func auditMeta(_ language: UILanguage) -> String {
        var parts: [String] = []
        if let model = decision.model { parts.append("\(ModelAuditText.model(language)): \(model)") }
        if decision.reasonCode == "allowed" { parts.append(ModelAuditText.allowed(language)) }
        if let latency = decision.latencyMS { parts.append(ModelAuditText.latency(language, latency)) }
        let outcome = ModelAuditText.outcome(language, decision.outcome)
        if !outcome.isEmpty { parts.append(outcome) }
        if let timestamp = decision.timestamp {
            parts.append(UILanguage.stored().timestamp(timestamp, date: .omitted, time: .shortened))
        }
        return parts.joined(separator: " · ")
    }
}

private struct MobileToolEventRow: View {
    let event: AgentEventItem
    let cwd: String
    @State private var isExpanded = false

    var body: some View {
        let presentation = summarizeToolEvent(event, cwd: cwd)
        let extraCommand = presentation.commandText.flatMap { $0 == presentation.title ? nil : $0 }
        let detailText = event.text ?? event.message
        let details = [
            extraCommand.map { ($0, true) },
            (detailText?.isEmpty == false ? detailText : nil).map { ($0, false) },
            presentation.outputText.map { ($0, true) }
        ].compactMap { $0 }

        if details.isEmpty {
            rowHeader(presentation)
        } else {
            DisclosureGroup(isExpanded: $isExpanded) {
                VStack(alignment: .leading, spacing: 4) {
                    ForEach(Array(details.enumerated()), id: \.offset) { _, item in
                        Text(verbatim: item.0)
                            .font(item.1 ? .caption2.monospaced() : .caption2)
                            .foregroundStyle(.secondary)
                            .textSelection(.enabled)
                    }
                }
                .frame(maxWidth: .infinity, alignment: .leading)
                .padding(.top, 4)
            } label: {
                rowHeader(presentation)
            }
        }
    }

    private func rowHeader(_ presentation: ToolPresentation) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 8) {
            Image(systemName: presentation.iconName).font(.caption).foregroundStyle(.secondary)
            Text(presentation.title)
                .font(presentation.category == .command ? .caption.monospaced() : .caption)
                .lineLimit(isExpanded ? nil : 2).truncationMode(.middle)
                .frame(maxWidth: .infinity, alignment: .leading)
            if let subtitle = presentation.subtitle {
                Text(subtitle).font(.caption2).foregroundStyle(.secondary)
            }
            switch presentation.status {
            case .running: ProgressView().controlSize(.mini)
            case .pending: Image(systemName: "clock").font(.caption2).foregroundStyle(.secondary)
            case .completed: Image(systemName: "checkmark.circle.fill").font(.caption2).foregroundStyle(.green)
            case .failed: Image(systemName: "exclamationmark.circle.fill").font(.caption2).foregroundStyle(.red)
            }
        }
    }
}

private struct MobileRunningStatusBanner: View {
    let model: MobileRunningBannerModel
    let turnID: String
    let cwd: String
    let updatedAt: String
    @Binding var isExpanded: Bool
    @State private var historyEnd: Int?
    private let pageSize = 8

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            Button { isExpanded.toggle() } label: {
                VStack(alignment: .leading, spacing: 6) {
                    HStack(alignment: .firstTextBaseline, spacing: 8) {
                        if model.isWaitingReview {
                            Image(systemName: "eye.circle.fill").foregroundStyle(.orange).accessibilityHidden(true)
                        } else {
                            ProgressView().controlSize(.small).accessibilityHidden(true)
                        }
                        Text(model.title)
                            .font(model.isMonospacedTitle ? .callout.weight(.semibold).monospaced() : .callout.weight(.semibold))
                            .lineLimit(2).truncationMode(.middle)
                            .frame(maxWidth: .infinity, alignment: .leading)
                        if let startedAt = model.startedAt {
                            TimelineView(.periodic(from: .now, by: 1)) { context in
                                Text(formatElapsedDuration(context.date.timeIntervalSince(startedAt)))
                                    .font(.caption.weight(model.isWaitingReview ? .regular : .medium))
                                    .monospacedDigit()
                                    .foregroundStyle(model.isWaitingReview ? Color.secondary : .blue)
                            }
                            .fixedSize()
                        }
                        Image(systemName: isExpanded ? "chevron.up" : "chevron.down")
                            .font(.caption.weight(.medium)).foregroundStyle(.secondary).accessibilityHidden(true)
                    }
                    if let thoughtSummary = model.thoughtSummary {
                        Text(thoughtSummary).font(.caption).foregroundStyle(.secondary).lineLimit(2).padding(.leading, 24)
                    }
                }
                .padding(12)
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            .accessibilityValue(isExpanded ? "Expanded" : "Collapsed")

            if isExpanded {
                VStack(alignment: .leading, spacing: 8) {
                    Divider()
                    historyContent
                }
                .padding([.horizontal, .bottom], 12)
            }
        }
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(model.isWaitingReview ? Color.orange.opacity(0.12) : Color.blue.opacity(0.10), in: RoundedRectangle(cornerRadius: 10))
        .overlay {
            RoundedRectangle(cornerRadius: 10)
                .strokeBorder(model.isWaitingReview ? Color.clear : Color.blue.opacity(0.32), lineWidth: 1)
                .allowsHitTesting(false)
        }
    }

    @ViewBuilder
    private var historyContent: some View {
        let events = model.historyEvents
        let end = min(historyEnd ?? events.count, events.count)
        let start = max(0, end - pageSize)

        if let parsed = parseISO8601Date(updatedAt) {
            Text("Updated \(UILanguage.stored().timestamp(parsed, date: .omitted, time: .standard))").font(.caption2).foregroundStyle(.secondary)
        }
        if events.isEmpty {
            Text("Waiting for the first message in this turn.").font(.caption).foregroundStyle(.secondary)
        } else {
            ForEach(start..<end, id: \.self) { index in
                let event = events[index]
                if let text = event.text, event.type == "text" || event.type == "thought" {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(event.type == "thought" ? "Thoughts" : "Reply").font(.caption2.weight(.semibold)).foregroundStyle(.secondary)
                        if event.type == "thought" {
                            Text(verbatim: text).font(.caption).foregroundStyle(.secondary).textSelection(.enabled)
                        } else {
                            Text(.init(text)).font(.caption).textSelection(.enabled)
                        }
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                } else if event.type == "error", let msg = event.message ?? event.text {
                    Text(msg).font(.caption).foregroundStyle(.red)
                } else if let audit = MobileModelDecisionAudit(event: event) {
                    MobileModelDecisionRow(decision: audit)
                        .id(stableToolRowKey(turnID: "\(turnID):running", index: index, event: event))
                } else {
                    MobileToolEventRow(event: event, cwd: cwd)
                        .id(stableToolRowKey(turnID: "\(turnID):running", index: index, event: event))
                }
                if index + 1 < end { Divider() }
            }
            if events.count > pageSize {
                HStack {
                    Button("Older") { historyEnd = start }.disabled(start == 0)
                    Spacer()
                    Text("\(start + 1)–\(end) / \(events.count)").monospacedDigit().foregroundStyle(.secondary)
                    Spacer()
                    Button("Newer") { historyEnd = end + pageSize < events.count ? end + pageSize : nil }.disabled(end == events.count)
                }
                .font(.caption)
            }
        }
    }
}
