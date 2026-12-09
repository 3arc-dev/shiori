import AppKit
import SwiftUI
import UserNotifications

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
    var onTerminate: (() -> Void)?
    var hasActiveThreads: (() -> Bool)?
    var onOpenThread: ((String) -> Void)?
    var onReopenWindow: (() -> Void)?
    var onActive: (() -> Void)?

    func applicationDidFinishLaunching(_ notification: Notification) {
        NSApp.setActivationPolicy(.regular)
        NSApp.activate(ignoringOtherApps: true)
        if Bundle.main.bundleURL.pathExtension == "app" {
            let center = UNUserNotificationCenter.current()
            center.delegate = self
            center.requestAuthorization(options: [.alert, .sound]) { _, _ in }
        }
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        willPresent notification: UNNotification
    ) async -> UNNotificationPresentationOptions {
        [.banner, .sound]
    }

    nonisolated func userNotificationCenter(
        _ center: UNUserNotificationCenter,
        didReceive response: UNNotificationResponse
    ) async {
        let threadId = response.notification.request.content.userInfo["threadId"] as? String
        if let threadId {
            await MainActor.run {
                self.onReopenWindow?()
                self.onOpenThread?(threadId)
            }
        }
    }

    func applicationDidBecomeActive(_ notification: Notification) {
        onActive?()
    }

    func applicationShouldTerminate(_ sender: NSApplication) -> NSApplication.TerminateReply {
        if hasActiveThreads?() == true {
            let alert = NSAlert()
            alert.messageText = "実行中のスレッドがあります"
            alert.informativeText = "shiori を終了すると、実行中のプロバイダーも停止します。終了しますか？"
            alert.alertStyle = .warning
            alert.addButton(withTitle: "終了する")
            alert.addButton(withTitle: "キャンセル")
            if alert.runModal() != .alertFirstButtonReturn {
                return .terminateCancel
            }
        }
        return .terminateNow
    }

    func applicationWillTerminate(_ notification: Notification) {
        onTerminate?()
    }

    // 監視・通知用途のため、最後のウィンドウを閉じても常駐を続ける。
    // 再表示は Dock クリック・通知クリック・shiori:// リンクで行う。
    func applicationShouldTerminateAfterLastWindowClosed(_ sender: NSApplication) -> Bool {
        false
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !flag {
            onReopenWindow?()
            NSApp.activate(ignoringOtherApps: true)
        }
        return true
    }
}

@main
struct ShioriApp: App {
    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @State private var store = AppStore()

    init() {
        UserDefaults.standard.set(250, forKey: "NSInitialToolTipDelay")
    }

    var body: some Scene {
        Window("shiori", id: "main") {
            ContentView(store: store)
                .shioriFont(.body)
                .onOpenURL { url in
                    store.handleOpenURL(url)
                }
                .onAppear {
                    delegate.onTerminate = { [store] in
                        store.shutdown()
                    }
                    delegate.hasActiveThreads = { [store] in
                        !store.daemonConnected && store.threads.contains { $0.status.isActive && !$0.readOnly }
                    }
                    delegate.onActive = { [store] in
                        Task { await store.refreshList() }
                    }
                    delegate.onOpenThread = { [store] threadId in
                        store.openIncomingDraft(threadId: threadId)
                    }
                    store.boot()
                }
                .background(WindowReopener { handler in
                    delegate.onReopenWindow = handler
                })
        }
        .defaultSize(width: 1200, height: 800)
        .commands {
            CommandGroup(replacing: .appSettings) {
                Button("設定…") {
                    store.showsSettings = true
                    delegate.onReopenWindow?()
                }
                .keyboardShortcut(",", modifiers: .command)
            }
            CommandGroup(replacing: .newItem) {
                Button("新規下書き") {
                    store.createNewDraft()
                }
                .keyboardShortcut("n", modifiers: [.command])
                .disabled(store.showsSettings)
            }
            CommandMenu("スレッド") {
                Button("スレッドを検索") {
                    store.searchFocusTrigger += 1
                }
                .keyboardShortcut("f", modifiers: .command)
                .disabled(store.showsSettings || store.isBooting || store.fatalError != nil)

                Button("名前を変更…") {
                    store.renameThreadTrigger += 1
                }
                .keyboardShortcut("r", modifiers: [.command, .shift])
                .disabled(
                    store.showsSettings
                        || store.selectedThread == nil
                        || store.selectedThread?.id != store.selectedThreadId
                        || (store.selectedThread?.readOnly ?? false)
                )

                Button("実行を停止") {
                    store.stopCurrentThread()
                }
                .keyboardShortcut(".", modifiers: .command)
                .disabled(store.showsSettings || store.selectedThread?.id != store.selectedThreadId
                    || !(store.selectedThread?.status.isActive ?? false) || (store.selectedThread?.readOnly ?? false))

                Button("アーカイブ") {
                    if let current = store.selectedThread, current.id == store.selectedThreadId,
                       !current.readOnly, !current.status.isActive, !current.isArchived {
                        store.archiveThread(current)
                    }
                }
                .keyboardShortcut(.delete, modifiers: [.command])
                .disabled(
                    store.showsSettings
                        || store.selectedThread == nil
                        || store.selectedThread?.id != store.selectedThreadId
                        || store.isSending
                        || (store.selectedThread?.readOnly ?? false)
                        || (store.selectedThread?.status.isActive ?? false)
                        || (store.selectedThread?.isArchived ?? false)
                )
            }
        }
    }
}

private struct ShioriFontModifier: ViewModifier {
    @AppStorage("fontSize") private var fontSize: Double = 13
    let style: Font.TextStyle
    let weight: Font.Weight?
    let design: Font.Design
    var lineSpacing: Double?

    @ViewBuilder
    func body(content: Content) -> some View {
        let base = content.font(.system(size: shioriFontPointSize(style, fontSize: fontSize), weight: weight ?? (style == .headline ? .semibold : .regular), design: design))
        if let lineSpacing {
            base.lineSpacing(shioriLineSpacing(base: lineSpacing, fontSize: fontSize))
        } else {
            base
        }
    }
}

func shioriFontPointSize(_ style: Font.TextStyle, fontSize: Double) -> CGFloat {
    let baseSize: Double = switch style {
    case .caption2: 10
    case .caption: 11
    case .callout, .subheadline: 12
    case .headline, .body: 13
    case .title3: 15
    case .title2: 17
    default: 13
    }
    return CGFloat(baseSize * fontSize / 13)
}

/// 本文の行間（pt）。フォントサイズ設定に合わせて伸ばす。
func shioriLineSpacing(base: Double, fontSize: Double) -> CGFloat {
    let size = fontSize > 0 ? fontSize : 13
    return CGFloat(base * size / 13)
}

extension View {
    func shioriFont(_ style: Font.TextStyle, weight: Font.Weight? = nil, design: Font.Design = .default, lineSpacing: Double? = nil) -> some View {
        modifier(ShioriFontModifier(style: style, weight: weight, design: design, lineSpacing: lineSpacing))
    }
}

/// 最後のウィンドウを閉じた後の再表示（Dock クリック・通知クリック）で
/// メインウィンドウを作り直すための Environment ブリッジ。
private struct WindowReopener: View {
    @Environment(\.openWindow) private var openWindow
    let register: (@escaping () -> Void) -> Void

    var body: some View {
        Color.clear
            .frame(width: 0, height: 0)
            .onAppear {
                register { openWindow(id: "main") }
            }
    }
}
