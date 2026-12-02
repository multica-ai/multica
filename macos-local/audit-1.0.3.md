# Outbound privacy audit: installed native 1.0.3

**Verdict: does not meet a zero-external-integration criterion.** No transfer of
issues, files or credentials to an external host was observed. These are
different assertions. Traffic sent by a local agent to its own provider is
outside the first-party audit. No real agent task was run.

## Findings

| Surface | Evidence | Interpretation |
| --- | --- | --- |
| Machine details | The bundled update component calls GitHub's latest-release endpoint on mount, including for desktop-managed machines. The test saw the `fetch` invocation and a `connect-src` violation for `api.github.com`. | An automatic attempt, blocked by CSP in the tested browser before reaching the request interceptor. It is a public version lookup, not evidence of document upload. The daemon separately refuses self-update when desktop-managed. |
| GitHub star card | The dashboard mounts `StarPrompt`. It enables `githubStarsOptions()` when the card appears. Eligibility depends on account age, completed issues and other conditions. | A second conditional GitHub lookup in the shipped scripts. Confirmed in code, not triggered by this test. A fresh board cannot cover it. |
| Skill refresh | Authenticated `POST /api/skills/{id}/refresh` on an existing manual **fixture** skill returned 422, not a missing route. `RefreshSkill` dispatches to GitHub, Skills.sh or ClawHub for eligible stored origins. | Remote import is absent; refreshing an existing hosted origin is not. No hosted-origin skill was refreshed. The API's socket restrictions are a separate control. |
| CLI update API | Authenticated `GET /api/runtimes/{id}/update` returned 200 for a registered fixture runtime. | The local update interface remains. This read did not enqueue an update or download anything. |
| Native launcher | The installed Swift host launches the bundled Node supervisor directly; the supervisor applies Seatbelt profiles to its children. Live process sandbox checks returned unconfined for the host and supervisor, confined for API, PostgreSQL, Next and daemon. | The host and supervisor use local URLs on the paths inspected, but there is no process-wide outbound prohibition on both. WebKit has content rules and a navigation delegate; that is not a packet filter for the entire host. |
| CLI discovery | A synthetic `devin` invoked with `--version` during registration, before task assignment, connected to a local test listener outside the service port list. An ordinary helper under the daemon's actual profile was denied at the same listener. | The exception is by executable identity, not task phase. This establishes a capability, not that any real agent transmitted data. The profile also allows local Unix sockets; direct IP isolation is not isolation from every local IPC service. |

## Checks and controls

- `/Applications/Multica Local.app` passed deep/strict signature verification.
  The known-host scan passed across 4,825 regular files, allowing only exact
  copies of the two upstream legal notices. Its denylist did not cover the two
  GitHub API requests. All 1,825 checked JS, native module, Wasm and CSS files
  in the **active** Next runtime copy matched the signed bundle; none missing or
  extra in those file classes.
- The production web, API and database listeners were on IPv4 loopback.
  Eight snapshots of Internet sockets belonging to the native process and its
  descendants showed only loopback peers. These snapshots are not a capture
  of historical traffic, DNS, or every WebKit/system helper.
- `check-connections.cjs` runs the installed service bits with disposable
  storage, two fake agent CLIs, and a fresh Chromium profile. It observes
  browser calls **before** CSP as well as CSP violations, network-layer
  interception and WebSockets. A reachable localhost control on a different
  port verified the distinction between an attempted fetch and a delivered one.
  The WebKit rules were inspected separately; the instrumented renderer was
  Chromium, not a packet trace of the native WebKit renderer.
- Across startup and eight pages, the final run saw 881 local requests, only
  local WebSockets and no external request reach interception. The machine
  page did attempt the blocked GitHub fetch. The packaged API and daemon
  sandbox profiles both permitted the local API control and returned `EPERM`
  for an ordinary helper dialing the unlisted **local** listener.
- Six previously removed targets (tokens, Qoder, theme store, GitHub
  installations, Composio connections and feedback) returned 404. There was
  no active external rewrite in the Next routes manifest. Generic SDK URLs,
  an emoji library's CDN fallback and XML namespaces in dependencies are not
  by themselves evidence of a connection. The emoji picker supplies bundled
  data and uses native glyphs; the API log reported its internal LLM disabled.

## Repeat

Run on macOS with Node, Playwright, a local Chrome installation and the Xcode
command-line tools. If Playwright is not on Node's default module path, set
`NODE_PATH` to its installed modules directory. Ports 39263-39265 must be free.

```sh
node macos-local/check-connections.cjs "/Applications/Multica Local.app"
```

Exit 1 is the expected audit verdict on 1.0.3, not proof that a transmission
succeeded. Exit 2 indicates an instrumentation or prerequisite failure.
The test uses no real workspaces, tokens, provider accounts or remote control
servers. It does mint disposable local credentials for the fixture only.

## Acceptance for a later release

Exclude the GitHub release and star clients and hosted skill refresh from the
personal build, including their UI and API entry points. Apply a default-deny
boundary to all first-party network-capable processes, keep discovery probes
offline, and limit the networking exception to a selected agent execution.
Retest the installed artifact with both allowed and denied controls. A finite
page visit or denylist scan cannot establish an absolute no-egress guarantee.
