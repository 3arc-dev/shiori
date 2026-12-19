import ShioriShared
import SwiftUI

@main
struct ShioriIOSApp: App {
    @Environment(\.scenePhase) private var scenePhase
    @StateObject private var store = AppStore()

    var body: some Scene {
        WindowGroup {
            InboxView()
                .environmentObject(store)
                .onOpenURL { url in
                    guard let id = parseShioriThreadURL(url) else { return }
                    Task { await store.openSessionLink(id) }
                }
                .onChange(of: scenePhase, initial: true) { store.setActive(scenePhase == .active) }
        }
    }
}
