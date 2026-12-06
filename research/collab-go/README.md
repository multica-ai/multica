# Go collab service: proof of concept (MUL-10675)

Research code, not production code. It answers three questions about
replacing `apps/collab` (Node, Hocuspocus) with a Go service:

1. Can a Go server speak to the editor's existing client (`@hocuspocus/provider`
   4.x, several documents on one socket, ticket auth, epoch reset, token
   renewal) with no client change?
2. Can the Markdown <-> Yjs conversion stay byte-identical to the editor's?
3. Does it stop one heavy document from slowing every other document?

## Design

```
browser ──ws──▶ Go service (cmd/collab)
                 ├─ Hocuspocus wire protocol, auth, awareness   (Go)
                 ├─ one Yjs document per live doc, own lock      (github.com/Deln0r/ygo)
                 ├─ persistence to the Go API internal endpoints (Go, same API as apps/collab)
                 └─ codec worker pool ──stdio──▶ N × node bench/codec-worker.ts
                                                  (packages/views/editor/schema/codec.ts, unchanged)
```

- Every codec call carries the document's Yjs state and returns Markdown
  and/or a Yjs update relative to that state. Workers keep nothing between
  calls, so any worker serves any document, a slow conversion occupies one
  worker instead of the sync loop, and a hung worker is killed and replaced.
- Updates computed by a worker are applied to the live document like a
  client's update (CRDT merge); edits that arrive meanwhile are kept.
- Worker edits reuse the room's Yjs client id, so server writes do not add a
  state-vector entry each.
- Only ygo's CRDT core and wire encoders are used. The session layer is our
  own, because ygo's bundled server loads documents under a server-wide lock
  and has no hooks for per-connection close reasons, token requests or
  awareness filtering.

## Layout

| Path | What |
| --- | --- |
| `cmd/collab` | The Go service |
| `cmd/mockapi` | Stand-in for the Go API's `/internal/collab/*` endpoints, shared by both services |
| `cmd/ytools` | ygo segment benchmark (`bench`) and Yjs tree dump (`tree`) |
| `cmd/ytree-reearth` | The same tree dump with `github.com/reearth/ygo` |
| `cmd/gmparity` | goldmark (Go Markdown) vs the editor codec, byte for byte |
| `scripts/*.sh` | Runners (build, start mock API and a service, run a check, stop) |
| `../../apps/collab/bench/` | Node side: fixtures, codec worker, interop/switch/load drivers, segment benchmark, corpus |

## Reproduce

Prerequisites: Go 1.26+, Node 22+, `pnpm install` at the repository root.
All commands run from `research/collab-go`.

```bash
# 1. Interop: the editor's client library against each service (11 checks).
./scripts/interop.sh node
./scripts/interop.sh go

# 2. Switching: one doc edited under Go, then Node, then Go, with the same
#    open editor copy and stored state. No conversion, no epoch reset.
./scripts/switch.sh

# 3. Sync latency of 20 ordinary docs (10 edits/s each) with and without an
#    agent rewriting a 64K raw-HTML doc. Results in apps/collab/bench/out/load-results.jsonl.
./scripts/load.sh 30 "node go" "none write5s write"

# 4. Segment costs.
(cd ../../apps/collab && node --import tsx bench/segments.ts 10)       # Node: Yjs + codec
go build -o bin/ytools ./cmd/ytools && ./bin/ytools bench ../../apps/collab/bench/out/fixtures.json
COLLAB_SECRET=x MULTICA_API_URL=http://x COLLAB_CODEC_DIR=../../apps/collab \
  COLLAB_CODEC_BENCH=../../apps/collab/bench/out/fixtures.json go run ./cmd/collab   # codec via the pool

# 5. Conversion fidelity on a corpus of real Markdown (docs site + READMEs).
(cd ../../apps/collab && node --import tsx bench/corpus.ts bench/out/corpus.json)
go build -o bin/ytools ./cmd/ytools && ./bin/ytools tree ../../apps/collab/bench/out/corpus.json > ../../apps/collab/bench/out/go-tree.json
(cd ../../apps/collab && node --import tsx bench/ytree.ts bench/out/corpus.json bench/out/go-tree.json)
go run ./cmd/gmparity ../../apps/collab/bench/out/corpus.json
```

Ports 18095 (service) and 18096 (mock API) must be free. Logs go to
`apps/collab/bench/out/`.

## Not covered

Read-only SyncStep2 acknowledgement is simplified, stale awareness states are
not swept, Stateless messages are ignored, there are no metrics, and only the
11 interop checks run (apps/collab has 49 tests). One replica only.
