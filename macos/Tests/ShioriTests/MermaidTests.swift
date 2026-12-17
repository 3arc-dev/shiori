import SwiftUI
import XCTest
@testable import ShioriShared

final class MermaidTests: XCTestCase {
    @MainActor func testDiagramOpensInMovableWindow() async throws {
        weak var opened: NSWindow?
        autoreleasepool {
            opened = DiagramWindow.open(image: Image(systemName: "square"))
        }
        await Task.yield()
        let window = try XCTUnwrap(opened)
        defer { window.close() }
        XCTAssertTrue(window.isVisible)
        XCTAssertTrue(window.isMovable)
        XCTAssertTrue(window.styleMask.contains([.titled, .resizable, .closable]))
        let original = window.frame
        window.setFrame(original.insetBy(dx: 24, dy: 24), display: true)
        XCTAssertNotEqual(window.frame.origin, original.origin)
        XCTAssertLessThan(window.frame.width, original.width)
        XCTAssertNil(window.sheetParent)
        XCTAssertFalse(NSApp.modalWindow === window)
    }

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
