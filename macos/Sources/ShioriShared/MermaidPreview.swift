import SwiftUI
import WebKit

public struct MermaidPreview<Source: View>: View {
    let code: String
    let source: Source
    @State private var preview: Image?
    @State private var expanded = false
    #if os(iOS)
    @State private var showingDiagram = false
    #endif

    public init(_ code: String, @ViewBuilder source: () -> Source) {
        self.code = code
        self.source = source()
    }

    public var body: some View {
        VStack(alignment: .leading) {
            if let preview {
                Button {
                    #if os(macOS)
                    DiagramWindow.open(image: preview)
                    #else
                    showingDiagram = true
                    #endif
                } label: {
                    preview.resizable().scaledToFit()
                        .frame(maxWidth: .infinity, maxHeight: 800)
                        .background(.white)
                        .overlay(alignment: .topTrailing) {
                            Image(systemName: "plus.magnifyingglass")
                                .padding(6)
                                .background(.regularMaterial, in: Circle())
                                .padding(6)
                        }
                }
                .buttonStyle(.plain)
                .accessibilityLabel("Enlarge Mermaid diagram")
                #if os(iOS)
                .sheet(isPresented: $showingDiagram) {
                    DiagramViewer(image: preview)
                }
                #endif
                DisclosureGroup("Mermaid source", isExpanded: $expanded) { source }
            } else {
                source
            }
        }
        .task(id: code) {
            preview = nil
            let result = try? await Self.render(code)
            if !Task.isCancelled { preview = result }
        }
    }

    @MainActor static func render(_ code: String) async throws -> Image? {
        let configuration = WKWebViewConfiguration()
        configuration.websiteDataStore = .nonPersistent()
        let web = WKWebView(frame: CGRect(x: 0, y: 0, width: 1000, height: 800), configuration: configuration)
        // The packaged app keeps SwiftPM bundles under Contents/Resources.
        let bundle = Bundle.main.url(forResource: "Shiori_ShioriShared", withExtension: "bundle")
            .flatMap(Bundle.init(url:)) ?? Bundle.module
        guard let url = bundle.url(forResource: "mermaid.min", withExtension: "js", subdirectory: "Mermaid")
        else { return nil }
        let script = try String(contentsOf: url, encoding: .utf8)
        _ = try await web.evaluateJavaScript("""
            document.head.innerHTML = `<meta http-equiv="Content-Security-Policy" content="default-src 'none'; style-src 'unsafe-inline'; img-src data:">`;
            document.body.style.margin = '0';
            \(script)
            ;void 0
            """)
        try Task.checkCancellation()
        let size = try await web.callAsyncJavaScript("""
            mermaid.initialize({startOnLoad:false, securityLevel:'strict', suppressErrorRendering:true});
            const {svg} = await mermaid.render('diagram', source);
            document.body.innerHTML = svg;
            const diagram = document.querySelector('svg');
            const {width, height} = diagram.viewBox.baseVal;
            const scale = Math.min(1, 1600 / width, 2400 / height);
            diagram.style.maxWidth = 'none';
            diagram.setAttribute('width', Math.ceil(width * scale));
            diagram.setAttribute('height', Math.ceil(height * scale));
            return [Math.ceil(width * scale), Math.ceil(height * scale)];
            """, arguments: ["source": code], in: nil, contentWorld: .page)
        guard let dimensions = size as? [Double], dimensions.count == 2,
              dimensions.allSatisfy({ $0 > 0 && $0 <= 2400 }) else { return nil }
        web.frame.size = CGSize(width: dimensions[0], height: dimensions[1])
        let image = try await web.takeSnapshot(configuration: nil)
        #if os(macOS)
        return Image(nsImage: image)
        #else
        return Image(uiImage: image)
        #endif
    }
}

#if os(macOS)
@MainActor
enum DiagramWindow {
    @discardableResult
    static func open(image: Image) -> NSWindow {
        let window = NSWindow(contentViewController: NSHostingController(rootView: DiagramViewer(image: image)))
        window.title = "Mermaid Diagram"
        window.isReleasedWhenClosed = false
        window.setContentSize(NSSize(width: 960, height: 720))
        window.center()
        window.makeKeyAndOrderFront(nil)
        return window
    }
}
#endif

private struct DiagramViewer: View {
    let image: Image
    #if os(iOS)
    @Environment(\.dismiss) private var dismiss
    #endif
    @State private var zoom: CGFloat = 1.5

    var body: some View {
        VStack(spacing: 0) {
            HStack {
                Button("Zoom out", systemImage: "minus.magnifyingglass") { zoom = max(0.5, zoom - 0.5) }
                    .disabled(zoom <= 0.5)
                Button("Fit width") { zoom = 1 }
                Button("Zoom in", systemImage: "plus.magnifyingglass") { zoom = min(4, zoom + 0.5) }
                    .disabled(zoom >= 4)
                Spacer()
                #if os(iOS)
                Button("Done") { dismiss() }
                    .keyboardShortcut(.cancelAction)
                #endif
            }
            .labelStyle(.iconOnly)
            .padding()
            GeometryReader { area in
                ScrollView([.horizontal, .vertical]) {
                    image.resizable().scaledToFit()
                        .frame(width: area.size.width * zoom)
                        .frame(minWidth: area.size.width, minHeight: area.size.height)
                }
                .background(.white)
            }
        }
        #if os(macOS)
        .frame(minWidth: 480, idealWidth: 960, minHeight: 360, idealHeight: 720)
        #endif
    }
}
