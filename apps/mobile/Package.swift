// swift-tools-version: 5.9
import PackageDescription

// The Linux mobile job builds the same wire models and contract tests as Xcode.
// App lifecycle, Keychain and interface tests require the iOS SDK.
let package = Package(
  name: "Multica",
  platforms: [.macOS(.v13)],
  targets: [
    .target(
      name: "Multica", path: "Multica",
      exclude: [
        "Assets.xcassets", "Info.plist", "Client.swift", "Detail.swift", "Discussion.swift",
        "Home.swift", "MulticaApp.swift", "RunView.swift", "Session.swift",
      ]),
    .testTarget(name: "MulticaTests", dependencies: ["Multica"], path: "MulticaTests"),
  ]
)
