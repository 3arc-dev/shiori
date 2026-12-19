import PhotosUI
import ShioriShared
import SwiftUI
import UIKit
import UniformTypeIdentifiers

struct DraftAttachmentEditorState: Equatable, Sendable {
    var newAttachments: [PromptAttachment] = []
    var preserveExisting = true
    var attachmentError: String?
    var isProcessing = false
    private(set) var epoch = 0

    func existingImageCount(in existing: [MobileAttachment]) -> Int {
        preserveExisting ? existing.imageCount : 0
    }

    func visibleExistingAttachments(in existing: [MobileAttachment]) -> [MobileAttachment] {
        preserveExisting ? existing : []
    }

    func totalImageCount(existing: [MobileAttachment]) -> Int {
        existingImageCount(in: existing) + newAttachments.filter { $0.image != nil }.count
    }

    func remainingImageSlots(existing: [MobileAttachment]) -> Int {
        max(0, ImageAttachmentLimits.maxCount - totalImageCount(existing: existing))
    }

    func hasAttachments(existing: [MobileAttachment]) -> Bool {
        !newAttachments.isEmpty || (preserveExisting && !existing.isEmpty)
    }

    func canSend(prompt: String, existing: [MobileAttachment]) -> Bool {
        !isProcessing && (!prompt.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty || hasAttachments(existing: existing))
    }

    func canSave(prompt: String, existing: [MobileAttachment], edited: Bool) -> Bool {
        !isProcessing && (canSend(prompt: prompt, existing: existing) || (edited && !existing.isEmpty && !preserveExisting))
    }

    func draftAttachmentsForSave() -> [PromptAttachment]? {
        newAttachments.isEmpty ? nil : newAttachments
    }

    mutating func appendEncodedImages(
        _ encodedImages: [Data],
        prompt: String,
        provider: ProviderKind,
        model: String?,
        existing: [MobileAttachment]
    ) -> Bool {
        guard !encodedImages.isEmpty else { return false }
        let additions = encodedImages.map(PromptAttachment.init(image:))
        do {
            newAttachments = try validateDraftAttachmentAddition(
                prompt: prompt,
                provider: provider,
                model: model,
                existingImageCount: existingImageCount(in: existing),
                currentAttachments: newAttachments,
                additions: additions
            )
            attachmentError = nil
            return true
        } catch {
            attachmentError = error.localizedDescription
            return false
        }
    }

    mutating func addRawImages(
        _ rawImages: [Data],
        prompt: String,
        provider: ProviderKind,
        model: String?,
        existing: [MobileAttachment]
    ) -> Bool {
        guard !rawImages.isEmpty else { return false }
        guard rawImages.count <= remainingImageSlots(existing: existing) else {
            attachmentError = ImageAttachmentError.tooMany.localizedDescription
            return false
        }
        do {
            let encoded = try rawImages.map { try attachmentImage(from: $0) }
            return appendEncodedImages(encoded, prompt: prompt, provider: provider, model: model, existing: existing)
        } catch {
            attachmentError = error.localizedDescription
            return false
        }
    }

    mutating func removeNew(at index: Int) {
        guard newAttachments.indices.contains(index) else { return }
        newAttachments.remove(at: index)
        attachmentError = nil
    }

    mutating func clearExisting() {
        preserveExisting = false
        attachmentError = nil
    }

    mutating func markSaved() {
        newAttachments = []
        preserveExisting = true
        attachmentError = nil
        isProcessing = false
        epoch &+= 1
    }

    mutating func reset() {
        newAttachments = []
        preserveExisting = true
        attachmentError = nil
        isProcessing = false
        epoch &+= 1
    }
}

struct PastedImagePayload: Transferable, Sendable {
    let data: Data

    static var transferRepresentation: some TransferRepresentation {
        DataRepresentation(importedContentType: .png) { PastedImagePayload(data: $0) }
        DataRepresentation(importedContentType: .jpeg) { PastedImagePayload(data: $0) }
        DataRepresentation(importedContentType: .heic) { PastedImagePayload(data: $0) }
        DataRepresentation(importedContentType: .tiff) { PastedImagePayload(data: $0) }
        DataRepresentation(importedContentType: .image) { PastedImagePayload(data: $0) }
    }
}

struct TurnAttachmentsSummaryView: View {
    let attachments: [MobileAttachment]?

    var body: some View {
        if let attachments, let summary = attachments.attachmentSummaryText {
            Label(summary, systemImage: attachments.attachmentSummarySymbol)
                .font(.caption)
                .foregroundStyle(.secondary)
                .padding(.horizontal, 8)
                .padding(.vertical, 4)
                .background(.quaternary, in: Capsule())
        }
    }
}

struct ImageAttachmentComposerView: View {
    @Binding var state: DraftAttachmentEditorState
    let prompt: String
    let provider: ProviderKind
    let model: String?
    let existingAttachments: [MobileAttachment]
    let disabled: Bool
    var onChanged: () -> Void = {}

    @State private var selectedItems: [PhotosPickerItem] = []

    private var loading: Bool { state.isProcessing }

    private var visibleExisting: [MobileAttachment] {
        state.visibleExistingAttachments(in: existingAttachments)
    }

