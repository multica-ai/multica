import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import readline from "node:readline";

// No provider, network or shell commands from the prompt. Observe the cwd only on a real task turn.
if (process.argv.includes("--version")) {
  console.log("2.1.258 (Claude Code)");
} else if (fs.existsSync("folder-proof.txt")) {
  const send = value => console.log(JSON.stringify(value));
  for await (const line of readline.createInterface({ input: process.stdin })) {
    const frame = JSON.parse(line);
    if (frame.type === "control_request") {
      send({ type: "control_response", response: { subtype: "success", request_id: frame.request_id, response: {} } });
    } else if (frame.type === "user") {
      send({ type: "command_lifecycle", state: "started", command_uuid: frame.uuid });
      const mode = fs.readFileSync("folder-proof.txt", "utf8").trim();
      assert(["direct", "parallel"].includes(mode));
      if (mode === "parallel") {
        assert.equal(fs.readFileSync("uncommitted.txt", "utf8"), "working copy only\n");
        const common = execFileSync("/usr/bin/git", ["rev-parse", "--path-format=absolute", "--git-common-dir"]);
        fs.writeFileSync(path.join(process.env.HOME, "observed-common-dir"), common);
      }
      fs.writeFileSync(path.join(process.env.HOME, "observed-" + mode), fs.realpathSync("."));
      send({ type: "result", subtype: "success", is_error: false, result: "Read folder proof" });
      break;
    }
  }
}
