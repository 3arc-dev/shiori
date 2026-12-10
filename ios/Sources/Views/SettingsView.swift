import SwiftUI
@preconcurrency import AVFoundation

struct SettingsView: View {
    private struct PendingPairing {
        let uri: String
        let host: String
    }

    @EnvironmentObject private var store: AppStore
    @Environment(\.dismiss) private var dismiss
    @State private var uri = ""
    @State private var scanning = false
    @State private var pendingPairing: PendingPairing?
    @State private var confirmUnpair = false
    @State private var connectionMessage: String?
    var body: some View {
        NavigationStack {
            Form {
                Section("Connection") {
                    LabeledContent("Status", value: store.connection.rawValue)
                    Text(store.connection.guidance)
                        .font(.footnote)
                        .foregroundStyle(.secondary)
                    if let device = store.device { LabeledContent("Host", value: device.origin.absoluteString) }
                    if let version = store.status?.version { LabeledContent("Host Version", value: version) }
                    if store.device != nil && (store.connection == .offline || store.connection == .connecting) {
                        Button("Reconnect") {
                            Task {
                                connectionMessage = nil
                                let ok = await store.refresh()
                                if ok { connectionMessage = "Reconnected to your Mac." }
                            }
                        }
                        .disabled(store.busy)
                    }
                    if store.device != nil {
                        Button("Unpair", role: .destructive) { confirmUnpair = true }
                    }
                }
                if store.device == nil {
                    Section("Pair") {
                        Button("Scan QR Code") {
                            connectionMessage = nil
                            scanning = true
                        }
                        .disabled(store.busy)
                        TextField("Enter Pairing URI", text: $uri, axis: .vertical)
                            .textInputAutocapitalization(.never).autocorrectionDisabled()
                        Button("Pair Using URI") {
                            Task {
                                connectionMessage = nil
                                connectionMessage = await store.pair(uri: uri)
                                if store.device != nil { uri = "" }
                            }
                        }
                            .disabled(uri.isEmpty || store.busy)
                    }
                }
                Section("Notifications") {
                    Text("Manage notification subscriptions in the ntfy app.")
                        .font(.footnote)
                }
                if let connectionMessage { Text(connectionMessage).foregroundStyle(.secondary) }
            }
            .navigationTitle("Settings")
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button("Close") { dismiss() }.disabled(store.busy) } }
            .interactiveDismissDisabled(store.busy)
            .sheet(isPresented: $scanning) {
                QRScannerView { value in
                    scanning = false
                    let trimmed = value.trimmingCharacters(in: .whitespacesAndNewlines)
                    do {
                        let offer = try PairingOffer(uri: trimmed)
                        pendingPairing = PendingPairing(uri: trimmed, host: offer.origin.absoluteString)
                        connectionMessage = nil
                    } catch {
                        connectionMessage = "Scan the Shiori pairing QR code from Settings on your Mac."
                    }
                }
            }
            .confirmationDialog(
                "Pair with this Mac?",
                isPresented: Binding(get: { pendingPairing != nil }, set: { if !$0 { pendingPairing = nil } }),
                presenting: pendingPairing
            ) { pending in
                Button("Pair") {
                    pendingPairing = nil
                    Task {
                        connectionMessage = nil
                        connectionMessage = await store.pair(uri: pending.uri)
                        if store.device != nil { uri = "" }
                    }
                }
                Button("Cancel", role: .cancel) {
                    pendingPairing = nil
                }
            } message: { pending in
                Text("Host: \(pending.host)")
            }
            .confirmationDialog("Unpair this device?", isPresented: $confirmUnpair) {
                Button("Unpair", role: .destructive) {
                    Task {
                        connectionMessage = nil
                        connectionMessage = await store.unpair()
                    }
                }
            }
        }
    }
}

struct QRScannerView: View {
    @Environment(\.dismiss) private var dismiss
    @State private var permission = AVCaptureDevice.authorizationStatus(for: .video)
    let onScan: (String) -> Void
    var body: some View {
        NavigationStack {
            Group {
                if permission == .authorized {
                    CameraPreview(onScan: onScan).ignoresSafeArea(edges: .bottom)
                } else {
                    VStack(spacing: 12) {
                        Text("The camera is unavailable. Enter the pairing URI in Settings.")
                        if permission == .notDetermined {
                            Button("Allow Camera Access") { Task { _ = await AVCaptureDevice.requestAccess(for: .video); permission = AVCaptureDevice.authorizationStatus(for: .video) } }
                        }
                    }.padding()
                }
            }
            .navigationTitle("QR Code")
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button("Close") { dismiss() } } }
        }
    }
}

private struct CameraPreview: UIViewControllerRepresentable {
    let onScan: (String) -> Void
    func makeUIViewController(context: Context) -> ScannerController {
        let controller = ScannerController(); controller.onScan = onScan; return controller
    }
    func updateUIViewController(_ controller: ScannerController, context: Context) {}
    static func dismantleUIViewController(_ controller: ScannerController, coordinator: ()) { controller.stop() }
}

private final class ScannerController: UIViewController, @preconcurrency AVCaptureMetadataOutputObjectsDelegate {
    private let session = AVCaptureSession()
    private let queue = DispatchQueue(label: "shiori.camera")
    var onScan: ((String) -> Void)?
    private var scanned = false
    override func viewDidLoad() {
        super.viewDidLoad()
        guard let camera = AVCaptureDevice.default(for: .video), let input = try? AVCaptureDeviceInput(device: camera), session.canAddInput(input) else { return }
        session.addInput(input)
        let output = AVCaptureMetadataOutput()
        guard session.canAddOutput(output) else { return }
        session.addOutput(output); output.setMetadataObjectsDelegate(self, queue: .main); output.metadataObjectTypes = [.qr]
        let preview = AVCaptureVideoPreviewLayer(session: session); preview.videoGravity = .resizeAspectFill; preview.frame = view.bounds
        view.layer.addSublayer(preview)
        queue.async { [session] in session.startRunning() }
    }
    override func viewDidLayoutSubviews() { super.viewDidLayoutSubviews(); view.layer.sublayers?.first?.frame = view.bounds }
    func stop() { queue.async { [session] in session.stopRunning() } }
    func metadataOutput(_ output: AVCaptureMetadataOutput, didOutput objects: [AVMetadataObject], from connection: AVCaptureConnection) {
        guard !scanned, let value = (objects.first as? AVMetadataMachineReadableCodeObject)?.stringValue else { return }
        scanned = true; stop(); onScan?(value)
    }
}
