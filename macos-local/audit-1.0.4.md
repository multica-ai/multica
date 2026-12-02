# Native 1.0.4: removal acceptance

The installed arm64 application passed deep, strict signature verification and
the requested three feature removals. This is not a claim that every process is
incapable of networking.

| Feature | Evidence from the installed application |
| --- | --- |
| Machine update | Machine details loaded with local CLI information and no GitHub fetch, including before CSP enforcement. The runtime update API, polling, cancellation and daemon result routes returned 404. The bundled CLI no longer offers `runtime update`. |
| GitHub star prompt | Neither star reporting route exists. No release or star lookup client was found in the browser or server scripts. The artifact check that caught the 1.0.3 lookup also passes on 1.0.4. |
| Hosted skill refresh | A saved skill with a historical GitHub URL had no refresh action in its list menu, selection toolbar or detail menu, and no clickable source URL. The refresh and hosted search APIs returned 404. Local editing, version history, and discovering and importing a skill from a fixture CLI home passed. |

The installed-bundle scan checked 4,825 files, excluding four byte-identical
legal notices. All 1,825 JS, CSS, Wasm and native-module files in the active web
runtime matched the installed copy. The browser test exercised nine page routes
using disposable data and fake CLIs: 991 local requests, local WebSockets, and
no external fetch attempts or intercepted external requests. A deliberately
disallowed loopback port still produced the expected pre-CSP observation and
CSP refusal. All 15 HTTP route checks returned 404. An isolated restart retained
the test issue, comment and attachment bytes. No real model task was submitted.

The installed daemon was running with four local runtimes registered. Its
system-level socket restrictions, and those on the API, web service and
database, did not change. The Swift host and its Node supervisor do not have
the same blanket outbound restriction. The existing executable exception for
provider CLIs still applies during discovery as well as assigned tasks.

With local Playwright and Chrome available:

```sh
python3 macos-local/audit.py "/Applications/Multica Local.app"
node macos-local/check-connections.cjs "/Applications/Multica Local.app" --removed-features
```

The second command reports the CLI exception separately. Omitting
`--removed-features` also treats that exception at discovery as a strict
isolation failure. Neither mode needs a provider account or a remote test host.
