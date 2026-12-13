"""One user's sessions running at once, in the site images, through Atelier, in headless
Chromium: three VS Code sessions (A and C on project p1, B on p2) and an RStudio session
(D, on p1), all running R at the same time. They share one home folder and one account
(ADR-0007), so this looks for what one could take from another: R processes, variables,
the Console, plots, background jobs, the project's chosen R, and a suspend and resume
while the others keep working.

Each R line writes what it saw to a file in the project, so a result that came from the
wrong session shows as a wrong value. Prints "ok <check>" or "FAIL <check>: why"; exit
status 1 if anything failed. Run by FLOWS=multi scripts/browser-check.sh (session cap 4).

Usage: multi.py <atelier log> <port> <user>
"""
import json
import os
import re
import sys
import time

from playwright.sync_api import sync_playwright

import vscodelib
from vscodelib import *  # noqa: F403 (the helpers and the run's settings)

MINE = 'paste(sort(ls(.GlobalEnv, pattern = "^mine_")), collapse = ",")'


def project(name):
    path = os.path.join(folder, name)
    os.makedirs(os.path.join(path, ".vscode"), exist_ok=True)
    os.makedirs(os.path.join(path, "jobs"), exist_ok=True)
    # krarkode's runtime log at info: kept (keep_krarkode_logs) when a check fails.
    with open(os.path.join(path, ".vscode", "settings.json"), "w") as f:
        json.dump({"krarkode.logging.runtime": "info"}, f)
    return path


def wait_file(path, seconds=60):
    end = time.time() + seconds
    while time.time() < end:
        if os.path.exists(path):
            time.sleep(0.3)
            return open(path).read().strip()
        time.sleep(0.5)
    return None


def launch(ctx, pg, ide, sub):
    """Clicks Start for a session of ide on ~/<check folder>/<sub> and returns its new
    tab at once, without waiting for the IDE (so several start together); None if the
    click fails."""
    try:
        pg.goto(main + "/")
        pg.click("a:has-text('New session')")
        pg.wait_for_selector("dialog[open] form[action='/start']")
        pg.check(f"input[name=ide][value={ide}]")
        pg.fill("dialog input[name=folder]", f"~/{os.environ['ATELIER_CHECK_FOLDER']}/{sub}")
        with ctx.expect_page() as opened:
            pg.click("button:has-text('Start session')")
        return opened.value
    except Exception as e:
        print("note: the session didn't start:", repr(e)[:300], flush=True)
        return None


def ready(tab, ide):
    """Waits until the IDE in tab is up (VS Code: with the folder trusted, as open_ide
    does); the tab, or None."""
    if tab is None:
        return None
    try:
        tab.wait_for_url(re.compile(re.escape(sessions) + r"/s/([a-z0-9]+)/"), timeout=240000)
        if ide == "rstudio":
            tab.wait_for_selector("#rstudio_console_input", timeout=240000)
            tab.wait_for_timeout(3000)
            return tab
        tab.wait_for_selector(".monaco-workbench .statusbar", timeout=240000)
        tab.bring_to_front()
        tab.wait_for_timeout(5000)  # extensions settle
        if tab.locator(".statusbar-item:has-text('Restricted Mode')").count():
            tab.locator(".statusbar-item:has-text('Restricted Mode')").first.click()
            tab.locator(".workspace-trust-editor .monaco-button:has-text('Trust')").first.click()
            tab.wait_for_timeout(3000)
            tab.keyboard.press("Control+W")
        return tab
    except Exception as e:
        print(f"note: the {ide} session didn't open:", repr(e)[:300], flush=True)
        return None


def sid_of(tab):
    m = re.search(r"/s/([a-z0-9]+)/", tab.url)
    return m.group(1) if m else ""


