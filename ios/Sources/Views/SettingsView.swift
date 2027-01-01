import SwiftUI
import ShioriShared
@preconcurrency import AVFoundation

/// Localized labels for the read-only model decision status. English and
/// Japanese only; the display is sanitized and offers no editing.
enum JudgeStatusText {
    static func language(_ stored: UILanguage = .stored()) -> UILanguage { stored.resolved() }

    static func sectionTitle(_ language: UILanguage) -> String {
        language == .japanese ? "モデル判定の状態" : "Model Decisions"
    }
    static func enabled(_ language: UILanguage) -> String {
        language == .japanese ? "有効" : "Enabled"
    }
    static func on(_ language: UILanguage) -> String {
        language == .japanese ? "オン" : "On"
    }
    static func off(_ language: UILanguage) -> String {
        language == .japanese ? "オフ" : "Off"
    }
    static func available(_ language: UILanguage) -> String {
        language == .japanese ? "利用可能" : "Available"
    }
    static func unavailable(_ language: UILanguage) -> String {
        language == .japanese ? "利用できません" : "Unavailable"
    }
    static func loadFailed(_ language: UILanguage) -> String {
        language == .japanese ? "状態を読み込めませんでした。" : "Could not load the status."
    }
}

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
        let language = store.language
        let japanese = language == .japanese
        NavigationStack {
            Form {
                Section {
                    LabeledContent(UIString.status.text(language), value: store.connection.label(language))
                    if let device = store.device {
                        LabeledContent(japanese ? "ホスト" : "Host", value: device.origin.absoluteString)
                        LabeledContent(japanese ? "承認時の権限" : "Scope at approval", value: device.scope)
                    }
                    if let version = store.status?.version { LabeledContent(japanese ? "ホストのバージョン" : "Host Version", value: version) }
                    if store.device != nil && (store.connection == .offline || store.connection == .connecting) {
                        Button(japanese ? "再接続" : "Reconnect") {
                            Task {
                                connectionMessage = nil
                                let ok = await store.refresh()
                                if ok { connectionMessage = japanese ? "コンピュータに再接続しました。" : "Reconnected to your computer." }
                            }
                        }
                        .disabled(store.busy)
                    }
                    if store.device != nil {
                        Button(japanese ? "ペアリングを解除" : "Unpair", role: .destructive) { confirmUnpair = true }.disabled(store.busy || !store.autosavingIDs.isEmpty)
                    }
                } header: {
                    Text(japanese ? "接続" : "Connection")
                } footer: {
                    if !store.waitingForApproval && connectionMessage == nil {
                        Text(store.connection.guidance(language))
                    }
                }
                if store.waitingForApproval {
                    HStack {
                        ProgressView()
                        Text(japanese ? "この画面を開いたまま、パソコンのShioriで接続を許可してください（最大5分）。"
                             : "Keep this screen open and allow the connection in Shiori on your computer (up to 5 minutes).")
                    }
                } else if let connectionMessage {
                    Text(connectionMessage)
                }
                if !store.devices.isEmpty {
                    Section(japanese ? "接続先" : "Paired Computers") {
                        ForEach(store.devices, id: \.machineID) { target in
                            Button {
                                connectionMessage = nil
                                do { try store.connect(to: target) }
                                catch { connectionMessage = error.localizedDescription }
                            } label: {
                                HStack {
                                    VStack(alignment: .leading) {
                                        if let name = target.machineName { Text(name) }
                                        Text(target.origin.absoluteString).font(.subheadline)
                                    }
                                    Spacer()
                                    if target.machineID == store.device?.machineID { Image(systemName: "checkmark") }
                                }
                            }
                            .disabled(store.busy || !store.autosavingIDs.isEmpty)
                        }
                    }
                }
                Group {
                    Section {
                        Button {
                            connectionMessage = nil
                            scanning = true
                        } label: {
                            Label(japanese ? "QR コードを読み取る" : "Scan QR Code", systemImage: "qrcode.viewfinder")
                        }
                        .disabled(store.busy)
                    } header: {
                        Text(japanese ? "ペアリング" : "Pair")
                    }
                    Section(japanese ? "手動ペアリング" : "Manual Pairing") {
                        TextField(japanese ? "ペアリング用 URI を入力" : "Enter Pairing URI", text: $uri, axis: .vertical)
                            .textInputAutocapitalization(.never).autocorrectionDisabled()
                            .disabled(store.busy)
                        Button(japanese ? "URI でペアリング" : "Pair Using URI") {
                            Task {
                                connectionMessage = nil
                                connectionMessage = await store.pair(uri: uri)
                                if connectionMessage == nil { uri = "" }
                            }
                        }
                        .disabled(uri.isEmpty || store.busy)
                    }
                }
                .disabled(!store.autosavingIDs.isEmpty)
                if store.device != nil {
                    JudgeStatusSection().id(store.device?.machineID)
                    if let device = store.device {
                        HostUpdatesSection(machine: device.machineID, host: device.machineName ?? device.origin.absoluteString)
                            .id(device.machineID)
                    }
                }
                Section(japanese ? "この iPhone" : "This iPhone") {
                    let version = Bundle.main.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "dev"
                    let build = Bundle.main.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? "—"
                    LabeledContent("Shiori", value: "\(version) (\(build))")
                    Text(japanese ? "現在は Xcode で更新します。ホストを更新しても iPhone のアプリは変わりません。" :
                         "Update this build with Xcode. Host updates leave the iPhone app unchanged.")
                        .foregroundStyle(.secondary)
                }
                Section(UIString.notifications.text(language)) {
                    Text(japanese ? "通知の購読は ntfy アプリで管理してください。" : "Manage notification subscriptions in the ntfy app.")
                        .font(.subheadline)
                        .foregroundStyle(.secondary)
                }
            }
            .navigationTitle(UIString.settings.text(language))
            .toolbar { ToolbarItem(placement: .confirmationAction) { Button(UIString.close.text(language)) { dismiss() }.disabled(store.busy) } }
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
                        connectionMessage = japanese ? "接続先の Shiori の設定でペアリング用 QR コードを表示して読み取ってください。" : "Scan the Shiori pairing QR code from Settings on your computer."
                    }
                }
            }
            .confirmationDialog(
                japanese ? "このコンピュータとペアリングしますか？" : "Pair with this computer?",
                isPresented: Binding(get: { pendingPairing != nil }, set: { if !$0 { pendingPairing = nil } }),
                presenting: pendingPairing
            ) { pending in
                Button(japanese ? "ペアリング" : "Pair") {
                    pendingPairing = nil
                    Task {
                        connectionMessage = nil
                        connectionMessage = await store.pair(uri: pending.uri)
                        if connectionMessage == nil { uri = "" }
                    }
                }
                .disabled(store.busy || !store.autosavingIDs.isEmpty)
                Button(UIString.cancel.text(language), role: .cancel) {
                    pendingPairing = nil
                }
            } message: { pending in
                Text(japanese ? "ホスト: \(pending.host)" : "Host: \(pending.host)")
            }
            .confirmationDialog(japanese ? "この端末のペアリングを解除しますか？" : "Unpair this device?", isPresented: $confirmUnpair) {
                Button(japanese ? "ペアリングを解除" : "Unpair", role: .destructive) {
                    Task {
                        connectionMessage = nil
                        connectionMessage = await store.unpair()
                    }
                }
            }
        }
    }
}

