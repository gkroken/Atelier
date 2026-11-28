# Idle detection — proposal (spine #5)

**Status:** proposal, 2026-11-28. Answers atelier-acb6372-N1 before any idle timer is
built. It refines decision D1 in `product-design.md` (traffic **and** CPU, 4 h default),
which the user approved. Nothing here is implemented yet.

## Why this needs care

Idle suspension stops running code (ADR-0010). The two ways it can go wrong are not
equally bad:

- **Suspending a session that was working** loses the user's work: an overnight model
  fit, a long download, an R session's memory. The user can't get it back.
- **Not suspending an idle session** costs memory until the next check, or until the
  user or an admin suspends it.

So every rule below leans towards "busy" when it is unsure. Freeing memory is the goal;
it never comes at the cost of losing work.

## The rule

A running session is **idle** when, for the whole idle timeout (default 4 h,
`atelier.yaml`), all three signals below said "quiet". Atelier then runs the IDE's save
step and suspends the session (the same Suspend as the button). Any one signal saying
"busy" restarts the clock.

| Signal | Busy when | Measured |
|---|---|---|
| **User activity** | the proxy carried a request from a browser that the IDE definition doesn't mark as background, or websocket data from the browser above the definition's keepalive level | per minute, in the proxy |
| **CPU** | the container's CPU use averaged over a 5-minute window is at or above 5 % of its CPU limit | every minute, from the backend |
| **The save step** | the IDE's save step fails when the timer runs out | once, at suspend |

### User activity: what counts

A tab left open is not the same as a person working. An open IDE tab keeps polling or
holds a websocket with heartbeats. If that counted as activity, a tab forgotten over a
weekend would keep the session from ever suspending (the second half of N1).

- **HTTP requests** count unless their path matches the definition's `Background`
  patterns: the IDE's own polling endpoints (RStudio's event long-poll, JupyterLab's
  kernel and session status polls). These lists live in the IDE definitions
  (ADR-0008), not in the proxy.
- **Websockets** (code-server, Jupyter kernels): the proxy counts bytes from the browser
  per minute. Above the definition's `KeepaliveBytes` level is activity; heartbeats are
  below it. Server-to-browser data never counts: output from a running job shows up as
  CPU instead.
- These levels are set from measurement, not guessed (see "Validation"). Until they
  are measured for an IDE, its idle timer stays off.

Consequence, stated plainly: someone who reads a long notebook without touching
anything for 4 h, while nothing runs, gets suspended. That is intended. They resume in
about the time a start takes, with their files and, for RStudio, their R state.

### CPU: relative to what

- **The session's own CPU limit**, not one core and not the host. A 4-core session using
  one full core is at 25 %: busy. A session with no limit is measured against the
  host's core count.
- **Averaged over 5 minutes**, from the container's cumulative CPU time read once a
  minute, so a single burst or a single quiet minute doesn't decide.
- **5 %** of a 1-core session is 50 ms of CPU each second. Measure the background CPU of
  an idle RStudio, code-server and JupyterLab before switching the timer on, and raise
  the threshold for an IDE whose idle load is near it.

### The save step as a busy signal

For RStudio, the save step (`rstudio-server suspend-all`, then waiting for `rsession`
to exit) fails while R is still running code. An idle suspend whose save step fails is
**not** carried out. The session stays running, the clock restarts, and a log line and
audit event say why. This matches what a user-requested suspend does since
atelier-0740cf8-N1: a failed save never ends in a stop.

To verify live before relying on it: that `suspend-all` really refuses or waits on a busy
R session (RStudio also has `force-suspend-all`, which suggests it does).

## What this still misses, and what covers it

**A job that waits without using CPU**: a query running on a remote database, a
download from a slow server, a `Sys.sleep()` loop polling for a file. It looks idle
on every signal except, for RStudio, the save step. Counting the container's own network
traffic doesn't separate this from noise.

- For **RStudio**, the save step catches most of these: R is busy while it waits.
- For **code-server and JupyterLab**, a terminal or a kernel waiting on I/O is invisible.
- **Cover:** a per-session **Keep running** option (the user's choice, shown on the
  session row), which skips idle suspension until a cap (default 7 days,
  `atelier.yaml`) or until the user turns it off. Admin and cap-driven actions still
  apply. The suspend confirmation copy says what idle suspension does to running code.

## Where it lives

- The **proxy** records the last user-activity time per session (in memory: a restart
  restarts every clock, which errs towards "busy").
- The **launcher** owns the idle loop: once a minute, read CPU from the backend
  (`Backend.Stats`, the Docker stats one-shot, behind ADR-0003), decide, suspend.
- **Definitions** gain `Background []string` (path patterns), `KeepaliveBytes int`, and
  an `IdleSuspend bool` that stays false until that IDE has passed validation.
- **Audit:** `session_suspend` gains detail `by: idle | user | admin`, and a new
  `session_idle_skipped` records a suspend not done, and why (save step failed).
- The UI shows "Suspends after 4 h idle" and, on details, the time it would suspend
  (ui-spec), computed from the same clock.

## Validation, before the timer is switched on for an IDE

Live tests with each IDE image and a real headless browser (Chromium in a container),
each run long enough to cover several windows with a short test timeout:

1. **Tab open, nothing running**: suspends. Measures the IDE's background traffic and
   CPU, and so sets `Background`, `KeepaliveBytes` and the CPU threshold.
2. **Tab closed, nothing running**: suspends.
3. **Tab closed, CPU job running** (an R loop, a Python loop): never suspends.
4. **Tab closed, R waiting** (`Sys.sleep`, a blocked read): RStudio doesn't suspend (the
   save step refuses); the result for the others is recorded as the known gap.
5. **Typing in the editor every few minutes**: never suspends.
6. **Keep running on**: never suspends until the cap.

## Decisions taken in this proposal (for the product)

- Background polling and heartbeats don't count as activity. The alternative, counting
  all traffic, would make idle suspension useless for anyone who leaves tabs open.
- A failed save step means busy, for idle as for the button.
- CPU is measured against the session's limit, over 5-minute windows.
- The idle timer is off for each IDE until its validation passes.
- A per-session Keep running option with a cap covers jobs that wait without CPU.
  This is new: the UI spec gets it in spine #4.
