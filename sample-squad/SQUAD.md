---
name: Engineering Delivery
description: Full-stack engineering squad with independent peer review and human approval gate.
mode: direct
avatar: emoji:⚡
members:
  - agent: ./agents/xeon.md
    handle: xeon
    role: Squad Leader
    leader: true
  - agent: ./agents/lambda.md
    handle: lambda
    role: Principal Engineer
  - agent: ./agents/emacs.md
    handle: emacs
    role: Principal Reviewer
  - human: decision-maker
    role: Decision Maker
---

## Delivery Workflow

1. @xeon scopes incoming issues and routes implementation to @lambda.
2. @lambda delivers a clean PR with tests and hands off directly to @emacs for independent review.
3. @emacs verifies scope, safety, and simplicity. Request Changes loops directly back to @lambda; Approved PRs escalate to @decision-maker for merge sign-off.
4. Never merge or deploy without explicit approval from @decision-maker.