    private var remainingSlots: Int {
        state.remainingImageSlots(existing: existingAttachments)
    }

    private var totalImages: Int {
        state.totalImageCount(existing: existingAttachments)
    }

    var body: some View {
        let language = UILanguage.stored().resolved()
        VStack(alignment: .leading, spacing: 8) {
            if let summary = visibleExisting.attachmentSummaryText {
                HStack(spacing: 8) {
                    Label(language == .japanese ? "添付済み: \(summary)" : "Existing attachment: \(summary)", systemImage: visibleExisting.attachmentSummarySymbol)
                        .font(.caption)
                        .foregroundStyle(.secondary)
                    Spacer()
                    Button(language == .japanese ? "添付済みのファイルを削除" : "Remove Existing Attachment", role: .destructive) {
                        state.clearExisting()
                        onChanged()
                    }
                    .font(.caption)
                    .buttonStyle(.borderless)
                    .disabled(disabled || loading)
                }
            }

            if !state.newAttachments.isEmpty {
                ScrollView(.horizontal, showsIndicators: false) {
                    HStack(spacing: 8) {
                        ForEach(Array(state.newAttachments.enumerated()), id: \.offset) { index, attachment in
                            if let data = attachment.image, let uiImage = UIImage(data: data) {
                                Image(uiImage: uiImage)
                                    .resizable()
                                    .scaledToFill()
                                    .frame(width: 64, height: 64)
                                    .clipShape(RoundedRectangle(cornerRadius: 8))
                                    .padding(.top, 6)
                                    .padding(.trailing, 6)
                                    .overlay(alignment: .topTrailing) {
                                        Button {
                                            state.removeNew(at: index)
                                            onChanged()
                                        } label: {
                                            Image(systemName: "xmark.circle.fill")
                                                .symbolRenderingMode(.palette)
                                                .foregroundStyle(.white, .gray)
                                        }
                                        .buttonStyle(.plain)
                                        .disabled(disabled || loading)
                                        .accessibilityLabel(UIString.removeAttachment.text(language))
                                    }
                            }
                        }
                    }
                }
            }

            HStack(spacing: 10) {
                PhotosPicker(
                    selection: $selectedItems,
                    maxSelectionCount: max(1, remainingSlots),
                    matching: .images,
                    photoLibrary: .shared()
                ) {
                    Label(language == .japanese ? "写真" : "Photos", systemImage: "photo.on.rectangle")
                }
                .buttonStyle(.bordered)
                .controlSize(.small)
                .disabled(disabled || loading || remainingSlots == 0)

                PasteButton(payloadType: PastedImagePayload.self) { payloads in
                    handleRawImages(payloads.map(\.data))
                }
                .buttonBorderShape(.capsule)
                .controlSize(.small)
                .disabled(disabled || loading || remainingSlots == 0)

                if loading {
                    ProgressView().controlSize(.small)
                }

                Spacer()

                if totalImages > 0 {
                    Text("\(totalImages)/\(ImageAttachmentLimits.maxCount)")
                        .font(.caption2)
                        .foregroundStyle(.secondary)
                }
            }

            if let error = state.attachmentError {
                Text(error)
                    .font(.caption)
                    .foregroundStyle(.red)
            }
        }
        .onChange(of: selectedItems) {
            let items = selectedItems
            guard !items.isEmpty else { return }
            selectedItems = []
            loadPickedItems(items)
        }
    }

    private func loadPickedItems(_ items: [PhotosPickerItem]) {
        guard items.count <= remainingSlots else {
            state.attachmentError = ImageAttachmentError.tooMany.localizedDescription
            return
        }
        let epoch = state.epoch
        state.isProcessing = true
        Task {
            defer { if state.epoch == epoch { state.isProcessing = false } }
            var rawImages: [Data] = []
            for item in items {
                guard let data = try? await item.loadTransferable(type: Data.self) else {
                    if state.epoch == epoch {
                        state.attachmentError = ImageAttachmentError.invalid.localizedDescription
                    }
                    return
                }
                rawImages.append(data)
            }
            await encodeAndAppend(rawImages, epoch: epoch)
        }
    }

    private func handleRawImages(_ rawImages: [Data]) {
        guard !rawImages.isEmpty else { return }
        guard rawImages.count <= remainingSlots else {
            state.attachmentError = ImageAttachmentError.tooMany.localizedDescription
            return
        }
        let epoch = state.epoch
        state.isProcessing = true
        Task {
            defer { if state.epoch == epoch { state.isProcessing = false } }
            await encodeAndAppend(rawImages, epoch: epoch)
        }
    }

    private func encodeAndAppend(_ rawImages: [Data], epoch: Int) async {
        do {
            let encoded = try await Task.detached(priority: .userInitiated) {
                try rawImages.map { try attachmentImage(from: $0) }
            }.value
            guard state.epoch == epoch else { return }
            if state.appendEncodedImages(
                encoded,
                prompt: prompt,
                provider: provider,
                model: model,
                existing: existingAttachments
            ) {
                onChanged()
            }
        } catch {
            if state.epoch == epoch {
                state.attachmentError = error.localizedDescription
            }
        }
    }
}
