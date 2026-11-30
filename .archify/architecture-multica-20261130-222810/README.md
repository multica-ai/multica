# Multica system architecture

Source-backed overview of how Multica's clients, API, local agent runtime and external
integrations fit together. Generated with [Archify](https://github.com/tt-a1i/archify).

- Pinned source revision: `cdd784abad7ceb1bd26be07998358fb58266fb4a`
- Interactive diagram: `multica-architecture.html`
- Static preview: `architecture-preview.png`
- Editable input: `candidate.json`

The diagram has 13 components, 17 relationships and two runtime boundaries. Every
component cites inspected repository paths and line ranges. `finalize` verified 28
source references at the pinned revision and passed `validate`, `deliver`, `check`
and `browser-check`.

Open the HTML directly in a browser; no server is required. The viewer supports light
and dark themes, and each component links back to its source.

## Regenerate

From the repository root, with Node.js and Archify installed:

```bash
node /path/to/archify/bin/archify.mjs finalize architecture \
  .archify/architecture-multica-20261130-222810/candidate.json \
  .archify/architecture-multica-20261130-222810/multica-architecture.html \
  --repo-root . --quality showcase --json
```

## Known visual limitation

Automated visual review reports two route crossings: the desktop and mobile edges to
the API cross the daemon-to-agent-CLI edge. A bounded layout repair increased that count
to six and was reverted, so the delivered layout is the checked original. The automated
gates still pass.

[![](https://img.shields.io/badge/powered_by-dsh-4D6BFE?style=flat-square&logo=deepseek&logoColor=white)](https://github.com/deepseek-ai/deepseek-harness)
