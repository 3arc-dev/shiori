import Foundation
import LocalAuthentication

guard CommandLine.arguments.count == 2 else { exit(1) }
let context = LAContext()
context.evaluatePolicy(.deviceOwnerAuthentication, localizedReason: CommandLine.arguments[1]) { ok, _ in
    exit(ok ? 0 : 1)
}
dispatchMain()