class VS:
    """One VS Code session's tab, and what this flow does in it."""

    def __init__(self, label, tab, path):
        self.label, self.tab, self.path = label, tab, path

    def front(self):
        self.tab.bring_to_front()

    def run_file_line(self, name, line):
        """Opens name in the project and runs line (1-based) with Ctrl+Enter."""
        self.front()
        t = self.tab
        t.keyboard.press("Escape")
        go_to_file(t, name)
        t.locator(".part.editor .monaco-editor .view-lines").first.click()
        t.keyboard.press("Control+Home")
        for _ in range(line - 1):
            t.keyboard.press("ArrowDown")
        t.keyboard.press("Control+Enter")

    def r(self, code):
        """Runs code in the Console's active session."""
        self.front()
        if console(self.tab, 60000) is None:
            return False
        # Always: with a job's terminal in front, the hidden Console's input still counts
        # as visible to Playwright, and a click on it never lands.
        palette(self.tab, "Focus on Console View")
        box = self.visible_input(15000)
        if box is None:
            return False
        try:
            box.click(timeout=10000)
        except Exception as e:
            # Seen once after background jobs: the box on screen but never "stable".
            # What the window looked like, then the box focused and typed into directly.
            self.tab.screenshot(path=f".logs/debug-multi-input-{self.label}.png")
            print(f"note: {self.label}'s Console input didn't take a click:", repr(e).split("Call log")[0][:200], flush=True)
            print(f"note: {self.label}'s Console:", (box.evaluate("e => e.ownerDocument.body.innerText") or "")[-400:].replace("\n", " / "), flush=True)
            box.evaluate("e => e.focus()")
        box.fill(code)
        box.press("Enter")
        return True

    def visible_input(self, ms=1000):
        """The Console's input box that is on screen: a hidden webview can hold one too."""
        end = time.time() + ms / 1000
        while True:
            for f in self.tab.frames:
                try:
                    box = f.locator(CONSOLE_INPUT)
                    if box.count() and box.first.is_visible():
                        return box.first
                except Exception:
                    pass
            if time.time() > end:
                return None
            self.tab.wait_for_timeout(300)

    def out(self, name):
        return os.path.join(self.path, f"{name}-{self.label}")

    def r_version_item(self):
        items = self.tab.locator(".statusbar-item", has_text=re.compile(r"^R \d+\.\d+\.\d+$"))
        return items.first.inner_text().strip() if items.count() else ""

    def job_rows(self):
        rows = self.tab.locator("[id='workbench.view.extension.krarkode-session'] .monaco-list-row")
        return " | ".join(r.get_attribute("aria-label") or "" for r in rows.all())

    def source_as_job(self, name):
        """R: Source as Background Job on name, copying its objects back. True once picked."""
        self.front()
        choice = self.tab.locator(".quick-input-widget .monaco-list-row").filter(has_text="copy its objects back").first
        for wait in (15000, 30000):  # the palette can drop the command (atelier-c7ebc9d-N1)
            go_to_file(self.tab, name)
            palette(self.tab, "R: Source as Background Job")
            try:
                choice.wait_for(timeout=wait)
                choice.click()
                return True
            except Exception:
                pass
        self.tab.screenshot(path=f".logs/debug-multi-job-{self.label}.png")
        return False


def until(cond, ms=20000):
    end = time.time() + ms / 1000
    while time.time() < end:
        if cond():
            return True
        time.sleep(0.3)
    return False


def rstudio_r(tab, code):
    tab.bring_to_front()
    tab.click("#rstudio_console_input")
    tab.keyboard.type(code + "\n")


def variables_text(tab, needle, ms=30000):
    """The Variables view's text once it lists needle ('' if it never does). The Console
    echoes the code, needle included, so a frame with writeLines( in it doesn't count."""
    end = time.time() + ms / 1000
    while time.time() < end:
        for f in tab.frames:
            try:
                text = f.evaluate("() => document.body ? document.body.innerText : ''")
            except Exception:
                continue
            if needle in text and "writeLines(" not in text:
                return text
        tab.wait_for_timeout(500)
    return ""


def plots_in(tab):
    n = 0
    for f in tab.frames:
        try:
            n = max(n, f.evaluate("() => [...document.querySelectorAll('img')].filter(i => i.naturalWidth > 100).length"))
        except Exception:
            pass
    return n


