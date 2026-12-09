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
                    guard store.device != nil else {
                        store.message = "スレッドを開くには、設定から Mac とペアリングしてください。"
                        return
                    }
                    Task { await store.select(id) }
                }
                .onChange(of: scenePhase, initial: true) { store.setActive(scenePhase == .active) }
        }
    }
}
