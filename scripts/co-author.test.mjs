import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import test from "node:test";
import { formatCoAuthor, parseTarget, runCoAuthor, sanitizeDisplayName } from "./co-author";

function createFakeGh(responses) {
  const calls = [];
  const gh = (args) => {
    calls.push(args);
    assert.equal(args[0], "api");
    const endpoint = args[1];
    if (!(endpoint in responses)) {
      return { status: 1, stdout: "", stderr: `gh: Not Found (HTTP 404) for ${endpoint}` };
    }
    const payload = responses[endpoint];
    if (payload instanceof Error) {
      return { status: 1, stdout: "", stderr: payload.message };
    }
    return { status: 0, stdout: JSON.stringify(payload), stderr: "" };
  };
  return { gh, calls };
}

function runWith(args, { gh, git } = {}) {
  let stdout = "";
  let stderr = "";
  const status = runCoAuthor(args, {
    gh,
    git,
    out: (s) => {
      stdout += s;
    },
    log: (s) => {
      stderr += `${s}\n`;
    },
  });
  return { status, stdout, stderr };
}

function createTempRepo(t) {
  const dir = mkdtempSync(join(tmpdir(), "co-author-test-"));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const git = (args, { input } = {}) => {
    const result = spawnSync("git", ["-C", dir, ...args], {
      input,
      encoding: "utf8",
      stdio: [input === undefined ? "ignore" : "pipe", "pipe", "pipe"],
    });
    return {
      status: result.status ?? 1,
      stdout: result.stdout ?? "",
      stderr: result.error?.message ?? result.stderr ?? "",
    };
  };
  assert.equal(git(["init", "-q"]).status, 0);
  assert.equal(git(["config", "user.name", "Lambda (Multica)"]).status, 0);
  assert.equal(git(["config", "user.email", "280593070+multica[bot]@users.noreply.github.com"]).status, 0);
  assert.equal(git(["config", "commit.gpgsign", "false"]).status, 0);
  return { dir, git };
}

test("resolves PR URL, issue URL, bare number, and username to ID-based noreply trailers", () => {
  const { gh, calls } = createFakeGh({
    "repos/multica-ai/multica/issues/4362": {
      number: 4362,
      user: { id: 18409951, login: "YOMXXX", type: "User" },
    },
    "repos/multica-ai/multica/issues/12122": {
      number: 12122,
      user: { id: 56929384, login: "ADanMan", type: "User" },
    },
    "repos/other/repo/issues/9": {
      number: 9,
      user: { id: 7857126, login: "forrestchang", type: "User" },
    },
    "users/YOMXXX": {
      id: 18409951,
      login: "YOMXXX",
      name: "YOMXXX",
      email: "private-public@example.com",
      type: "User",
    },
    "users/ADanMan": {
      id: 56929384,
      login: "ADanMan",
      name: null,
      email: null,
      type: "User",
    },
    "users/forrestchang": {
      id: 7857126,
      login: "forrestchang",
      name: "Jiayuan Zhang",
      email: null,
      type: "User",
    },
  });

  const res = runWith(
    [
      "--repo",
      "multica-ai/multica",
      "https://github.com/multica-ai/multica/pull/4362#discussion_r1",
      "#12122",
      "https://github.com/other/repo/issues/9",
      "@YOMXXX",
      "forrestchang",
    ],
    { gh },
  );

  assert.equal(res.status, 0, res.stderr);
  assert.equal(
    res.stdout,
    [
      "Co-authored-by: YOMXXX <18409951+YOMXXX@users.noreply.github.com>",
      "Co-authored-by: ADanMan <56929384+ADanMan@users.noreply.github.com>",
      "Co-authored-by: Jiayuan Zhang <7857126+forrestchang@users.noreply.github.com>",
      "",
    ].join("\n"),
  );
  assert.doesNotMatch(res.stdout, /private-public@example\.com/);
  // YOMXXX and forrestchang were each requested twice; users/ API should be cached.
  assert.equal(calls.filter((c) => c[1] === "users/YOMXXX").length, 1);
  assert.equal(calls.filter((c) => c[1] === "users/forrestchang").length, 1);
});

