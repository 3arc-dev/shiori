import SwiftUI
import WebKit

public struct MermaidPreview<Source: View>: View {
    let code: String
    let source: Source
    @State private var preview: Image?
    @State private var expanded = false

    public init(_ code: String, @ViewBuilder source: () -> Source) {
        self.code = code
        self.source = source()
    }

    public var body: some View {
        VStack(alignment: .leading) {
            if let preview {
                preview.resizable().scaledToFit()
                    .frame(maxWidth: .infinity, maxHeight: 800)
                    .background(.white)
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
