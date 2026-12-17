// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "ConnectProbe",
    platforms: [.macOS(.v14)],
    dependencies: [
        .package(url: "https://github.com/connectrpc/connect-swift.git", exact: "1.2.3"),
        .package(url: "https://github.com/apple/swift-protobuf.git", from: "1.31.0"),
        .package(url: "https://github.com/apple/swift-nio.git", from: "2.92.2"),
        .package(url: "https://github.com/apple/swift-nio-http2.git", from: "1.39.0"),
    ],
    targets: [
        .executableTarget(name: "ConnectProbe", dependencies: [
            .product(name: "Connect", package: "connect-swift"),
            .product(name: "SwiftProtobuf", package: "swift-protobuf"),
            .product(name: "NIOPosix", package: "swift-nio"),
            .product(name: "NIOCore", package: "swift-nio"),
            .product(name: "NIOHTTP1", package: "swift-nio"),
            .product(name: "NIOHTTP2", package: "swift-nio-http2"),
        ], path: "Sources"),
    ]
)
