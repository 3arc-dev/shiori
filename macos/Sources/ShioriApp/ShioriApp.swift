import AppKit
import ShioriCore
import SwiftUI
import UserNotifications

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, UNUserNotificationCenterDelegate {
    private var updateMonitor: Task<Void, Never>?

    func monitorUpdate(_ store: AppStore) {
        guard updateMonitor == nil,
              let tag = Bundle.main.object(forInfoDictionaryKey: "ShioriRelease") as? String else { return }
        let directory = FileManager.default.homeDirectoryForCurrentUser.appendingPathComponent(".local/lib/shiori")
        let pid = ProcessInfo.processInfo.processIdentifier
        let args = CommandLine.arguments
        var launchID = args.firstIndex(of: "--update-launch").flatMap { args.dropFirst($0 + 1).first }
        updateMonitor = Task { @MainActor in
            while !Task.isCancelled {
                try? await Task.sleep(for: .milliseconds(400))
                if let id = launchID, !store.isBooting, store.coreStatus?.version == tag,
                   NSApp.windows.contains(where: { $0.isVisible && $0.canBecomeMain }) {
                    let ack = try? JSONEncoder().encode("\(id) \(pid) \(tag)")
                    try? ack?.write(to: directory.appendingPathComponent("window-ready"), options: .atomic)
                    launchID = nil
                    Task { await DesktopUpdates.showOutcome(store) }
                }
                let request = directory.appendingPathComponent("close-window")
                guard let data = try? Data(contentsOf: request),
                      (try? JSONDecoder().decode(Int32.self, from: data)) == pid,
                      !store.isBooting, NSApp.modalWindow == nil, store.pendingConfirmation == nil,
                      !store.threads.contains(where: { $0.status.isActive && !$0.readOnly }),
                      await store.flushPendingSave(), store.canQuitForUpdate,
                      FileManager.default.fileExists(atPath: request.path) else { continue }
                NSApp.terminate(nil)
            }
        }
    }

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
            alert.window.appearance = NSApp.keyWindow?.appearance ?? NSApp.mainWindow?.appearance
            let language = UILanguage.stored()
            alert.messageText = UIString.runningThreads.text(language)
            alert.informativeText = UIString.quitConfirmation.text(language)
            alert.alertStyle = .warning
            alert.addButton(withTitle: UIString.quit.text(language))
            alert.addButton(withTitle: UIString.cancel.text(language))
            if alert.runModal() != .alertFirstButtonReturn {
                return .terminateCancel
            }
        }
        return .terminateNow
    }

    func applicationWillTerminate(_ notification: Notification) {
        onTerminate?()
    }

    // Keep the app running for monitoring and notifications after the last window closes.
    // Reopen the window from the Dock, a notification, or a shiori:// link.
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
    @AppStorage(Keymap.setting) private var bindings = Keymap.initial

    @NSApplicationDelegateAdaptor(AppDelegate.self) private var delegate
    @State private var store = AppStore()
    @AppStorage(UILanguage.defaultsKey) private var languageRaw = UILanguage.system.rawValue
    private var language: UILanguage { UILanguage(rawValue: languageRaw) ?? .system }

    init() {
        UserDefaults.standard.set(250, forKey: "NSInitialToolTipDelay")
    }

    var body: some Scene {
        let menuKeys = (try? Keymap(bindings)) ?? Keymap.current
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
                        Task {
                            await store.refreshPeerTargets()
                            await store.refreshList()
                        }
                    }
                    delegate.onOpenThread = { [store] threadId in
                        store.openIncomingDraft(threadId: threadId)
                    }
                    store.boot()
                    delegate.monitorUpdate(store)
                }
                .background(WindowReopener { handler in
                    delegate.onReopenWindow = handler
                })
        }
        .defaultSize(width: 1200, height: 800)
        .commands {
            CommandGroup(replacing: .appSettings) {
                Button(UIString.settings.text(language)) {
                    store.showsSettings = true
                    delegate.onReopenWindow?()
                }
                .keyboardShortcut(menuKeys.shortcut("app.settings"))
            }
            CommandGroup(replacing: .newItem) {
                Button(UIString.newDraft.text(language)) {
                    store.createNewDraft()
                }
                .keyboardShortcut(menuKeys.shortcut("app.newSession"))
                .disabled(store.showsSettings || !store.canStartSession)
            }
            CommandMenu(UIString.thread.text(language)) {
                Button(UIString.searchThreads.text(language)) {
                    store.searchFocusTrigger += 1
                }
                .keyboardShortcut(menuKeys.shortcut("app.search"))
                .disabled(store.showsSettings || store.isBooting || store.fatalError != nil)

                Button(UIString.rename.text(language)) {
                    store.renameThreadTrigger += 1
                }
                .keyboardShortcut(menuKeys.shortcut("app.rename"))
                .disabled(
                    store.renameBlocked
                        || store.pendingConfirmation != nil
                        || store.isBooting
                        || store.fatalError != nil
                        || store.showsSettings
                        || store.selectedThread == nil
                        || store.selectedThread?.id != store.selectedThreadId
                        || (store.selectedThread?.readOnly ?? false)
                )

                Button(UIString.stopRun.text(language)) {
                    store.stopCurrentThread()
                }
                .keyboardShortcut(menuKeys.shortcut("app.stop"))
                .disabled(store.showsSettings || store.selectedThread?.id != store.selectedThreadId
                    || !(store.selectedThread?.status.isActive ?? false) || (store.selectedThread?.readOnly ?? false)
                    || store.selectedThread?.canStop == false)

                Button(UIString.archive.text(language)) {
                    if let current = store.selectedThread, current.id == store.selectedThreadId {
                        store.archiveThread(current)
                    }
                }
                .keyboardShortcut(menuKeys.shortcut("app.archive"))
                .disabled(
                    store.showsSettings
                        || store.selectedThread?.id != store.selectedThreadId
                        || store.selectedThread.map(store.canArchive) != true
                )
            }
        }
    }
}

