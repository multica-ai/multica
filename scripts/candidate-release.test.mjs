import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { parse } from "yaml";

// A candidate build is published on demand as a GitHub pre-release. It must
// stay out of the stable pipeline: the Homebrew tap, the container images and
// the latest release all belong to a stable release, and a candidate tag must
// never be released twice.

const candidate = parse(readFileSync(new URL("../.github/workflows/candidate-release.yml", import.meta.url), "utf8"));
const release = parse(readFileSync(new URL("../.github/workflows/release.yml", import.meta.url), "utf8"));

function steps(workflow) {
  return Object.values(workflow.jobs).flatMap((job) => job.steps ?? []);
}

test("a candidate is published on demand, never by a tag push", () => {
  assert.ok(candidate.on.workflow_dispatch, "the workflow must be dispatchable");
  assert.equal(candidate.on.push, undefined, "a candidate must not be published by pushing a tag");
  assert.equal(candidate.on.schedule, undefined);
  assert.equal(candidate.permissions.contents, "write");

  for (const step of steps(candidate)) {
    assert.doesNotMatch(step.run ?? "", /git push/, "pushing a candidate tag would start the stable release pipeline");
  }
});

test("a candidate is published as a pre-release and never as the latest release", () => {
  const publish = steps(candidate).find((step) => step.run?.includes("gh release create"));
  assert.ok(publish, "the workflow must publish the candidate release");
  assert.match(publish.run, /--prerelease/);
  assert.doesNotMatch(publish.run, /--latest/);
});

test("a candidate never reaches the Homebrew tap", () => {
  const goreleaser = steps(candidate).find((step) => step.uses?.startsWith("goreleaser/goreleaser-action@"));
  assert.ok(goreleaser, "the workflow must build the release artifacts");
  assert.match(goreleaser.with.args, /--skip=publish/);
  // The tap token is an empty placeholder, so a candidate has no formula to
  // publish even if the Homebrew publisher were reached.
  assert.equal(goreleaser.env.HOMEBREW_TAP_GITHUB_TOKEN, "");
});

test("candidate tags are excluded from the stable release pipeline", () => {
  assert.ok(release.on.push.tags.includes("!v*-candidate.*"));
});
