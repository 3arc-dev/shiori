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

struct ConversationScrollMetrics: Equatable, Sendable {
    static let nearBottomThreshold = 48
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

struct ThreadConversationView: View {
    let detail: MobileThreadDetails
    let onFileLink: (FileLinkTarget) -> Void
    @EnvironmentObject private var store: AppStore
    @State private var bannerState = RunningBannerState()
    @State private var scrollTracker = ConversationScrollTracker()
    @State private var scrollTask: Task<Void, Never>?

    private let bottomID = "mobile-conversation-bottom"
    private let contentSpace = "mobile-conversation-content"

    var body: some View {
        let turns = store.displayedTurns
        let latestTurnID = detail.turns.last?.id
        let runningBanner = makeRunningBannerModel(for: detail)

        ScrollViewReader { proxy in
            ScrollView {
                VStack(alignment: .leading, spacing: 16) {
                    VStack(alignment: .leading, spacing: 4) {
                        Text(detail.thread.status.label).font(.caption).foregroundStyle(.secondary)
                        if detail.thread.executionOwner == "cli" && detail.thread.status.isActive {
                            Text("Stop this run on the computer running the CLI.").font(.footnote)
                        }
                        if detail.truncated == true {
                            Text("Some content has been omitted.").font(.footnote).foregroundStyle(.secondary)
                        }
                        ThreadStatusBannerView(thread: detail.thread, latestTurn: detail.turns.last)
                        ThreadExecutionInfo(thread: detail.thread)
                        RelatedThreadsSection(thread: detail.thread)
                    }

                    OlderTurnsLoadView(hasMore: store.hasMoreOlderTurns, isLoading: store.loadingOlderTurns,
                                       error: store.olderTurnsError, disabled: store.connection != .online) {
                        Task { await store.loadOlderTurns() }
                    }
                    LazyVStack(alignment: .leading, spacing: 16) {
                        ForEach(turns.dropLast()) { turn in
                            MobileTurnCardView(turn: turn, cwd: detail.thread.cwd, provider: detail.thread.provider, onFileLink: onFileLink)
                        }
                    }

                    VStack(alignment: .leading, spacing: 16) {
                        if let lastTurn = turns.last {
                            MobileTurnCardView(turn: lastTurn, cwd: detail.thread.cwd, provider: detail.thread.provider, onFileLink: onFileLink)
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
                        Color.clear.frame(height: 1).id(bottomID)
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
                .padding()
                .frame(maxWidth: .infinity, alignment: .leading)
                .coordinateSpace(name: contentSpace)
            }
            .onAppear {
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
            .overlay(alignment: .bottomTrailing) {
                if scrollTracker.showsJumpToLatest {
                    Button {
                        scrollTracker.jumpToLatest()
                        withAnimation(.easeOut(duration: 0.2)) { proxy.scrollTo(bottomID, anchor: .bottom) }
                    } label: {
                        Label("Jump to Latest", systemImage: "arrow.down").font(.caption.weight(.semibold))
                    }
                    .buttonStyle(.borderedProminent)
                    .buttonBorderShape(.capsule)
                    .shadow(radius: 3)
                    .padding(12)
                    .accessibilityIdentifier("jump-to-latest")
                }
            }
        }
        .id(detail.thread.id)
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
    let turn: MobileTurn
    let cwd: String
    let provider: ProviderKind
    let onFileLink: (FileLinkTarget) -> Void
    @State private var isThoughtExpanded = false
    @State private var isToolsExpanded = false

    var body: some View {
        let organized = organizeTurnEvents(turn.events, provider: provider)
        let errorEvents = organized.activity.filter { $0.type == "error" }
        let toolEvents = organized.activity.filter { $0.type != "error" && $0.type != "permission" }
        let responseSegments = organized.segments
            .map { $0.messages.compactMap(\.text).joined() }
            .filter { !$0.isEmpty }

        VStack(alignment: .leading, spacing: 10) {
            VStack(alignment: .leading, spacing: 4) {
                if !turn.prompt.isEmpty {
                    Text(verbatim: turn.prompt)
                        .textSelection(.enabled)
                        .frame(maxWidth: .infinity, alignment: .leading)
                }
                TurnAttachmentsSummaryView(attachments: turn.attachments)
                if let sentAt = parseISO8601Date(turn.sentAt) {
                    Text(sentAt.formatted(date: .omitted, time: .shortened))
                        .font(.caption2).foregroundStyle(.secondary)
                        .frame(maxWidth: .infinity, alignment: .trailing)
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
            Text("Updated \(parsed.formatted(date: .omitted, time: .standard))").font(.caption2).foregroundStyle(.secondary)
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
