# Idle detection (spine #5)

**Status:** accepted 2026-11-28. Answers atelier-acb6372-N1 before any idle timer is
built, and replaces decision D1 in `product-design.md` where they differ: the CPU
threshold is absolute (see "CPU"), and an open tab alone doesn't keep a session awake.
The user approved that second change on 2026-11-28 (it had reversed part of D1,
atelier-048bd16-N1); D1 now points here.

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
| **CPU** | the container's CPU use averaged over a 5-minute window is at or above 0.05 cores (5 % of one core), whatever its limit or the host's size | every minute, from the backend |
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

### CPU: an absolute amount, not a share

- **Busy at 0.05 cores or more**, that is 50 ms of CPU each second, averaged over the
  window. Not a percentage of the session's limit or of the host: either would make the
  bar for "busy" rise with the machine. Sessions have no CPU limit until spine #6, so a
  share of the host would put a single-threaded job using one full core at 1/32 ≈ 3 %
  on a 32-core server: "quiet", and suspended (atelier-0369a0a-F1). An absolute
  threshold treats a one-core job as busy on any host and under any profile.
- **Averaged over 5 minutes**, from the container's cumulative CPU time read once a
  minute, so a single burst or a single quiet minute doesn't decide.
- Measure the background CPU of an idle RStudio, code-server and JupyterLab before
  switching the timer on. Raise the threshold for an IDE whose idle load is near it,
  never above what one busy thread uses.
- Reading it cheaply: the cumulative CPU time is all the average needs. Read it with
  Docker's single-sample stats (`stream=false&one-shot=true`; the default samples twice,
  1-2 s per container) or from the container's cgroup `cpu.stat`, through the backend,
  for all sessions concurrently with a bound (atelier-0369a0a-N2).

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
- For **JupyterLab**, its BusyCheck does the same: a kernel waiting is not idle, a
  terminal command waiting is a process under the shell, and a detached job is a
  second child of the init.
- For **code-server**, typing into a program running in a terminal (a Python prompt, a
  REPL other than R) is invisible to the activity extension: VS Code reports terminal
  commands, not keystrokes. R is covered by the image's R hook (below); the rest by
  the CPU rule and Keep running.
- **Cover:** a per-session **Keep running** option (the user's choice, shown on the
  session row), which skips idle suspension until a cap (default 7 days,
  `atelier.yaml`) or until the user turns it off. Admin and cap-driven actions still
  apply. The suspend confirmation copy says what idle suspension does to running code.
  Built 2026-11-29 (migration 0007, `sessions.keep_running_until`;
  `limits.keepRunningMax`, default 168h, "never" doesn't offer it). It's offered only
  where the idle timer would suspend the session; the row's menu turns it on for the
  whole period or off again, and the row (and the admin details) says until when.
  When it ends, the idle clock starts from its end, so a session isn't suspended the
  moment it runs out. TestKeepRunning, TestKeepRunningOnTheRow, scripts/browser-check.sh.

## The cap on programs left running

The other side of the BusyCheck: a program left open in a terminal (a Python prompt,
vim, a forgotten `sleep`) makes it say "still working" forever, so the session never
idle-suspends (atelier-39e7eb2-N2). The user chose a fixed cap (2026-11-29):

- The timer keeps, beside its busy clock, the last time the session was **used**:
  input (the InputCheck, or for other IDEs requests outside Background), a start or
  resume, or Keep running. CPU and the BusyCheck don't move it.
- When the BusyCheck says "still working" and the session hasn't been used for
  `programCap` (3) idle timeouts, 12 h with the default, the timer suspends it anyway,
  without the BusyCheck. The Suspend step still runs: R's state is saved (RStudio, and
  the VS Code site image), and if the save refuses, the session keeps running.
- Sessions busy on CPU never reach the BusyCheck, so they are never capped. Keep
  running holds the cap off for as long as it is on, and the count starts from its end.
- It is stored as its own reason, `idle-program` (migration 0008). The row says
  "Suspended … after a long time unused; a program left running in it was stopped",
  and the timeline says for how long ("unused" in the audit record).
- What it stops besides forgotten programs (atelier-39dfeab-N2): a job left running
  on purpose that waits rather than computes (a remote SQL query, a slow download, a
  script polling a cluster queue, a notebook cell awaiting a remote result) uses
  under busyCores and gets no input, so it too is stopped after the cap, where before
  it ran for ever. Keep running is the way to protect it, and its button's hint says
  so. The user chose the cap having been told that anything else running is
  stopped (2026-11-29).
- Blind spot: in VS Code, typing into a program in a terminal isn't seen as use
  (above). Someone typing only into one terminal program for 12 h, without switching
  editor, terminal or window, would be capped. R is covered by its own hook.

