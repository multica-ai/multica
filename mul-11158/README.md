# CLI daemon restart on the Runtimes page

UI evidence for [PR #13145](https://github.com/multica-ai/multica/pull/13145) at `c4ad0f27b89e97200acabe6bda88c7d21a24c2ea`. The previous page comes from `9601b3e66`. The shared page rendered in Chromium against isolated query data with a simulated restart API. No user content or live services were used.

| File | Viewport in CSS pixels | Theme | Reproduction |
| --- | --- | --- | --- |
| before.png | 1080 × 545 | Light | As owner, open the machine detail page with two active tasks on the previous version. |
| after.png | 1080 × 545 | Light | Open the same machine with a single capable CLI process connected. |
| confirm.png | 1080 × 545 | Light | Choose Restart CLI. Check the active task count, profile, PID and impact on other workspaces. |
| restart-queue.gif | 820 × 506 | Light | Choose Restart when idle, wait for the queued state, then cancel. Recorded region is 808 × 412 at 2×. |
| registration.png | 1080 × 545 | Light | Check an unconfirmed operation and open Restart details after the new process reports a command fallback. |
| terminal.png | 1080 × 545 | Dark | Open an offline machine, choose Restart in terminal, enter the named profile `work` and view commands. |
| mobile-width.png | 375 × 700 | Light | Confirm the busy process with Simplified Chinese selected. |

[Frame-by-frame samples](./report.json) use the repository's motion sampler and checks with the sign-in bootstrap replaced by the fixture. Sampling and recording are separate passes. The status area and the section underneath it move together. With reduced motion they both finish in a single frame.
