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
        .package(url: "https://github.com/apple/swift-nio.git", from: "2.92.2"),
        .package(url: "https://github.com/apple/swift-nio-http2.git", from: "1.39.0"),
    ],
    targets: [
        .target(name: "ShioriWire", dependencies: [
            .product(name: "Connect", package: "connect-swift"),
            .product(name: "SwiftProtobuf", package: "swift-protobuf"),
        ]),
        .target(name: "ShioriShared", dependencies: [
            "ShioriWire",
            .product(name: "Connect", package: "connect-swift"),
            .product(name: "SwiftProtobuf", package: "swift-protobuf"),
        ], path: "Sources/ShioriShared", resources: [.copy("Mermaid")]),
        .target(
            name: "ShioriCore",
            dependencies: [
                "ShioriShared",
                .product(name: "Connect", package: "connect-swift"),
                .product(name: "NIOPosix", package: "swift-nio"),
                .product(name: "NIOCore", package: "swift-nio"),
                .product(name: "NIOHTTP1", package: "swift-nio"),
                .product(name: "NIOHTTP2", package: "swift-nio-http2"),
            ],
            path: "Sources/ShioriCore"
        ),
        .target(name: "ApprovalPrompts", path: "Prompts", exclude: ["templates.go"], resources: [.copy("Templates")]),
        .executableTarget(
            name: "ShioriApp",
            dependencies: ["ShioriCore", "ApprovalPrompts"],
            path: "Sources/ShioriApp", resources: [.copy("Base16")]
        ),
        .testTarget(
            name: "ShioriTests",
            dependencies: ["ShioriCore", "ShioriApp", "ShioriWire", "ApprovalPrompts"],
            path: "Tests/ShioriTests"
        ),
    ]
)