test("uses {owner}/{repo} placeholder when --repo is omitted for bare issue numbers", () => {
  const { gh, calls } = createFakeGh({
    "repos/{owner}/{repo}/issues/123": {
      number: 123,
      user: { id: 42, login: "octocat", type: "User" },
    },
    "users/octocat": {
      id: 42,
      login: "octocat",
      name: "The Octocat",
      type: "User",
    },
  });

  const res = runWith(["123"], { gh });
  assert.equal(res.status, 0, res.stderr);
  assert.equal(res.stdout, "Co-authored-by: The Octocat <42+octocat@users.noreply.github.com>\n");
  assert.equal(calls[0][1], "repos/{owner}/{repo}/issues/123");
});

test("sanitizes display names to prevent trailer injection, delimiter corruption, and embedded emails", () => {
  assert.equal(sanitizeDisplayName("Alice\nCo-authored-by: Evil <e@x.com>", "alice"), "alice");
  assert.equal(sanitizeDisplayName("Dev <dev@example.org>", "devuser"), "devuser");
  assert.equal(sanitizeDisplayName("dev@example.org", "devuser"), "devuser");
  assert.equal(sanitizeDisplayName("Alice\nCo-authored-by: Evil", "alice"), "Alice Co-authored-by: Evil");
  assert.equal(sanitizeDisplayName("Alice @ Acme", "alice"), "Alice @ Acme");
  assert.equal(sanitizeDisplayName("  <>\r\n\t ", "alice"), "alice");
  const entry = formatCoAuthor({
    id: 99,
    login: "alice",
    name: "Alice <Team>\nLead",
    type: "User",
  });
  assert.equal(entry.line, "Co-authored-by: Alice Team Lead <99+alice@users.noreply.github.com>");
});

test("rejects bots, organizations, deleted ghost accounts, and malformed targets", () => {
  const { gh } = createFakeGh({
    "repos/multica-ai/multica/issues/10": {
      number: 10,
      user: { id: 1, login: "dependabot[bot]", type: "Bot" },
    },
    "repos/multica-ai/multica/issues/11": {
      number: 11,
      user: { id: 10137, login: "ghost", type: "User" },
    },
    "users/some-org": {
      id: 200,
      login: "some-org",
      name: "Some Org",
      type: "Organization",
    },
  });

  const botRes = runWith(["--repo", "multica-ai/multica", "10"], { gh });
  assert.equal(botRes.status, 1);
  assert.match(botRes.stderr, /account type is "Bot"/);

  const ghostRes = runWith(["--repo", "multica-ai/multica", "11"], { gh });
  assert.equal(ghostRes.status, 1);
  assert.match(ghostRes.stderr, /ghost/);

  const orgRes = runWith(["@some-org"], { gh });
  assert.equal(orgRes.status, 1);
  assert.match(orgRes.stderr, /Organization/);

  assert.throws(() => parseTarget("https://example.com/owner/repo/pull/1"), /Unsupported target/);
  assert.throws(() => parseTarget("@bad user"), /Invalid GitHub username/);
  assert.equal(runWith(["--repo", "not-a-repo", "123"], { gh }).status, 1);
  assert.equal(runWith(["--unknown", "123"], { gh }).status, 1);
});

test("prints usage on --help", () => {
  const res = runWith(["--help"]);
  assert.equal(res.status, 0);
  assert.match(res.stdout, /Usage: scripts\/co-author/);
});

