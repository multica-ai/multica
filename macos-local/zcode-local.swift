import Foundation
import Darwin

// A fixed script entry point avoids granting network access to arbitrary
// invocations of the bundled Node interpreter.
let node = URL(fileURLWithPath: CommandLine.arguments[0]).deletingLastPathComponent().appendingPathComponent("node").path
let root = "/Applications/ZCode.app/Contents/Resources"
setenv("ZCODE_BUILTIN_PROVIDER_CONFIG_FILE", root + "/config/provider/zcode-builtin.json", 0)
let args = [node, root + "/glm/zcode.cjs"] + CommandLine.arguments.dropFirst()
var argv = args.map { strdup($0) } + [nil]
execv(node, &argv)
exit(127)