@MainActor
func shioriTextFont(_ family: String, ofSize size: CGFloat, weight: NSFont.Weight = .regular) -> NSFont {
    if !family.isEmpty, let font = NSFontManager.shared.font(
        withFamily: family, traits: weight >= .semibold ? .boldFontMask : [],
        weight: weight >= .semibold ? 9 : 5, size: size
    ) {
        return font
    }
    return .systemFont(ofSize: size, weight: weight)
}

private struct ShioriFontModifier: ViewModifier {
    @AppStorage("fontFamily") private var fontFamily = ""
    @AppStorage("fontSize") private var fontSize: Double = 13
    let style: Font.TextStyle
    let weight: Font.Weight?
    let design: Font.Design
    var lineSpacing: Double?

    @ViewBuilder
    func body(content: Content) -> some View {
        let size = shioriFontPointSize(style, fontSize: fontSize)
        let weight = weight ?? (style == .headline ? .semibold : .regular)
        let font: Font = design == .default && !fontFamily.isEmpty
            ? Font(shioriTextFont(fontFamily, ofSize: size)).weight(weight)
            : .system(size: size, weight: weight, design: design)
        let base = content.font(font)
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

/// Body text line spacing in points, scaled with the font size setting.
func shioriLineSpacing(base: Double, fontSize: Double) -> CGFloat {
    let size = fontSize > 0 ? fontSize : 13
    return CGFloat(base * size / 13)
}

extension View {
    func shioriFont(_ style: Font.TextStyle, weight: Font.Weight? = nil, design: Font.Design = .default, lineSpacing: Double? = nil) -> some View {
        modifier(ShioriFontModifier(style: style, weight: weight, design: design, lineSpacing: lineSpacing))
    }
}

/// Environment bridge for recreating the main window when the user clicks the Dock icon
/// or a notification after closing the last window.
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