TestIdleProgramCap, TestIdleProgramCapUse, TestSessionsSuspendReasons, TestTimelineText.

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
   save step refuses); the result for the others is recorded as the known gap. Then let
   the job finish and check that rserver kept no pending suspend from the refused
   step: the R session must not suspend itself to disk later while the container is
   up, which would drop its connections and external pointers (atelier-0369a0a-N1).
   If it does, the save step must cancel the request when it gives up.
5. **Typing in the editor every few minutes**: never suspends.
6. **Keep running on**: never suspends until the cap (TestKeepRunning).
7. **A single-threaded job on a big host**: one core busy on a host with more than 20
   cores, tab closed: never suspends. A unit test also checks that the busy decision
   doesn't depend on the host's core count or the session's limit (atelier-0369a0a-F1).

### Measured, 2026-11-29 (spine #5b)

Ten minutes idle with the tab open in headless Chromium, then three minutes of light
typing; a 1-CPU profile; rocker/rstudio:4.5, codercom/code-server:4.145.2,
quay.io/jupyter/minimal-notebook:lab-4.6.5.

| IDE | Idle requests (per 10 min) | Websocket from the browser | Idle CPU | Result |
|---|---|---|---|---|
| RStudio | `POST /events/get_events` ×60, `/auth-update-credentials` ×1 | none | 0.003 cores | **on** |
| VS Code | none | ~5.2 KB/min, spikes to 12 KB | 0.021 cores | **on** (2026-11-29), by the activity extension, not traffic |
| JupyterLab | `/api/contents`, `/api/kernels`, `/api/sessions`, `/api/terminals`, `/lab/api/workspaces` (GET and PUT) every 10 s; `/api/me`, `/api/kernelspecs` each minute | pongs only: 6 bytes per kernel websocket every 30 s | 0.047 cores, all from the image's HEALTHCHECK (now off; see below) | **on** (2026-11-29) |

- **RStudio** is on: `Background` is its event long-poll and its credential refresh;
  everything a user does is an `/rpc/` call or a terminal websocket, and any terminal
  data counts (`KeepaliveBytes` 0). `TestLiveRStudioIdle` covers items 2-4 above
  with the timing shrunk: a quiet session suspends through the save step, an R loop on
  one core never does, and R waiting in `Sys.sleep` makes the save step refuse.
  **Found (atelier-0369a0a-N1):** rserver keeps the refused request, and once R is
  idle it suspends the R session to disk on its own, inside the running container.
  RStudio has no way to withdraw the request and no reliable busy flag to check before
  asking (`properites/executing` stays "1" after R finishes). Accepted: this is what
  RStudio's own idle timeout (`session-timeout-minutes`, documented default 120,
  suspending) does anyway; the workspace is saved and the next page load restores it,
  which the live test checks; what is lost is live connections, as with any suspend.
  The manual Suspend button behaves the same when R is busy.
- **VS Code** is on (2026-11-29), but not from its traffic. Its browser sends protocol
  acknowledgements whenever the server talks, so one typed terminal command a minute
  (6.2-6.4 KB) can't be told from idle noise without reading VS Code's protocol in the
  proxy (ADR-0008). Instead, as Posit Workbench does for VS Code, an extension inside
  the IDE reports real input:
  - **The Atelier activity extension** (`internal/ide/codeserver_activity/`, embedded
    in the binary) is written by the definition (`Definition.Files`) into code-server's
    built-in extensions before the container starts: never the home folder (ADR-0006),
    the same version in every session, and users can't uninstall it. It declares
    untrusted-workspace support (it only listens), so it runs in Restricted Mode too.
    It writes the Unix time to `/tmp/atelier-activity`, at most every 10 s, on: cursor
    moves from the keyboard, mouse or a command (not from an extension or a reload);
    the tab regaining focus; switching editors, notebooks or terminals; a terminal's
    first keystroke and every command run (shell integration); starting a debug
    session or a task; and when a browser connects. A background job rewriting an open
    file changes the document, not the selection, and doesn't count.
  - **The R hook** (`images/code-server/atelier-activity.R`, in the site image's
    `Rprofile.site`): in interactive R only, a task callback writes the same file
    after each top-level command, so working only in krarkode's Ark console (a
    terminal the extension can't see into) counts. `Rscript` doesn't.
  - **The Python hook** (`images/code-server/atelier-ipython.py`, installed as
    `/etc/ipython/ipython_kernel_config.py`, which every IPython kernel reads, also a
    `.venv`'s): the same after each cell, in kernels krarkode's Console started (they
    have `ARK_CONNECTION_FILE` set). Kernels Quarto renders with don't count.
  - **`InputCheck`** (a definition field): for an IDE that sets it, the proxy's
    activity doesn't count. When the idle timer would suspend the session (timeout
    reached, CPU quiet), it runs the check in the container, which prints the time
    in the file; the idle clock moves to it, and the session is suspended only if
    that, too, is a whole timeout ago. No file yet (with the extension installed)
    while the proxy has seen no traffic for the session since it started or
    resumed means nobody has opened it: the clock stays at the session's start, so
    an unopened session suspends a timeout after it started (atelier-39e7eb2-N1).
    No file although the proxy has seen the session means the extension isn't
    working (a site image that moved code-server, a crashed extension host), which
    is a failure, never "unused" (atelier-1f4193e-F1). A check that fails
    otherwise (anything but a number, an error, a backend that can't run it, no
    extension in an adopted older session) never suspends: the skip is recorded
    ("input check failed") and the clock starts again. It runs only for
    sessions already due, so about once per timeout per session.
  - **`BusyCheck`**: still working while a command runs in a VS Code terminal, a job
    detached from one (adopted by the init), or a tmux pane runs a program;
    krarkode's R console and its idle kernel (tmux session `krarkode-ark`) don't
    count, R running a program of its own does.
  - No save step is needed: VS Code's hot exit already keeps unsaved editors through
    a suspend (smoke check).
  Checked in Chromium through Atelier with `codercom/code-server:4.145.2` and the
  `images/code-server` image: the time is set when the tab opens and stays put while
  it sits open untouched; typing moves it; a command typed only at the R prompt moves
  it; `sleep 30` in a terminal is busy and Ctrl+C makes it idle again; an open,
  idle Ark console isn't busy. `TestInputCheckDecidesIdle` and
  `TestInputCheckFailureKeepsRunning` cover the timer.
