import CoreGraphics
import Foundation
import ImageIO
import UniformTypeIdentifiers

public enum ImageAttachmentLimits {
    public static let maxCount = 4
    public static let maxBytes = 160 * 1024
    public static let maxPixelSize = 2048
    public static let maxDraftJSONBytes = (1 << 20) - 8192
}

public enum ImageAttachmentError: LocalizedError, Equatable, Sendable {
    case invalid
    case tooMany
    case payloadTooLarge

    public var errorDescription: String? {
        switch self {
        case .invalid: UIString.sharedImageInvalid.text(UILanguage.stored())
        case .tooMany: UIString.sharedImageTooMany.text(UILanguage.stored())
        case .payloadTooLarge: UIString.sharedImageTooLarge.text(UILanguage.stored())
        }
    }
}

public func attachmentImage(at url: URL) throws -> Data {
    try encodeAttachmentImage(CGImageSourceCreateWithURL(url as CFURL, nil))
}

public func attachmentImage(from data: Data) throws -> Data {
    try encodeAttachmentImage(CGImageSourceCreateWithData(data as CFData, nil))
}

public func validateDraftAttachmentAddition(
    prompt: String,
    provider: ProviderKind,
    model: String?,
    existingImageCount: Int = 0,
    currentAttachments: [PromptAttachment],
    additions: [PromptAttachment]
) throws -> [PromptAttachment] {
    let combined = currentAttachments + additions
    let newImageCount = combined.filter { $0.image != nil }.count
    guard existingImageCount + newImageCount <= ImageAttachmentLimits.maxCount else {
        throw ImageAttachmentError.tooMany
    }
    let encoder = JSONEncoder()
    encoder.outputFormatting = .withoutEscapingSlashes
    guard let data = try? encoder.encode(
        DraftPayload(prompt: prompt, provider: provider, model: model, attachments: combined)
    ), data.count < ImageAttachmentLimits.maxDraftJSONBytes else {
        throw ImageAttachmentError.payloadTooLarge
    }
    return combined
}

private func encodeAttachmentImage(_ source: CGImageSource?) throws -> Data {
    guard let source else { throw ImageAttachmentError.invalid }
    let attempts: [(maxPixelSize: Int, quality: Double)] = [
        (2048, 0.76),
        (1536, 0.76),
        (1024, 0.76),
        (768, 0.76),
        (768, 0.55),
        (512, 0.55),
    ]
    let white = CGColor(colorSpace: CGColorSpaceCreateDeviceGray(), components: [1, 1])
    for attempt in attempts {
        let options: [CFString: Any] = [
            kCGImageSourceCreateThumbnailFromImageAlways: true,
            kCGImageSourceCreateThumbnailWithTransform: true,
            kCGImageSourceThumbnailMaxPixelSize: attempt.maxPixelSize,
        ]
        guard let image = CGImageSourceCreateThumbnailAtIndex(source, 0, options as CFDictionary) else {
            throw ImageAttachmentError.invalid
        }
        guard image.width >= 1, image.height >= 1,
              image.width <= ImageAttachmentLimits.maxPixelSize,
              image.height <= ImageAttachmentLimits.maxPixelSize else {
            continue
        }
        let data = NSMutableData()
        guard let destination = CGImageDestinationCreateWithData(data, UTType.jpeg.identifier as CFString, 1, nil) else {
            throw ImageAttachmentError.invalid
        }
        var destinationOptions: [CFString: Any] = [
            kCGImageDestinationLossyCompressionQuality: attempt.quality,
        ]
        if let white {
            destinationOptions[kCGImageDestinationBackgroundColor] = white
        }
        CGImageDestinationAddImage(destination, image, destinationOptions as CFDictionary)
        if CGImageDestinationFinalize(destination), data.length <= ImageAttachmentLimits.maxBytes {
            return data as Data
        }
    }
    throw ImageAttachmentError.invalid
}
