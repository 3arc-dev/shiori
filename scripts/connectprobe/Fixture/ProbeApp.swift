import Foundation
import SwiftUI

@main
struct ProbeApp: App {
    @State private var status = "Running HTTPS probe…"

    var body: some Scene {
        WindowGroup {
            Text(status)
                .padding()
                .textSelection(.enabled)
                .task {
                    if ProcessInfo.processInfo.environment["PROBE_ORIGIN"] != nil {
                        status = "Running HTTPS tests…"
                        return
                    }
                    let args = CommandLine.arguments
                    func argument(_ flag: String) -> String? {
                        guard let index = args.firstIndex(of: flag), index + 1 < args.count else { return nil }
                        return args[index + 1]
                    }
                    if let raw = argument("--origin"), let origin = URL(string: raw), let pin = argument("--pin") {
                        do {
                            try await verifyHTTPS(origin: origin, pin: pin)
                            status = "PASS TLS 1.3, Echo, wrong pin, redirect, Watch cancellation"
                        } catch {
                            status = "FAIL \(error)"
                        }
                    } else {
                        status = "FAIL Launch with --origin https://host:port --pin <CA-SPKI-pin>"
                    }
                    print(status)
                }
        }
    }
}
