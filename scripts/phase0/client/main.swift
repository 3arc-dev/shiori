import Foundation

let result = await runProbe(arguments: Array(CommandLine.arguments.dropFirst()))
print("\(result.passed ? "PASS" : "FAIL") \(result.detail)")
exit(result.passed ? 0 : 1)
