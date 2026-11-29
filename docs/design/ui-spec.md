# UI specification

**Status:** draft for review (2026-11-28). Implementation-oriented, framework-neutral.
Product behaviour, the persistence table and the decisions D1–D10 referred to below are in
[`product-design.md`](product-design.md); this document assumes the recommendations
there. Mockups made from [`claude-design-prompt.md`](claude-design-prompt.md) are
proposals for review, not approved designs.

Contents: [1 Principles](#1-principles) · [2 Visual direction](#2-visual-direction) ·
[3 Components](#3-components) · [4 Cross-cutting behaviour](#4-cross-cutting-behaviour) ·
[5 User screens](#5-user-screens) · [6 Administrator screens](#6-administrator-screens) ·
[7 Wording](#7-wording)

---

## 1. Principles

1. **The session dashboard is the product.** Everything else is a dialog off it or an
   admin page. A user should rarely need anything but the dashboard and their IDE tabs.
2. **State is always visible and always in words.** Every session shows its state as text
   with an icon; colour is reinforcement, never the only signal.
3. **Say what will happen to people's work.** Confirmations name the IDE-specific
   consequences (product-design §7). Never claim more persistence than is proven.
4. **No infrastructure words on the user side.** Not "container", "pod", "digest",
   "cgroup", "OOM", "health check". Admin pages may show image references and digests
   where they help, labelled plainly.
5. **Calm by default.** No charts, no gauges, no counters that do not lead to an action.
   The one number on the user side that earns its place is "3 of 4 running" (the cap).
6. **Configuration is visibly read-only.** Config-owned objects carry a *Config* badge and
   say where to change them. No edit controls, not even disabled ones.
7. **Works without JavaScript, better with it.** Every action is a form POST on the main
   host with a server-rendered result (as built today); scripts add live status, dialogs
   and in-place updates. No frontend framework is chosen here.

## 2. Visual direction

**Feel:** a quiet, well-lit workroom. Paper-like neutral surfaces, ink-coloured text, one
calm accent. Dense enough for people with ten sessions, never cramped. Closer to a good
library catalogue than to a cloud console.

**Colour tokens** (names are binding; values are a starting point, to be checked for
contrast):

| Token | Light | Use |
|---|---|---|
| `surface` | `#FAF9F7` | page background |
| `surface-raised` | `#FFFFFF` | rows, dialogs, panels |
| `border` | `#E3E0DA` | dividers, inputs |
| `text` | `#1F2328` | body |
| `text-muted` | `#5B6169` | metadata (≥ 4.5:1 on `surface`) |
| `accent` | `#2F5D62` (deep teal) | primary buttons, links, focus ring |
| `status-running` | `#2E7D4F` | running dot/icon |
| `status-busy` | `#8A6D1A` | starting, resuming, suspending, quitting, pulling |
| `status-suspended` | `#5B6169` | suspended (neutral, not alarming) |
| `status-problem` | `#B3261E` | failed, ended by admin, pull failed |
| `config` | `#4A4A8A` on `#EEEEF7` | *Config* badge |

A dark theme follows the same tokens (`prefers-color-scheme`), optional for v1.

**Type:** the system UI stack (`system-ui, -apple-system, "Segoe UI", Roboto, sans-serif`)
at 15 px base, 1.45 line height; tabular numerals for resource values and times; a
monospace stack only for image references, paths and log output. Sizes: 24 (page title),
18 (section), 15 (body), 13 (metadata, badges).

**Space and shape:** 4 px grid; 8 px radius on panels and dialogs, 6 px on buttons and
inputs; 1 px borders over shadows (one soft shadow for dialogs and menus). Content width up
to 1120 px on user pages, 1360 px on admin tables.

**IDE marks:** neutral monogram tiles (`R` for RStudio, `{ }` for VS Code, `J` for
JupyterLab) in a muted tint per IDE, always with the IDE name in text. Do not use the
vendors' logos (trademarks; and they shout).

**Motion:** 150 ms fades for dialogs and row changes; a subtle pulse on busy states.
All motion off under `prefers-reduced-motion`.

## 3. Components

| Component | Notes |
|---|---|
| **TopBar** | Product name (link to `/`), *Sessions*, *Administration* (admins only), UserMenu. 56 px. |
| **UserMenu** | Name (canonical account name), "Signed in with password" or "with *Example ID*", *Sign out*, footnote "Your sessions keep running." |
| **AdminTabs** | *Sessions · Images · Profiles & access*. `aria-current="page"` on the active one. |
| **StatusBadge** | Icon + text: ● Running, ◐ Starting/Resuming/Suspending/Quitting (animated unless reduced motion), ❚❚ Suspended, ⚠ Failed / Ended by admin / Pull failed, ✓ Ready, ⟳ Pulling, ⌀ Retired. Text always present. |
| **SessionRow** | Dashboard unit; see §5.2. |
| **IdeTile** | Monogram + IDE name. |
| **Button** | Primary (accent fill), secondary (outline), quiet (text), danger (red outline; red fill only in a confirm dialog's confirm button). Busy state: spinner + verb ("Suspending…"), disabled, width kept. |
| **MenuButton** | "⋯ More actions for *name*". WAI-ARIA menu button pattern. |
| **Dialog** | Modal, focus-trapped, labelled by its title, `Esc` closes unless an action is running. Full-screen sheet below 640 px. |
| **ConfirmDialog** | Title as a question, consequence list, one safe and one committing button; committing button names the action ("Quit session"), never "OK". |
| **Notice** | Inline, persistent message in a page or row: info, success, warning, problem. Has an optional action and "Show details" disclosure. |
| **Toast** | Short confirmation after a completed action (5 s, pausable on hover/focus, announced via the live region). Never the only place an error appears. |
| **EmptyState** | Short heading, one sentence, one primary action. No illustrations beyond a small line icon. |
| **ConfigBadge** | "Config" pill with tooltip and accessible description: "Managed in atelier.yaml". |
| **ConfigSource** | Line under admin page titles: "From `/etc/atelier/atelier.yaml`, loaded 28 Nov 2026 09:12 · revision `3f9a1c2`". |
| **DataTable** | Sortable headers (`aria-sort`), sticky header, row link to details, filter bar above, pagination (50 per page) below. Numeric columns right-aligned. |
| **FilterBar** | Search box + chips for state, IDE, image, profile, user. Filters reflected in the URL. |
| **ResourceText** | "1.2 of 4 CPUs · 9.8 of 16 GB". No bars on the user side; admin side may add a thin bar with the text always present. |
| **Timeline** | Admin session events, newest first, time + sentence ("Suspended after 4 h idle"). |
| **Disclosure** | "Show technical details" → monospace block, copy button, max 50 lines, scrollable. |
| **Skeleton** | Grey row placeholders for first load only; never for refreshes. |

## 4. Cross-cutting behaviour

### 4.1 Live updates

- The dashboard, gateway and admin sessions page reflect state changes within 5 s
  without a reload (mechanism open: polling a JSON endpoint is enough; server-sent
  events allowed). Refreshing pauses while the tab is hidden and resumes on focus.
- Updates change rows in place; they never reorder rows under the pointer or steal
  focus. If a row the user has focused disappears (quit elsewhere), focus moves to the
  next row, or the section heading.
- Status changes are announced through one polite live region, coalesced: at most one
  announcement per 2 s ("Cohort survival models is running.").

### 4.2 Slow operations

| Elapsed | Behaviour |
|---|---|
| 0 s | Control shows busy verb; other actions on that session disabled; the rest of the page usable |
| 10 s | Add "Still working…" under the row |
| Start/resume 20 s | Gateway: "Taking longer than usual. This can happen when the server is busy." |
| Start/resume 60 s (built health timeout) | Fails with the timeout reason (§5.5) |
| Suspend/quit 60 s | Row notice: "This is taking unusually long. It will finish on its own; you can leave this page." (Quit continues server-side even if the browser goes, as built.) |

A double-click or a repeated POST for the same action is idempotent: the second request
returns the current state, not an error.

### 4.3 Errors and permission

- **Signed out / expired:** any main-host page redirects to `/signin` with `next`
  preserved for `/open/<id>` (built). A background status request that finds the sign-in
  expired shows a page-level notice: "Your sign-in has expired. Sign in again to continue.
  Your sessions are still running." with *Sign in*.
- **Not an administrator:** `/admin/*` returns 403 with a plain page: "Administration is
  for Atelier administrators. If you need access, ask Research IT." and a link back. The
  *Administration* link is not shown to non-admins.
- **Not found / someone else's session:** identical 404 page: "We couldn't find that
  session. It may have ended, or the link may be wrong." + *Back to your sessions*.
- **Server unreachable** (status requests failing): a slim banner under the TopBar: "Can't
  reach Atelier. Retrying…"; the last known states stay, marked "as of 10:42".
- **Database or Docker unavailable:** actions fail with "Atelier can't do that right now.
  Try again in a minute; if it keeps happening, contact Research IT." Admin pages add the
  technical reason in a disclosure.

### 4.4 Responsive (desktop-first)

| Width | Layout |
|---|---|
| ≥ 1200 px | As specified |
| 768–1199 px | Dashboard rows drop the folder from the metadata line (still in details); admin table hides *Last active* and *Image digest*, keeps the rest |
| < 768 px | Dashboard rows stack (name and status on line 1, metadata line 2, primary button full width, actions in the menu). Dialogs become full-screen sheets. Admin tables become lists of cards (owner + name, status, memory, age). TopBar collapses *Sessions*/*Administration* into a menu. |

Using an IDE on a phone is not a goal; checking, suspending and quitting from one is.

### 4.5 Keyboard, focus and accessibility

Target WCAG 2.2 AA.

- Every action reachable by keyboard, in visual order. Visible focus ring (2 px `accent`,
  2 px offset) on everything focusable.
- Skip link "Skip to sessions" / "Skip to main content".
- Dialogs: focus moves to the first field (New Session) or to the safe button
  (confirmations); `Tab` is trapped; `Esc` closes; focus returns to the control that
  opened it, or to the row's primary button if that control is gone.
- Menus: `Enter`/`Space`/`↓` opens, arrows move, `Esc` closes and returns focus.
- Radio-card groups (IDE, image, profile) are real radio groups: arrow keys move, one tab
  stop per group.
- Tables: real `<table>` with `<th scope>`; sortable headers are buttons with
  `aria-sort`; row links are links on the name cell, not whole-row click handlers alone.
- Status: icon `aria-hidden`, text present; busy states set `aria-busy` on the row.
- No single-key shortcuts in v1.
- Touch targets at least 24 × 24 px (44 px on narrow layouts).
- Text resizes to 200 % without loss; nothing relies on hover alone (tooltips also on
  focus, and the information is available elsewhere).

### 4.6 Scale: many sessions, long names

- **Names:** up to 80 characters, any Unicode; trimmed; must not be empty if given.
  Rows show one line with ellipsis; the full name is in the row's accessible name, a
  tooltip, and the details. Duplicate names allowed; rows disambiguate with IDE and
  start time.
- **Unnamed sessions** get a default name: `<IDE> · <folder basename>` or
  `<IDE> · home`, e.g. "RStudio · cohort-2026".
- **Paths:** shown relative to home (`~/projects/cohort-2026`), middle-truncated
  (`~/projects/…/analysis`), full path on hover/focus.
- **Many sessions:** dashboard sections stay grouped. With more than 8 live sessions a
  search box appears above the list (filters by name, IDE, image, folder). The cap keeps
  running sessions bounded; suspended ones are not, so the *Suspended* section collapses
  to its first 5 with "Show all 14".
- **Admin with hundreds of sessions:** paginated at 50, server-side sort and filter,
  URL-addressable. Totals line above the table: "38 running · 61 suspended".

## 5. User screens

### Action availability (user)

| State | Primary | In menu | Not available |
|---|---|---|---|
| Starting / Resuming | *Starting…* (opens gateway progress) | Details | Suspend, Quit until ready (proposed; quit during start can come later) |
| Running | **Open** | Suspend, Rename, Quit, Details | Resume |
| Suspending / Quitting | busy label | Details | everything else |
| Suspended | **Resume** | Rename, Quit, Details | Open, Suspend |
| Suspended, resume failed | **Try resume again** | Quit, Details | — |
| Ended (failed / admin / removed) | **Start again** (opens dialog pre-filled) | Dismiss (hides until next sign-in; client-side) | — |

### 5.1 Sign-in (`/signin`)

**Purpose:** get a person signed in. **Primary action:** the configured sign-in method.

**Variants** (from `atelier.yaml`, built):

| Variant | Layout |
|---|---|
| Password only | User name, password, *Sign in*. Autofocus user name. |
| OIDC only | One primary button: *Sign in with Example ID*. No form. |
| Both | *Sign in with Example ID* as primary; divider "or use your user name and password"; the form below with a secondary *Sign in* button. Autofocus nothing (two equal paths); first `Tab` reaches the OIDC button. |

**Information:** product name; a one-line description ("Browser-based RStudio, VS Code and
JupyterLab"); a help line set by admins later (not in v1; leave space, show nothing).
When arriving with `next=/open/<id>` after expiry: notice "Your sign-in expired. Sign in
again to return to your session."

**States and copy** (built messages, kept):

- Missing fields: "Enter your user name and password."
- Wrong credentials or unknown account: "Wrong user name or password." (same for both:
  built, deliberate)
- Rate-limited: "Too many sign-in attempts from here. Wait a few minutes, then try again."
- Directory unavailable: "Sign-in is unavailable right now. Try again in a minute."
- OIDC: "That sign-in took too long or was already used. Start again." / "You signed in
  as *x*, but that name has no account on this server. Ask your administrator." /
  "The account *x* may not sign in here right now. Ask your administrator."
- Submitting: button shows "Signing in…" and is disabled; the field values stay.
- Development sign-in banner (built) stays as a yellow notice above the form.

**Acceptance:**
1. Each of the three variants renders only the controls for enabled methods.
2. A failed password sign-in keeps the typed user name and clears the password; focus
   moves to the error, which is linked to the form via `aria-describedby`.
3. After sign-in with `next=/open/<id>`, the user lands in that session (or its gateway
   state), not on the dashboard.
4. The page is usable by keyboard alone and at 200 % zoom.

### 5.2 Session dashboard (`/`)

**Purpose:** see and act on all of one's sessions. **Primary action:** *New session*;
per row, *Open* or *Resume*.

**Layout (desktop):**

```
┌ TopBar ─────────────────────────────────────────────────────────────────────────┐
│ Atelier    Sessions   Administration                          isolberg ▾        │
└─────────────────────────────────────────────────────────────────────────────────┘
  Your sessions                                   3 of 4 running   [ + New session ]

  [notice area: ended-by-admin, failed start, sign-in, server problems]

  Running · 3
  ┌──────────────────────────────────────────────────────────────────────────────┐
  │ [R] Cohort survival models                  ● Running        [ Open ]   ⋯    │
  │     RStudio · R 4.5 + Python 3.12 · Medium (4 CPU, 16 GB) · ~/projects/cohort│
  │     Started 09:14 · last used 2 min ago                                      │
  ├──────────────────────────────────────────────────────────────────────────────┤
  │ [{}] Registry linkage QA                    ● Running        [ Open ]   ⋯    │
  │ [R] Spatial mortality                       ◐ Starting… 4 s  [ Starting… ]   │
  └──────────────────────────────────────────────────────────────────────────────┘
  Suspended · 2
  │ [R] Thesis figures                ❚❚ Suspended 2 days ago (idle)  [ Resume ] ⋯│
  │ [J] Exploratory notebook          ❚❚ Suspended yesterday (by you) [ Resume ] ⋯│

  ▸ Recently ended · 1
  │ [R] Bayesian hierarchical fit     ⚠ Didn't start: the IDE didn't respond within │
  │                                     60 seconds.        [ Start again ]  Details │
```

**Information, in priority order per row:** name; state (with how long, and why for
suspended: "idle", "by you", "by an administrator"); primary action; IDE; image display
name; profile name with its limits; folder; started time and last used. Running rows add
"Suspends after 4 h idle" on hover/focus of the state (from D1), not as a permanent line.

**Sections:** *Running* (includes starting, resuming, suspending, quitting), *Suspended*,
*Recently ended* (collapsed by default; only sessions that ended without the user's
action in the last 24 h). Within a section: newest started first. Empty sections are
hidden, except that the whole page has an empty state.

**Header counter:** "3 of 4 running" shown always; becomes a warning-styled notice at the
cap: "You're at your limit of 4 running sessions. Suspend or quit one to start another."
*New session* stays enabled (the dialog explains; see 5.3).

**Open behaviour:** *Open* opens `/open/<id>` in a tab named `atelier-<id>`, so a second
click focuses the existing tab where the browser allows. Middle-click and "open in new
tab" work because it is a real link.

**States:**
- **Loading (first):** three skeleton rows.
- **Empty:** heading "No sessions yet", text "Start RStudio, VS Code or JupyterLab. Your
  files in your home folder are available in every session.", button *New session*.
- **Error loading:** notice "We couldn't load your sessions. Try again." + *Try again*.
- **Ended by admin** (notice at top, persists 24 h, dismissible): "An administrator ended
  *Thesis figures* at 14:02: 'Host maintenance tonight, please save your work.' Files in
  your home folder are unchanged."
- **Removed outside Atelier:** in Recently ended: "This session was removed from the
  server. Files in your home folder are unchanged."
- **Image retired** (suspended or running row): small tag "Image retired" with tooltip
  "You can keep using this session. New sessions can't use this image."
- **Image missing** (suspended row whose image is gone): primary becomes disabled
  *Resume*; row notice "This session can't resume: its image is no longer on the server.
  Quit it and start a new session. Your files are safe."

**Acceptance:**
1. With sessions in every state, each row shows the state in text and the actions in
   the availability table, and no others.
2. A session started in another browser appears within 5 s without reload.
3. Closing all tabs and signing in from another browser shows the same sessions in the
   same states.
4. At the cap the counter notice is shown; below it, it is not.
5. A name of 80 characters does not wrap the row or push the primary button off-screen at
   1280 px or 375 px.
6. With 30 suspended sessions the page shows 5 plus "Show all 30", and the search box.
7. With JavaScript off, the page lists sessions, and Open, Resume, Suspend, Quit and New
   session work through full page loads.

### 5.3 New Session dialog

**Purpose:** start a session with the right tools and size. **Primary action:** *Start
session*.

**Layout (desktop, 640 px wide):**

```
  New session                                                         ✕
  ─────────────────────────────────────────────────────────────────────
  IDE           ( R  RStudio )  ( {} VS Code )  ( J  JupyterLab )

  Image         ◉ R 4.5 + Python 3.12          Recommended for most work
                ○ R 4.5 geospatial             GDAL, PROJ, sf, terra
                ○ R 4.4 (legacy)               For projects pinned to R 4.4

  Resources     ◉ Small    2 CPUs · 8 GB
                ○ Medium   4 CPUs · 16 GB
                ○ Large    8 CPUs · 64 GB
                Need more? Ask Research IT about access to larger profiles.

  Name          [ Cohort survival models          ]  optional
  Folder        [ ~/ projects/cohort-2026          ]  optional · opens here

  ─────────────────────────────────────────────────────────────────────
  3 of 4 running                                [ Cancel ] [ Start session ]
```

**Controls and rules:**
- **IDE:** radio cards; default the last used, else RStudio. Changing IDE refilters
  images (D4) and keeps the image if it supports the new IDE.
- **Image:** only *Ready* images that provide the chosen IDE, in configuration order,
  with display name and one-line description from config. Default: last used for that
  IDE, else the first. If none is ready for this IDE: inline notice "No image for VS
  Code is available right now. Try another IDE, or ask Research IT." and *Start* disabled.
- **Resources:** only profiles granted to the user (ADR-0013), smallest first. Default:
  the last used if still granted, else the smallest. One profile → shown as text, not a
  radio. The "Need more?" line appears only if some profile exists that the user lacks
  (it does not name it).
- **Name:** optional, ≤ 80 characters, placeholder shows the default name.
- **Folder:** optional, relative to home, shown with a fixed `~/` prefix. Validated on
  submit: must exist and be a folder inside home. Errors: "There's no folder
  ~/projects/cohort-206 in your home folder." / "Choose a folder inside your home
  folder." Autocomplete of existing folders is a later enhancement.
- **Start session:** submits; the dialog closes; a new tab opens on the gateway (§5.5);
  the new row appears in *Running* as *Starting*. If the browser blocks the new tab, the
  current tab goes to the gateway instead.

**At the cap:** a notice at the top of the dialog: "You're using 4 of 4 running
sessions. Suspend or quit one to start another." *Start* is disabled; all choices remain
viewable.

**States:** loading choices (skeleton radios, ≤ 1 s normally); error loading ("We
couldn't load the options. Try again."); a choice that became unavailable between opening
and submitting (image retired, grant removed) → stays open with the field in error: "This
image is no longer available. Choose another."

**Acceptance:**
1. Only ready images that provide the selected IDE and only granted profiles are offered;
   a crafted POST with another image or profile is refused with the field error (and a
   server-side test).
2. Defaults follow the last-used rules.
3. At the cap, Start is disabled and the notice is shown; a crafted POST is refused.
4. Folder validation errors are linked to the field and announced.
5. `Esc` or *Cancel* closes without side effects and returns focus to *New session*.

### 5.4 Session actions and confirmations

**Suspend** (menu on a running row). ConfirmDialog:

> **Suspend "Cohort survival models"?**
> Suspending frees this session's memory. You can resume it later; resuming takes a few
> seconds.
> - Files saved in your home folder are kept.
> - **Running code stops.** Anything still computing is lost.
> - *RStudio:* your R environment and open files are saved and restored. ← shown only
>   once the #5 live test passes; until then: "Save your work first."
> - *VS Code / JupyterLab:* save your files first. Variables in memory and running
>   kernels are not kept.
>
> [ Cancel ] [ Suspend session ]

Feedback: row → *Suspending…* → moves to *Suspended*; toast "Suspended *Cohort survival
models*." On failure: row notice "Couldn't suspend this session. It's still running."
+ *Try again*.

**Quit** (menu on running or suspended row). ConfirmDialog, danger style:

> **Quit "Cohort survival models"?**
> The session ends and can't be resumed.
> - Files saved in your home folder are kept, including installed R and Python packages.
> - **Not kept:** unsaved changes in editors, variables in memory, running code, and this
>   session's open tabs and history.
> - Save your work in RStudio before you quit. Atelier can't tell whether anything is
>   unsaved.
>
> [ Cancel ] [ Quit session ]

Safe button focused by default. Feedback: row → *Quitting…* → removed; toast "Quit
*Cohort survival models*. Your files are unchanged." No undo (none is possible). On
failure: row returns with notice "Couldn't quit this session completely. Try again, or
contact Research IT." (built: a failed quit re-lists the session).

**Rename** (menu): inline edit of the name in the row; `Enter` saves, `Esc` cancels.
Same validation as the dialog. No confirmation.

**Details** (menu): a side panel (desktop) or sheet (narrow) with everything in the row,
plus image reference, profile limits, started, last used, the idle-suspend time, and the
session link (copyable `https://<sessions host>/s/<id>/`, for bookmarks).

**Acceptance:**
1. Confirm dialogs name the session and IDE-specific consequences matching
   product-design §7 for that IDE; RStudio's restore line appears only behind a flag set
   when the live test passes.
2. The confirm button names the action; the safe button has initial focus for Quit.
3. After confirming, the row shows the busy state within 200 ms, and the final state
   without reload.
4. A failed action leaves the session in its real state with an actionable message.

### 5.5 Gateway: start progress, failure and retry (`/open/<id>`)

**Purpose:** be the session's front door in its own tab. **Primary action:** none while
starting (it proceeds by itself); *Try again* on failure.

**Starting / resuming:**

```
                        [R]  Cohort survival models
                              RStudio · Medium

          ✓ Setting up your session
          ◐ Starting RStudio…                                 3 s
          ○ Opening

          [ Back to your sessions ]
```

Steps map to: *Setting up* (create/start container, or start kept container),
*Starting RStudio* (until the IDE answers), *Opening* (hand-over to the sessions host).
When running, the tab goes straight into the IDE. Elapsed time is shown; at 20 s:
"Taking longer than usual. This can happen when the server is busy." Resume says
"Resuming *name*" and "Restoring your session" for step 1.

**Failure** (start ended with `failed`, or a refused start):

| Cause | Heading / copy | Actions |
|---|---|---|
| IDE didn't answer in 60 s | "RStudio didn't start in time." / "The session was stopped and nothing was changed in your home folder. Trying again usually works; if it doesn't, the image may have a problem." | *Try again*, *Back to your sessions*, Show technical details (last 50 lines of output) |
| IDE exited at start | "RStudio stopped while starting." / same reassurance | same |
| Image unavailable (retired or missing since the dialog opened) | "The image *R 4.4 (legacy)* isn't available any more." | *Choose another image* (dialog pre-filled), Back |
| Cap reached (race) | "You're at your limit of 4 running sessions." | *Go to your sessions* |
| Profile not granted (race) | "The *Large* profile isn't available to you." | *Choose another profile* |
| Home folder unavailable | "Your home folder isn't available on the server right now. Contact Research IT." | Back |
| Server problem (Docker/database) | "Atelier couldn't start the session right now. Try again in a minute." | *Try again*, Back |

*Try again* starts a new session with the same IDE, image, profile, name and folder (a
failed session cannot be restarted; it is ended). Resume failures stay on the suspended
session: "This session couldn't resume." + *Try again* + *Quit session*.

**Other states of the gateway:** suspended → "*Thesis figures* is suspended." + *Resume*
(primary) + the one-line persistence reminder; ended → "This session has ended (quit at
16:20)." + *Back to your sessions*; ended by admin → includes the admin's message; not
found → the shared 404 (§4.3).

**Acceptance:**
1. A start shows each step as it is reached; the tab enters the IDE without a click when
   ready.
2. Each cause in the table produces its copy and actions (one test per cause with a fake
   backend).
3. *Try again* creates a new session with identical choices.
4. Technical details never include tokens or cookies, and appear only to the owner and
   administrators.
5. A bookmarked sessions-host URL of a suspended session lands on this gateway's
   suspended state, not a bare 404.

### 5.6 Suspended sessions and resume

Covered by rows (§5.2), the gateway (§5.5) and confirmations (§5.4). Additional rules:

- *Resume* on a row opens the gateway in the session's named tab (resume and open in one
  action); the row shows *Resuming…*.
- At the cap, *Resume* is enabled but the gateway refuses with the cap message and a link
  back; the row's tooltip says "You're at your limit of 4 running sessions."
- Why it is suspended is always shown: "idle", "by you", "by an administrator".
- Suspended for more than 30 days: muted note "Suspended 41 days ago". No auto-quit in v1.

**Acceptance:** resume from row and from gateway both land in the running IDE; at the cap
both refuse with the same message; a resume failure leaves the row *Suspended* with the
error and *Try resume again*.

## 6. Administrator screens

All admin pages: TopBar with *Administration* current; AdminTabs; page title;
ConfigSource line where configuration is shown. Every admin action is recorded as an
event with the admin as actor.

### Action availability (admin)

| State | Admin actions |
|---|---|
| Starting / Resuming | Terminate (after 10 s, proposed; to clear a stuck start) |
| Running | Suspend, Terminate |
| Suspended | Terminate |
| Suspending / Quitting | none |
| Ended | none (history only) |

No admin action opens, resumes or starts a user's session.

### 6.1 Session overview (`/admin/sessions`)

**Purpose:** see what is running on the server. **Primary action:** find a session and
open its details.

**Layout:** title "Sessions"; summary line "38 running · 61 suspended · 412 of 512 GB
memory reserved by running sessions" (the only aggregate; reserved = sum of limits,
labelled as such); FilterBar (search by owner or session name; chips: State, IDE, Image,
Profile; toggle "Include ended (last 7 days)"); DataTable.

| Column | Content | Default |
|---|---|---|
| Owner | account name | sortable |
| Session | name; IDE monogram | link to details |
| State | StatusBadge + duration ("2 h") | |
| Image | display name; "Retired" tag if so | |
| Profile | name ("Large") | |
| CPU | "3.1 of 8" (current, from the last sample) | right-aligned |
| Memory | "41 of 64 GB"; ≥ 90 % → warning icon + "near limit" | right-aligned, default sort desc |
| Age | since created | |
| Last active | relative | hidden < 1200 px |
| | ⋯ (Suspend, Terminate) | |

CPU and memory are sampled at most every 10 s; suspended sessions show "—". A sample
older than 60 s shows in muted text with "as of 10:41".

**States:** loading (skeleton rows); empty ("No sessions are running or suspended.");
empty after filter ("No sessions match these filters." + *Clear filters*); metrics
unavailable ("—" with a header notice "Live CPU and memory figures are unavailable right
now."); permission denied (§4.3).

**Acceptance:**
1. Lists every live session of every user; filters, sort and page are in the URL.
2. A non-admin gets 403 for the page and for every admin action endpoint (deny tests).
3. With 300 sessions, the first page renders in under 1 s on the work server.
4. Memory near the limit is shown with icon and text, not colour alone.

### 6.2 Session details and actions (`/admin/sessions/<id>`)

**Purpose:** understand one session and act on it. **Primary action:** depends on state
(*Suspend* for running, *Terminate* for suspended).

**Information:**
- Header: session name, StatusBadge, owner (account name and account ID), actions.
- *Overview:* IDE; image display name, reference and digest (monospace, copyable);
  profile and the limits applied at start, with "Profile has changed since this session
  started (now 4 CPUs · 32 GB)" if config differs; folder; created; last active;
  "Suspends after idle at 18:14" (D1); short session ID.
- *Resources* (running only): CPU and memory as ResourceText with thin bars; no history
  chart.
- *Timeline:* events for this session ("Started by isolberg", "Suspended after 4 h idle",
  "Resumed", "Start failed: IDE didn't respond within 60 s").
- *Technical details* (disclosure): container ID; and, only when
  `admin.showSessionOutput` is on in atelier.yaml (off by default, the user's decision
  of 2026-11-29: output can hold what the user printed, secrets included), a link to
  the last 50 lines of output (`/admin/sessions/<id>/output`), with escape codes and
  control characters removed. Each view is a `session_output_viewed` event with the
  admin as actor, shown on the timeline as "Output viewed by knilsen".

**Suspend** confirm: "Suspend *Cohort survival models* (isolberg)? Running code in it
stops. The owner can resume it." → *Suspend session*.

**Terminate** confirm (danger):

> **Terminate "Cohort survival models" (isolberg)?**
> The session ends and can't be resumed. Files in isolberg's home folder are kept;
> unsaved changes, variables in memory and running code are lost.
> Message to isolberg (optional): [ Host maintenance tonight, please save your work. ]
> [ Cancel ] [ Terminate session ]

Feedback: badge → *Quitting…* → *Ended (terminated by knilsen)*; toast. The owner sees
the notice described in §5.2.

**Acceptance:**
1. Actions available match the admin availability table.
2. Terminate records an event with actor, and the optional message reaches the owner's
   dashboard.
3. No control on this page opens the IDE or exposes the session's URL as a link.
4. A changed profile since start is flagged.
5. With `admin.showSessionOutput` off, there is no output link and the output page is
   404; with it on, only administrators can open it, and every view is recorded.

### 6.3 Image catalogue (`/admin/images`)

**Purpose:** see whether configured images are ready for users. **Primary action:** none
by default; *Retry pull* on a failed image (D5).

**Header:** title "Images" + ConfigBadge; ConfigSource line; Notice (info): "Images are
managed in atelier.yaml. To add, change or retire one, edit the file, check it with
`atelier -config-check`, and restart Atelier. New images are pulled automatically."

**Table:**

| Column | Content |
|---|---|
| Image | display name; description below in muted text |
| Reference | `registry.example/atelier/r-py:2026.10` (monospace, truncated middle) |
| IDEs | monograms + names |
| Readiness | ✓ Ready · ⟳ Pulling (started 3 min ago) · ⚠ Pull failed · ⌀ Retired · ⚠ Missing from host |
| Pulled | time of last successful pull; short digest |
| In use | "12 running · 4 suspended" (links to filtered sessions) |
| | *Retry pull* (failed only), ⋯ Copy reference |

Retired images (removed from config but still used by sessions) are listed under a
"Retired, still in use" subheading; once no session uses them they drop off.

**Image details** (`/admin/images/<name>`): the same fields, the full error text
(monospace), the configuration excerpt for this entry (read-only, from the loaded file),
the pull history from events, and the sessions using it.

**States and copy:**
- Pulling: "Pulling. Users will see this image when it's ready." No percentage unless
  real layer progress is available.
- Failed: "Pull failed: `manifest unknown` (registry.example responded 404). Check the
  reference in atelier.yaml, or retry if the registry was unavailable." + *Retry pull*.
- Missing from host: "This image was ready but is no longer on the server. Suspended
  sessions using it can't resume. Retry the pull to restore it."
- Retry in progress: button → "Retrying…", row → Pulling.
- Empty: "No images are configured. Add one to atelier.yaml to let users start sessions."

**Acceptance:**
1. Every configured image appears with exactly one readiness state.
2. No control adds, edits, renames or removes an entry.
3. *Retry pull* appears only on failed or missing images, records an event, and moves the
   row to Pulling.
4. A failed image does not appear in the New Session dialog; a ready one does within 5 s
   of becoming ready.

### 6.4 Profiles and access (`/admin/access`)

**Purpose:** see who may use which resources. **Primary action:** look up a user.

**Sections, all read-only with ConfigBadge and ConfigSource:**

1. **Check a user** (top): field "User name" + *Check*. Result: canonical name, groups
   (the relevant ones highlighted), profiles they can use, their session cap and which
   group gives it, their current running/suspended counts. Unknown: "No account named
   *x* on this server." (Proposed; can slip to stage 3.)
2. **Profiles:** table: Profile, CPUs, Memory, Granted to (groups), Running now (count,
   links to filtered sessions).
3. **Group grants:** table: Group, Profiles, Session cap.
4. **Session limits:** default cap; per-group caps (D7) with "highest applies"; idle
   timeout ("Suspend after 4 hours idle"); history retention ("Keep ended sessions and
   events for 400 days").
5. **Administrators:** the admin group(s) (D3).

Under the title, a Notice: "These settings are managed in atelier.yaml. To change a
profile, grant or limit, edit the file, check it, and restart Atelier. Running sessions
keep the limits they started with."

**Acceptance:**
1. Every value shown matches the loaded configuration (a test renders the example
   config and compares).
2. No editing controls exist.
3. The user lookup's profiles and cap match what the launcher would enforce for that
   user (same function, tested).

## 7. Wording

| Use | Avoid |
|---|---|
| session | container, instance, pod, workspace (except RStudio's "R workspace") |
| start, open, suspend, resume, quit | launch, spawn, stop, kill, delete |
| terminate (admin only) | kill, nuke, force-stop |
| resources, profile | cgroup, quota, limits (in user copy) |
| home folder | volume, mount, bind |
| isn't available / didn't start in time | 503, timeout, health check failed |
| image (admin and user; with a friendly display name for users) | tag, digest (user side) |
| Research IT / your administrator | sysadmin, ops |

Sentence case everywhere. Times in the user's locale, 24-hour where the locale uses it;
relative times ("2 min ago") under a day, dates after. Numbers with units and a space
("16 GB", "4 CPUs").