- **JupyterLab** is on (2026-11-29), with three pieces it needed:
  - **Method-aware `Background`.** The tab polls with GET under the same
    `/api/contents/` paths it saves to with PUT and POST, so its entries are
    `"GET /api/contents"` and the like. Saving, creating, running a cell or typing in
    a terminal counts; opening and reading a file without changing it doesn't.
  - **Control frames don't count.** Jupyter Server pings every websocket every 30 s
    and the browser's 6-byte pongs were the only frames an idle tab sent (three tabs,
    each with a notebook and a kernel, measured through a byte-counting relay). The
    proxy now counts websocket data frames only, so `KeepaliveBytes` is 0 however many
    notebooks are open.
  - **`BusyCheck`** instead of a save step: kernel memory can't be saved, so there
    is nothing to save, but an idle suspend is skipped while a kernel is not idle
    (a cell running, even one waiting on I/O), a process runs under a kernel or a
    terminal shell, or a job detached from a closed terminal survives (adopted by the
    container's init: anything besides the server under PID 1). It needs curl,
    python3 and pgrep in the image; without them every check fails, so the session
    never idle-suspends (busy, the safe way), and the launcher logs the exit code
    (127: a command missing). Admins publishing their own Jupyter image (ADR-0014)
    keep those three. The Suspend button doesn't run it: the user has been told what
    is lost (no `SuspendKeeps`). An idle kernel's variables are lost by an idle
    suspend, as with JupyterHub's culler; the notebooks are files, autosaved every
    2 minutes while edited.
  `TestLiveJupyterLabIdle`, with the timing shrunk: a cell in `time.sleep` and a
  `sleep` in the terminal are each skipped as still working; with the tab polling
  and pongs answering the server's pings, the session suspends a whole timeout after
  the last keystroke. Jupyter Server's own `last_activity` (`/api/status`) was no
  route: the tab's polling moves it.
- **Image healthchecks** (2026-11-29). The 0.047 cores measured for JupyterLab were not
  the tab or the server: the docker-stacks image's HEALTHCHECK runs a Python script every
  3 s. The jupyter-lab process itself used 0.0003 cores; the container with the check off
  used 0.00002. Session containers now turn every image's healthcheck off (Atelier checks
  the IDE through the definition's Health), which also saves that CPU on every running
  Jupyter session. TestLiveImageHealthcheckOff.

## Decisions taken in this proposal (for the product)

- Background polling and heartbeats don't count as activity (approved by the user,
  2026-11-28). The alternative, counting
  all traffic, would make idle suspension useless for anyone who leaves tabs open.
- A failed save step means busy, for idle as for the button.
- CPU is an absolute amount, busy at 0.05 cores, over 5-minute windows: not a share of
  the limit or host (atelier-0369a0a-F1).
- The idle timer is off for each IDE until its validation passes.
- A per-session Keep running option with a cap covers jobs that wait without CPU.
  This is new: the UI spec gets it in spine #4.