/// Read-only minimum sanitized model decision status. No editing, no key
/// entry, and no endpoint or credential details.
private struct JudgeStatusSection: View {
    @EnvironmentObject private var store: AppStore

    var body: some View {
        let language = JudgeStatusText.language()
        Section(JudgeStatusText.sectionTitle(language)) {
            if let status = store.judgeStatus {
                LabeledContent(JudgeStatusText.enabled(language), value: status.enabled ? JudgeStatusText.on(language) : JudgeStatusText.off(language))
                LabeledContent(JudgeStatusText.available(language), value: status.available ? JudgeStatusText.on(language) : JudgeStatusText.unavailable(language))
            } else if store.judgeStatusUnavailable {
                Text(JudgeStatusText.loadFailed(language))
                    .font(.footnote)
                    .foregroundStyle(.secondary)
            }
        }
        .task { await store.loadJudgeStatus() }
        // A reconnect while this sheet is open must replace any cached value
        // from a previous owner.
        .onChange(of: store.connection) { _, connection in
            if connection == .online { Task { await store.loadJudgeStatus() } }
        }
    }
}

struct QRScannerView: View {
    @Environment(\.dismiss) private var dismiss
    @State private var permission = AVCaptureDevice.authorizationStatus(for: .video)
    let onScan: (String) -> Void
    var body: some View {
        let language = UILanguage.stored().resolved()
        let japanese = language == .japanese
        NavigationStack {
            Group {
                if permission == .authorized {
                    CameraPreview(onScan: onScan).ignoresSafeArea(edges: .bottom)
                } else {
                    VStack(spacing: 12) {
                        Text(japanese ? "カメラを利用できません。設定でペアリング用 URI を入力してください。" : "The camera is unavailable. Enter the pairing URI in Settings.")
                        if permission == .notDetermined {
                            Button(japanese ? "カメラへのアクセスを許可" : "Allow Camera Access") { Task { _ = await AVCaptureDevice.requestAccess(for: .video); permission = AVCaptureDevice.authorizationStatus(for: .video) } }
                        }
                    }.padding()
                }
            }
            .navigationTitle(japanese ? "QR コード" : "QR Code")
            .toolbar { ToolbarItem(placement: .cancellationAction) { Button(UIString.close.text(language)) { dismiss() } } }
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
