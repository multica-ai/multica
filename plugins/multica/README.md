# Multica agent plugin

Skills shared by agent marketplaces for Multica:

- **multica-cli** — operate Multica through the authenticated local `multica` CLI
- **multica-dev** — contribute inside this monorepo (package boundaries, make targets, checks)
- **multica-icons** — draw glyphs for `@multica/ui/icons`

Claude Code and Codex can install the same plugin from this repository's marketplaces.
They are supported adapters, not the product surface.

## Install from the marketplace

Claude Code:

```sh
claude plugin marketplace add multica-ai/multica
claude plugin install multica@multica
```

Codex: add `multica-ai/multica` as a marketplace and enable `multica@multica`.

Generic agents that read `.agents/plugins/marketplace.json` resolve the local
plugin at `plugins/multica`.