with sync_playwright() as p:
    browser = p.chromium.launch()
    ctx = browser.new_context(viewport={"width": 1600, "height": 1000})
    pg = ctx.new_page()
    pg.goto(main + "/signin")
    pg.fill("input[name=user]", user)
    pg.fill("input[name=password]", password)
    pg.click("button:has-text('Sign in')")
    pg.wait_for_url(main + "/")

    p1, p2 = project("p1"), project("p2")
    for label, path in (("a", p1), ("b", p2), ("c", p1)):
        with open(os.path.join(path, f"{label}.R"), "w") as f:
            f.write(f'mine_{label} <- "{label}"; writeLines(paste(Sys.getpid(), {MINE}), "{path}/start-{label}")\n'
                    f'writeLines(paste(Sys.getpid(), {MINE}), "{path}/after-{label}")\n')

    # Four sessions at once: three VS Code, one RStudio.
    # All four Start clicks first (a few seconds apart, the form's round trip), then wait
    # for each IDE: their containers and IDEs start together (atelier-33bd610-N1).
    plan = (("a", "code-server", "p1"), ("b", "code-server", "p2"), ("c", "code-server", "p1"), ("d", "rstudio", "p1"))
    launched = {label: launch(ctx, pg, ide, sub) for label, ide, sub in plan}
    tabs = {label: ready(launched[label], ide) for label, ide, _ in plan}
    check("four sessions start at once: VS Code on p1, p2 and p1 again, RStudio on p1",
          all(tabs.values()), str({k: bool(v) for k, v in tabs.items()}))
    if not all(tabs.values()):
        browser.close()
        sys.exit(1)  # browser-check.sh removes the sessions this run started
    a, b, c = VS("a", tabs["a"], p1), VS("b", tabs["b"], p2), VS("c", tabs["c"], p1)
    d = tabs["d"]
    pg.goto(main + "/")
    check("the home page lists all four, running", "4 of 4 running" in pg.inner_text("main"), pg.inner_text("main")[:300])

    # R in each: its own process, and only its own variables.
    for s in (a, b, c):
        s.run_file_line(f"{s.label}.R", 1)
    rstudio_r(d, f'mine_d <- "d"; writeLines(paste(Sys.getpid(), {MINE}), "{p1}/start-d")')
    seen = {s: wait_file(os.path.join(path, f"start-{s}"), 240) for s, path in (("a", p1), ("b", p2), ("c", p1), ("d", p1))}
    pids = {k: (v or "").split(" ")[0] for k, v in seen.items()}
    check("R starts in all four, each its own process", all(pids.values()) and len(set(pids.values())) == 4, str(seen))
    check("and each sees only its own variables (A and C share p1, D too)",
          all((seen[k] or "").endswith(f" mine_{k}") for k in seen), str(seen))
    for s in (a, b, c):
        s.front()
        text = variables_text(s.tab, f"mine_{s.label}")
        others = [f"mine_{o}" for o in "abcd" if o != s.label and f"mine_{o}" in text]
        check(f"{s.label.upper()}'s Variables lists mine_{s.label} and no other session's", bool(text) and not others,
              f"others: {others}" if text else "not listed")

    # One session busy for a minute doesn't hold up the others.
    a.r(f'Sys.sleep(60); writeLines("slept", "{a.out("slept")}")')
    t0 = time.time()
    for s in (b, c):
        s.r(f'writeLines("quick", "{s.out("quick")}")')
    rstudio_r(d, f'writeLines("quick", "{p1}/quick-d")')
    quick = [wait_file(s, 30) for s in (b.out("quick"), c.out("quick"), os.path.join(p1, "quick-d"))]
    check("while A's R sleeps for a minute, B, C and D answer at once", quick == ["quick"] * 3 and time.time() - t0 < 45,
          f"{quick}, {time.time() - t0:.0f} s")
    check("and A's R finishes its minute", wait_file(a.out("slept"), 90) == "slept")
    a.front()
    con = console(a.tab, 30000)
    check("and A's Console is idle again", con is not None and idle(con, 30000))

    # Plots in two sessions at once, each in its own Plots view.
    a.r("plot(1:10, main = 'plot from A')")
    b.r("hist(rnorm(100), main = 'plot from B')")
    a.front()
    pa = until(lambda: plots_in(a.tab) > 0, 60000)
    b.front()
    pb = until(lambda: plots_in(b.tab) > 0, 60000)
    check("A and B each show their plot in their Plots view", pa and pb, f"A {pa}, B {pb}")

    # Background jobs in A and B at the same time: each runs, ends, and is listed only in its own window.
    for s in (a, b):
        with open(os.path.join(s.path, "jobs", f"job-{s.label}.R"), "w") as f:
            f.write(f'Sys.sleep(5)\njob_{s.label} <- "{s.label}"\nwriteLines("done", "{s.out("job")}")\n')
    picked = [s.source_as_job(f"job-{s.label}.R") for s in (a, b)]
    check("R: Source as Background Job starts a job in A and in B", all(picked), str(picked))
    done = [wait_file(s.out("job"), 90) for s in (a, b)]
    check("both jobs run to the end", done == ["done", "done"], str(done))
    rows = {}
    for s in (a, b):
        s.front()
        until(lambda: f"job-{s.label}.R, Succeeded" in s.job_rows(), 30000)
        rows[s.label] = s.job_rows()
    check("each window lists its own job, succeeded, and not the other's",
          "job-a.R, Succeeded" in rows["a"] and "job-b.R" not in rows["a"]
          and "job-b.R, Succeeded" in rows["b"] and "job-a.R" not in rows["b"], str(rows)[:400])
    a.r(f'writeLines(paste(exists("job_a"), exists("job_b")), "{a.out("jobvars")}")')
    b.r(f'writeLines(paste(exists("job_a"), exists("job_b")), "{b.out("jobvars")}")')
    check("each job's objects come back to its own session only",
          [wait_file(a.out("jobvars"), 30), wait_file(b.out("jobvars"), 30)] == ["TRUE FALSE", "FALSE TRUE"])

    # The chosen R is per project: B picks another R for p2; a new R session on p1 (in C)
    # still starts the image's R, and B's choice is kept for p2.
    b.r(f'writeLines(paste(R.version$major, R.version$minor, sep = "."), "{b.out("rver")}"); '
        f'writeLines(list.files("/opt/R"), "{b.out("optr")}")')
    image_r = wait_file(b.out("rver"), 30)
    extra = [v for v in (wait_file(b.out("optr"), 30) or "").split() if v != image_r]
    if extra:
        other = extra[0]
        b.front()
        until(lambda: b.r_version_item() == f"R {image_r}", 20000)
        b.tab.locator(".statusbar-item", has_text=f"R {image_r}").first.click()
        rows_ = b.tab.locator(".quick-input-widget .monaco-list-row")
        rows_.first.wait_for(timeout=20000)
        rows_.filter(has_text=f"R {other}").first.click()
        check(f"B picks R {other} for p2", until(lambda: b.r_version_item() == f"R {other}", 120000), b.r_version_item())
        # Create Ark Session starts the project's R, as running a line with no session
        # does (the Console's + names each R, so it doesn't follow the choice).
        c.front()
        palette(c.tab, "Krarkode: Create Ark Session")
        c.tab.wait_for_timeout(3000)
        con = console(c.tab, 120000)
        idle(con)
        c.r(f'writeLines(paste(R.version$major, R.version$minor, sep = "."), "{c.out("rver")}")')
        check(f"a new R session in C, on p1, still starts R {image_r}", wait_file(c.out("rver"), 120) == image_r)
        store = os.path.expanduser("~/.local/share/krarkode/r-versions.json")
        try:
            chosen = json.load(open(store))
        except Exception as e:
            chosen = repr(e)
        check("the home's chosen-R store keeps p2's choice, and none for p1",
              isinstance(chosen, dict) and json.dumps(chosen).count(p2) == 1 and p1 + '"' not in json.dumps(chosen), str(chosen)[:300])
    else:
        print("note: one R version in the image; the per-project R check is skipped", flush=True)

    # Suspend A while the others work; B, C and D keep going; A comes back with its own workspace.
    sid_a = sid_of(a.tab)
    a.tab.close()
    pg.bring_to_front()
    pg.goto(main + "/")
    pg.click(f"#s-{sid_a} details.more summary")
    pg.click(f"#s-{sid_a} a:has-text('Suspend')")
    pg.wait_for_selector("dialog[open]")
    pg.click("dialog button:has-text('Suspend session')")
    for s in (b, c):
        s.r(f'writeLines("during", "{s.out("during")}")')
    rstudio_r(d, f'writeLines("during", "{p1}/during-d")')
    try:
        pg.bring_to_front()
        pg.wait_for_function(f"() => document.querySelector('#s-{sid_a}').innerText.includes('by you')", timeout=120000)
        suspended = True
    except Exception:
        suspended = False
    check("A suspends", suspended, pg.inner_text(f"#s-{sid_a}")[:200])
    during = [wait_file(b.out("during"), 30), wait_file(c.out("during"), 30), wait_file(os.path.join(p1, "during-d"), 30)]
    check("B, C and D keep running R while A suspends", during == ["during"] * 3, str(during))
    tab = open_ide(ctx, lambda: pg.click(f"#s-{sid_a} button:has-text('Resume')"))
    check("A resumes", tab is not None)
    if tab is not None:
        a = VS("a", tab, p1)
        a.run_file_line("a.R", 2)
        after = wait_file(os.path.join(p1, "after-a"), 180) or ""
        check("A's R comes back with its own workspace, not C's or D's (same project)", after.endswith(" mine_a"), repr(after))
        resumed = after.split(" ")[0]

        # A second R session in A's Console, next to the first: its own process and variables.
        con = console(a.tab)
        before = con.locator("select").first.input_value()
        con.locator("button[aria-label='New session']").click()
        a.tab.locator(".quick-input-widget .monaco-list-row").filter(has_not_text="Python").first.click()
        # Type once the Console has switched to the new session, not into the first.
        def switched():
            c_ = console(a.tab, 1000)
            try:
                return c_ is not None and c_.locator("select").first.input_value() not in ("", before)
            except Exception:
                return False
        new = until(switched, 120000)
        con = console(a.tab, 60000)
        idle(con)
        a.r(f'mine_a2 <- 1; writeLines(paste(Sys.getpid(), {MINE}), "{a.out("second")}")')
        second = wait_file(a.out("second"), 60) or ""
        check("a second R session in A's Console is its own process, with only its own variables",
              new and second.endswith(" mine_a2") and second.split(" ")[0] not in ("", resumed),
              f"switched: {new}; {second!r}, the first is {resumed}")

    if vscodelib.failed:
        keep_krarkode_logs()
    for t in list(ctx.pages):
        if t is not pg:
            t.close()
    pg.bring_to_front()
    pg.goto(main + "/")
    for sid in [i[2:] for i in (e.get_attribute("id") for e in pg.locator("li[id^='s-']").all()) if i]:
        try:
            pg.goto(main + "/")
            pg.click(f"#s-{sid} details.more summary")
            pg.click(f"#s-{sid} a:has-text('Quit')")
            pg.wait_for_selector("dialog[open]")
            pg.click("dialog button:has-text('Quit session')")
            pg.wait_for_selector(f"#s-{sid}", state="detached", timeout=120000)
        except Exception as e:
            print(f"note: quitting {sid}:", repr(e)[:200], flush=True)
    pg.goto(main + "/")
    left = pg.locator("li[id^='s-']").count()
    check("Quit removes all four sessions", left == 0, f"{left} left")
    browser.close()
sys.exit(1 if vscodelib.failed else 0)
