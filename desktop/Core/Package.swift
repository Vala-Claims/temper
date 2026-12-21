// swift-tools-version: 6.0
import PackageDescription

let package = Package(
    name: "TemperCore",
    platforms: [.macOS(.v15)],
    products: [.library(name: "TemperCore", targets: ["TemperCore"])],
    targets: [.target(name: "TemperCore"), .testTarget(name: "TemperCoreTests", dependencies: ["TemperCore"])]
)