test("--amend appends missing trailers to HEAD without committing staged files and is idempotent", (t) => {
  const { dir, git } = createTempRepo(t);
  writeFileSync(join(dir, "committed.txt"), "hello\n");
  assert.equal(git(["add", "committed.txt"]).status, 0);
  assert.equal(
    git([
      "commit",
      "-m",
      "fix(lark): handle long reports\n\n# Keep leading hash lines verbatim\n\nCo-authored-by: Jiayuan <7857126+forrestchang@users.noreply.github.com>",
    ]).status,
    0,
  );

  // Stage an unrelated file to verify --amend --only leaves it staged.
  writeFileSync(join(dir, "staged.txt"), "uncommitted\n");
  assert.equal(git(["add", "staged.txt"]).status, 0);

  const { gh } = createFakeGh({
    "repos/multica-ai/multica/issues/4362": {
      number: 4362,
      user: { id: 18409951, login: "YOMXXX", type: "User" },
    },
    "users/YOMXXX": {
      id: 18409951,
      login: "YOMXXX",
      name: "YOMXXX",
      type: "User",
    },
  });

  const first = runWith(["--amend", "https://github.com/multica-ai/multica/pull/4362"], { gh, git });
  assert.equal(first.status, 0, first.stderr);
  assert.match(first.stderr, /Amended HEAD with 1 Co-authored-by trailer/);
  assert.equal(first.stdout, "Co-authored-by: YOMXXX <18409951+YOMXXX@users.noreply.github.com>\n");

  const headMsg = git(["log", "-1", "--format=%B", "HEAD"]).stdout;
  assert.match(headMsg, /# Keep leading hash lines verbatim/);
  assert.match(headMsg, /Co-authored-by: Jiayuan <7857126\+forrestchang@users\.noreply\.github\.com>/);
  assert.match(headMsg, /Co-authored-by: YOMXXX <18409951\+YOMXXX@users\.noreply\.github\.com>/);

  // Verify staged.txt was NOT included in HEAD.
  const committedFiles = git(["show", "--name-only", "--format=", "HEAD"]).stdout.trim();
  assert.equal(committedFiles, "committed.txt");
  const statusShort = git(["status", "--short"]).stdout.trim();
  assert.equal(statusShort, "A  staged.txt");

  // Re-running --amend must be a no-op (HEAD SHA unchanged).
  const shaAfterFirst = git(["rev-parse", "HEAD"]).stdout.trim();
  const second = runWith(["--amend", "@YOMXXX"], { gh, git });
  assert.equal(second.status, 0, second.stderr);
  assert.match(second.stderr, /already credits all specified co-authors/);
  assert.equal(git(["rev-parse", "HEAD"]).stdout.trim(), shaAfterFirst);
});

test("--amend does not touch HEAD when a target fails validation", (t) => {
  const { dir, git } = createTempRepo(t);
  writeFileSync(join(dir, "a.txt"), "a\n");
  assert.equal(git(["add", "a.txt"]).status, 0);
  assert.equal(git(["commit", "-m", "initial"]).status, 0);
  const originalSha = git(["rev-parse", "HEAD"]).stdout.trim();

  const { gh } = createFakeGh({
    "users/octocat": { id: 42, login: "octocat", name: "Octocat", type: "User" },
    "users/my-bot": { id: 99, login: "my-bot", name: "My Bot", type: "Bot" },
  });

  const res = runWith(["--amend", "@octocat", "@my-bot"], { gh, git });
  assert.equal(res.status, 1);
  assert.equal(git(["rev-parse", "HEAD"]).stdout.trim(), originalSha);
});

test("--amend preserves both external and Multica prepare-commit-msg trailers without duplicates", (t) => {
  const { dir, git } = createTempRepo(t);
  const hookPath = join(dir, ".git", "hooks", "prepare-commit-msg");
  writeFileSync(
    hookPath,
    `#!/bin/sh
COMMIT_MSG_FILE="$1"
TRAILER="Co-authored-by: Jiayuan <7857126+forrestchang@users.noreply.github.com>"
if grep -qF "$TRAILER" "$COMMIT_MSG_FILE"; then
  exit 0
fi
git interpret-trailers --in-place --trailer "$TRAILER" "$COMMIT_MSG_FILE"
`,
  );
  chmodSync(hookPath, 0o755);

  writeFileSync(join(dir, "a.txt"), "a\n");
  assert.equal(git(["add", "a.txt"]).status, 0);
  assert.equal(git(["commit", "-m", "feat: initial"]).status, 0);

  const { gh } = createFakeGh({
    "users/YOMXXX": { id: 18409951, login: "YOMXXX", name: "YOMXXX", type: "User" },
  });

  const res = runWith(["--amend", "@YOMXXX"], { gh, git });
  assert.equal(res.status, 0, res.stderr);

  const headMsg = git(["log", "-1", "--format=%B", "HEAD"]).stdout;
  const triggererMatches = headMsg.match(/7857126\+forrestchang@users\.noreply\.github\.com/g) ?? [];
  const externalMatches = headMsg.match(/18409951\+YOMXXX@users\.noreply\.github\.com/g) ?? [];
  assert.equal(triggererMatches.length, 1);
  assert.equal(externalMatches.length, 1);
});

test("--amend appends to the final trailer block even when body contains a standalone --- divider", (t) => {
  const { dir, git } = createTempRepo(t);
  writeFileSync(join(dir, "a.txt"), "a\n");
  assert.equal(git(["add", "a.txt"]).status, 0);
  assert.equal(
    git([
      "commit",
      "-m",
      [
        "fix(docs): handle divider lines",
        "",
        "First paragraph.",
        "",
        "---",
        "",
        "Second paragraph after a Markdown horizontal rule.",
        "",
        "Co-authored-by: Jiayuan <7857126+forrestchang@users.noreply.github.com>",
      ].join("\n"),
    ]).status,
    0,
  );

  const { gh } = createFakeGh({
    "users/YOMXXX": { id: 18409951, login: "YOMXXX", name: "YOMXXX", type: "User" },
    "users/ADanMan": { id: 56929384, login: "ADanMan", name: "ADanMan", type: "User" },
  });

  const first = runWith(["--amend", "@YOMXXX"], { gh, git });
  assert.equal(first.status, 0, first.stderr);

  const trailers = git(["log", "-1", "--format=%(trailers:only)", "HEAD"]).stdout;
  assert.match(trailers, /^Co-authored-by: Jiayuan <7857126\+forrestchang@users\.noreply\.github\.com>$/m);
  assert.match(trailers, /^Co-authored-by: YOMXXX <18409951\+YOMXXX@users\.noreply\.github\.com>$/m);

  // Re-running with the same user must be a no-op.
  const shaAfterFirst = git(["rev-parse", "HEAD"]).stdout.trim();
  const repeat = runWith(["--amend", "@YOMXXX"], { gh, git });
  assert.equal(repeat.status, 0, repeat.stderr);
  assert.equal(git(["rev-parse", "HEAD"]).stdout.trim(), shaAfterFirst);

  // Appending another co-author must not accumulate extra trailing blank lines.
  const second = runWith(["--amend", "@ADanMan"], { gh, git });
  assert.equal(second.status, 0, second.stderr);
  const fullBody = git(["log", "-1", "--format=format:%B", "HEAD"]).stdout;
  assert.ok(!fullBody.endsWith("\n\n"), `unexpected trailing blank line:\n${JSON.stringify(fullBody)}`);
  const trailersAfterSecond = git(["log", "-1", "--format=%(trailers:only)", "HEAD"]).stdout;
  assert.match(trailersAfterSecond, /^Co-authored-by: ADanMan <56929384\+ADanMan@users\.noreply\.github\.com>$/m);
});

test("falls back to login in both stdout and --amend commit body when public display name contains an email", (t) => {
  const { dir, git } = createTempRepo(t);
  writeFileSync(join(dir, "a.txt"), "a\n");
  assert.equal(git(["add", "a.txt"]).status, 0);
  assert.equal(git(["commit", "-m", "feat: initial"]).status, 0);

  const { gh } = createFakeGh({
    "users/devuser": {
      id: 4242,
      login: "devuser",
      name: "Dev <dev@example.org>",
      email: null,
      type: "User",
    },
  });

  const res = runWith(["--amend", "@devuser"], { gh, git });
  assert.equal(res.status, 0, res.stderr);
  assert.equal(res.stdout, "Co-authored-by: devuser <4242+devuser@users.noreply.github.com>\n");
  assert.doesNotMatch(res.stdout, /dev@example\.org/);

  const headBody = git(["log", "-1", "--format=format:%B", "HEAD"]).stdout;
  assert.doesNotMatch(headBody, /dev@example\.org/);
  const trailers = git(["log", "-1", "--format=%(trailers:only)", "HEAD"]).stdout;
  assert.match(trailers, /^Co-authored-by: devuser <4242\+devuser@users\.noreply\.github\.com>$/m);
});
