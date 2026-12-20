// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "Shiori",
    platforms: [
        .macOS(.v14),
        .iOS(.v17),
    ],
    products: [
        .library(name: "ShioriShared", targets: ["ShioriShared"]),
        .executable(name: "shiori", targets: ["ShioriApp"]),
    ],
    dependencies: [
        .package(url: "https://github.com/connectrpc/connect-swift.git", exact: "1.2.3"),
        .package(url: "https://github.com/apple/swift-protobuf.git", exact: "1.43.0"),
    ],
    targets: [
        .target(name: "ShioriWire", dependencies: [
            .product(name: "Connect", package: "connect-swift"),
            .product(name: "SwiftProtobuf", package: "swift-protobuf"),
        ]),
        .target(name: "ShioriShared", dependencies: ["ShioriWire"], path: "Sources/ShioriShared", resources: [.copy("Mermaid")]),
        .target(
            name: "ShioriCore",
            dependencies: ["ShioriShared"],
            path: "Sources/ShioriCore"
        ),
        .executableTarget(
            name: "ShioriApp",
            dependencies: ["ShioriCore"],
            path: "Sources/ShioriApp", resources: [.copy("Base16")]
        ),
        .testTarget(
            name: "ShioriTests",
            dependencies: ["ShioriCore", "ShioriApp"],
            path: "Tests/ShioriTests"
        ),
    ]
)
