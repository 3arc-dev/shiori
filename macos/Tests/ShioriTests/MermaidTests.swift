import SwiftUI
import XCTest
@testable import ShioriShared

final class MermaidTests: XCTestCase {
    @MainActor func testFlowchart() async throws {
        let image = try await MermaidPreview<EmptyView>.render("""
        flowchart TD
            A[開始] --> B{確認？}
            B -->|Yes| C[完了]
            B -->|No| D[再試行]
        """)
        let rendered = ImageRenderer(content: try XCTUnwrap(image))
        let bitmap = try XCTUnwrap(rendered.cgImage)
        let pixels = NSBitmapImageRep(cgImage: bitmap)
        let hasInk = stride(from: 0, to: bitmap.height, by: 2).contains { y in
            stride(from: 0, to: bitmap.width, by: 2).contains { x in
                guard let color = pixels.colorAt(x: x, y: y)?.usingColorSpace(.deviceRGB) else { return false }
                return color.alphaComponent > 0.5 && color.redComponent < 0.6
            }
        }
        XCTAssertTrue(hasInk)
    }
}
