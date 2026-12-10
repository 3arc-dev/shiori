import SwiftUI

@main
struct ProbeApp: App {
    @StateObject private var probe = Probe()

    var body: some Scene {
        WindowGroup {
            Text(probe.status)
                .padding()
                .task { await probe.run() }
        }
    }
}

@MainActor
private final class Probe: ObservableObject {
    @Published private(set) var status = "Checking TLS…"

    func run() async {
        let result = await runProbe(arguments: Array(CommandLine.arguments.dropFirst()))
        status = "\(result.passed ? "PASS" : "FAIL") \(result.detail)"
        print(status)
    }
}
