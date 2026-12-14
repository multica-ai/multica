# Java server handoff

## Goal
Move the complete HTTP server, realtime protocols and background workers to Java 21 and Spring Boot 3.3.
Keep the CLI, daemon executable, migration runner and standalone tools in Go.

## Decisions
Use Maven in `server/java` and the existing PostgreSQL schema. Keep the Go router and workers as the default.
Compare each group with Go before routing traffic. Send each mutation to one writer. Keep optional extension code in `server/ee`.

## State
Branch `feature/java21-server` contains the incremental port. See [the module guide](README.md) for routes, settings and rollback.
Go entry points are [the router](../cmd/server/router.go) and [the signed adapter](../internal/handler/java_backend.go).
Java starts in [ServerApplication](src/main/java/ai/multica/server/ServerApplication.java).
Spring maps 134 of 708 Go method and path pairs, counting four OPTIONS routes, six extension routes and three self-hosted usage routes.
Only 23 reads and two preference writes support delegation. Direct Java routes remain under comparison.
Authentication, task credentials, workspace checks, documents, catalogs, inbox and project APIs have partial coverage.
Live collaboration, event delivery and worker side effects still require Go.

## Next steps
Run both Maven profiles and [the HTTP comparisons](../cmd/server/java_backend_test.go) against isolated services as described in the guide.
Check task participants, hidden projects, guest access, transaction rollback and delivery after commit for each new route.
Continue with issue reads and mutations, comments, project changes, private event delivery and WebSocket consumers.
Cover integrations, storage, identity providers, daemon protocols and the remaining workers before changing the default server.
Verify client compatibility, concurrency, recovery and single ownership of background jobs before cutover.
