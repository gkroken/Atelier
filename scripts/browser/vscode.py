"""R and Python in the VS Code site image, through Atelier, in headless Chromium, the
way Positron does them: R runs in a Console tab and shows variables and plots in an
Session side bar, View() opens the data explorer; a
project's .venv, once created, is its Python, through a suspend and resume and in the
next session on that folder, and terminals use it. Prints "ok <check>" or
"FAIL <check>: why"; exit status 1 if anything failed. Never prints the dev password.
Run by FLOWS=vscode scripts/browser-check.sh.

Usage: vscode.py <atelier log> <port> <user>

The R and Python files stay untitled. The .venv and a terminal's note are written
into the check's own folder, which browser-check.sh removes. Ark keeps its session
files in the per-session data folder, which quitting removes.
"""
import json
import os
import re
import sys

from playwright.sync_api import sync_playwright

import rhang

log, port, user = sys.argv[1], sys.argv[2], sys.argv[3]
main = f"http://localhost:{port}"
sessions = f"http://sessions.localhost:{port}"
password = re.search(r"password (\S+) \(new each start\)", open(log).read()).group(1)
folder = os.path.expanduser("~/" + os.environ["ATELIER_CHECK_FOLDER"])
failed = False


def convert_code(tab, grid):
    """Sorts a Data Explorer by its second column (R's x: cyl; Python: temp), then opens
    its Code dialog: the syntaxes offered and the code it converts to ("" when there is
    no Code button)."""
    if not grid.locator("#code-btn").count():
        return [], ""
    grid.locator("#table-header .header-cell").nth(1).locator(".header-label, .column-name, span").first.click()
    tab.wait_for_timeout(1500)
    grid.locator("#code-btn").click()
    tab.wait_for_timeout(1500)
    syntaxes = grid.locator("#code-syntax option").all_inner_texts()
    grid.locator("#convert-code").click()
    code = ""
    for _ in range(30):
        code = grid.locator("#code-preview").inner_text().strip()
        if code:
            break
        tab.wait_for_timeout(500)
    grid.locator("#close-code").click()
    return syntaxes, code


def check(name, ok, why=""):
    global failed
    print(("ok " if ok else "FAIL ") + name + ("" if ok else ": " + why), flush=True)
    failed |= not ok


def tabs(tab):
    return [t.split("\n")[0].strip() for t in tab.locator(".tabs-container .tab").all_inner_texts()]


def wait_tab(tab, title, ms):
    """Waits for an editor tab whose title starts with title."""
    try:
        tab.wait_for_function("t => [...document.querySelectorAll('.tabs-container .tab .label-name')].some(e => e.textContent.trim().startsWith(t))", arg=title, timeout=ms)
        return True
    except Exception:
        return False


def palette(tab, cmd):
    tab.keyboard.press("Escape")
    tab.keyboard.press("Control+Shift+P")
    tab.wait_for_selector(".quick-input-widget input", timeout=15000)
    tab.keyboard.type(cmd)
    # Enter once the list has caught up: the top row is the command. A busy window can
    # filter slower than a fixed wait, and Enter then runs another row or none.
    top = tab.locator(".quick-input-widget .monaco-list-row").first
    for _ in range(40):
        try:
            if cmd.lower() in (top.get_attribute("aria-label", timeout=500) or "").lower():
                break
        except Exception:
            pass
        tab.wait_for_timeout(250)
    tab.wait_for_timeout(200)
    tab.keyboard.press("Enter")


def go_to_file(tab, name, tries=6):
    """Open a file with Go to File. Quick Open can miss a file written from outside VS Code
    a moment earlier (its file list is cached), so it asks again until the file is listed."""
    for _ in range(tries):
        palette(tab, "Go to File")
        tab.keyboard.type(name)
        tab.wait_for_timeout(1500)
        if tab.locator(".quick-input-widget .monaco-list-row", has_text=name).count():
            tab.keyboard.press("Enter")
            return wait_tab(tab, name, 15000)
        tab.keyboard.press("Escape")
        tab.wait_for_timeout(3000)
    return False


def open_ide(ctx, action):
    """Runs action, which opens the session in a new tab; returns the tab once VS Code
    is up, with the folder trusted (Restricted Mode is per browser), or None."""
    with ctx.expect_page() as opened:
        action()
    tab = opened.value
    try:
        tab.wait_for_url(re.compile(re.escape(sessions) + r"/s/([a-z0-9]+)/"), timeout=180000)
        tab.wait_for_selector(".monaco-workbench .statusbar", timeout=180000)
    except Exception:
        return None
    tab.wait_for_timeout(5000)  # extensions settle
    if tab.locator(".statusbar-item:has-text('Restricted Mode')").count():
        tab.locator(".statusbar-item:has-text('Restricted Mode')").first.click()
        tab.locator(".workspace-trust-editor .monaco-button:has-text('Trust')").first.click()
        tab.wait_for_timeout(3000)
        tab.keyboard.press("Control+W")
    return tab


def start(ctx, pg):
    """Starts a session; None (and a note) if it doesn't open, so the caller reports
    a FAIL line instead of the script ending in a traceback (atelier-5515c04-N2)."""
    try:
        pg.goto(main + "/")
        pg.click("a:has-text('New session')")
        pg.wait_for_selector("dialog[open] form[action='/start']")
        pg.check("input[name=ide][value=code-server]")
        pg.fill("dialog input[name=folder]", "~/" + os.environ["ATELIER_CHECK_FOLDER"])
        return open_ide(ctx, lambda: pg.click("button:has-text('Start session')"))
    except Exception as e:
        print("note: the session didn't open:", repr(e)[:300], flush=True)
        return None


def python_is(tab, want, ms=60000):
    """Opens an untitled Python file (the status bar names its interpreter there) and
    waits until the interpreter's name contains want."""
    palette(tab, "Python: New Python File")
    try:
        tab.wait_for_function("w => [...document.querySelectorAll('.statusbar-item')].some(e => e.innerText.includes(w))", arg=want, timeout=ms)
        return True
    except Exception:
        return False


def terminal_note(tab, name, settle=8000):
    """Opens a terminal at once and, settle ms later, has it write $VIRTUAL_ENV and
    which python it runs into the check's folder; returns that line, or "" if none
    came. Opened right after a resume, the terminal predates the Python extension's
    start: the site default activateEnvInCurrentTerminal activates it once it has."""
    palette(tab, "Terminal: Create New Terminal")
    tab.wait_for_timeout(settle)
    tab.locator(".terminal-wrapper.active .xterm").first.click()
    tab.keyboard.type(f'echo "$VIRTUAL_ENV $(command -v python)" > {name}\n')
    path = os.path.join(folder, name)
    for _ in range(60):
        if os.path.exists(path):
            tab.wait_for_timeout(300)
            return open(path).read().strip()
        tab.wait_for_timeout(500)
    return ""


def quit_all(pg):
    pg.goto(main + "/")
    pg.click("li[id^='s-'] details.more summary")
    pg.click("li[id^='s-'] a:has-text('Quit')")
    pg.wait_for_selector("dialog[open]")
    pg.click("dialog button:has-text('Quit session')")
    try:
        pg.wait_for_function("() => document.querySelector('main').innerText.includes('No sessions yet')", timeout=120000)
        return True
    except Exception:
        return False


CONSOLE_INPUT = "textarea[aria-label='R console input']"


def keep_krarkode_logs():
    """krarkode's logs, into .logs, before the run's data folder is removed."""
    import glob, shutil
    # This run's: the newest (folders of earlier sessions can be left over).
    # Every log code-server wrote in the last 2 hours: the extension host's, and each
    # output channel's (krarkode's Jobs lines go to its runtime channel, info level, which
    # the project folder's settings turn on for this check).
    import time
    root = os.path.expanduser("~/.local/share/code-server/atelier")
    logs = glob.glob(os.path.join(root, "*/logs/**/*.log"), recursive=True)
    for log in (l for l in logs if os.path.getmtime(l) > time.time() - 7200):
        name = os.path.relpath(log, root).split(os.sep, 2)[-1].replace(os.sep, "_").replace(" ", "-")
        shutil.copy(log, ".logs/debug-cs-" + name)


def frames_with(tab, selector):
    """The page's frames that hold selector. A webview's frame can go while it is asked
    (VS Code replaces them as views open and close); that one just doesn't count."""
    found = []
    for f in tab.frames:
        try:
            if f.locator(selector).count():
                found.append(f)
        except Exception:
            pass
    return found


def console(tab, ms=60000):
    """The frame of krarkode's Console tab (a webview), once its input is there."""
    for _ in range(ms // 500):
        for f in tab.frames:
            try:
                if f.locator(CONSOLE_INPUT).count():
                    return f
            except Exception:
                pass
        tab.wait_for_timeout(500)
    return None


def idle(con, ms=120000):
    """The Console's status dot says R is idle."""
    try:
        con.wait_for_selector(".dot.status-idle", timeout=ms)
        return True
    except Exception:
        return False


def frame_text(tab, needle, ms=30000):
    """The text of the first frame (a webview) whose text has needle in it."""
    for _ in range(ms // 500):
        for f in tab.frames:
            try:
                text = f.evaluate("() => document.body ? document.body.innerText : ''")
            except Exception:
                continue
            if needle in text:
                return text
        tab.wait_for_timeout(500)
    return None


def editor(tab):
    """Focus the R file's editor (press Escape first: a notification may hold focus)."""
    tab.keyboard.press("Escape")
    tab.locator(".tabs-container .tab", has_text="Untitled-1").first.click()
    tab.locator(".monaco-editor .view-lines").first.click()


def run_line(tab, line):
    """Ctrl+Enter on line (1-based), as a user would: cursor there, then run."""
    editor(tab)
    tab.keyboard.press("Control+Home")
    for _ in range(line - 1):
        tab.keyboard.press("ArrowDown")
    tab.keyboard.press("Control+Enter")


with sync_playwright() as p:
    browser = p.chromium.launch()
    ctx = browser.new_context(viewport={"width": 1600, "height": 1000})
    pg = ctx.new_page()
    pg.goto(main + "/signin")
    pg.fill("input[name=user]", user)
    pg.fill("input[name=password]", password)
    pg.click("button:has-text('Sign in')")
    pg.wait_for_url(main + "/")
    tab = start(ctx, pg)
    check("VS Code opens", tab is not None)
    if tab is None:
        sys.exit(1)
    check("the folder is trusted", tab.locator(".statusbar-item:has-text('Restricted Mode')").count() == 0)

    # An R file from the palette, as File > New File > R File does.
    tab.keyboard.press("Escape")
    tab.keyboard.press("Control+Shift+P")
    tab.wait_for_selector(".quick-input-widget input", timeout=15000)
    tab.keyboard.type("Create: R File")
    tab.wait_for_timeout(800)
    tab.keyboard.press("Enter")
    check("Create: R File opens an R editor", wait_tab(tab, "Untitled-1", 15000), str(tabs(tab)))
    tab.locator(".monaco-editor .view-lines").first.click()
    tab.keyboard.type("x <- head(mtcars, 20)\nView(x)\nplot(mpg ~ wt, data = mtcars)\n")

    # The first run starts an Ark session (about a minute on a slow host), with its
    # Console tab next to the Terminal and the Session side bar on the right.
    run_line(tab, 1)
    ark = rhang.wait_idle(tab, "vscode")
    check("running a line starts an Ark session", ark, tab.locator(".statusbar").inner_text())
    con = console(tab)
    check("and opens R's Console tab, idle", con is not None and idle(con), tab.locator(".statusbar").inner_text())
    aux = tab.locator(".part.auxiliarybar")
    heads = aux.locator(".pane-header").all_inner_texts() if aux.is_visible() else []
    check("and the Session side bar, with Variables, Plots and Viewer",
          all(any(v in h for h in heads) for v in ("Variables", "Plots", "Viewer")), str(heads))
    check("Variables lists x", frame_text(tab, "20 x 11") is not None)

    run_line(tab, 2)
    check("View(x) opens the data explorer", wait_tab(tab, "Data: x", 45000), str(tabs(tab)))
    grid = frame_text(tab, "20x11") or ""
    check("the data explorer shows x's rows and columns", "Mazda" in grid and "qsec" in grid, grid[:300])
    # Code (Convert to Code): Ark converts to dplyr only, and wants the syntax as an
    # object (krarkode 0.5.5; before, every request failed and the preview was empty).
    grid_frame = next(iter(frames_with(tab, "#code-btn")), None)
    syntaxes, code = convert_code(tab, grid_frame) if grid_frame else ([], "")
    check("Code offers dplyr and converts the sort to it",
          syntaxes == ["R (dplyr)"] and code.startswith("library(dplyr)") and "x |>\n  arrange(" in code,
          f"{syntaxes} {code!r}")

    run_line(tab, 3)
    img = 0
    for _ in range(60):
        for f in tab.frames:
            try:
                img = max(img, f.evaluate("() => [...document.querySelectorAll('img')].filter(i => i.naturalWidth > 100).length"))
            except Exception:
                pass
        if img:
            break
        tab.wait_for_timeout(1000)
    check("plot() shows the plot in the side bar's Plots view", img > 0)
    check("and opens no editor tab for it", not any("Plots" in t for t in tabs(tab)), str(tabs(tab)))

    # Questions R asks the editor (rstudioapi via Ark's stdin channel), which the
    # krarkode fork answers instead of leaving R waiting: "save all" (what
    # devtools::load_all does first) saves a modified file, a password prompt (askpass,
    # so keyring::key_set) opens VS Code's masked input box, and readline() is answered
    # in the Console. A hang here would also block the suspend below.
    dirty = os.path.join(folder, "ark-dirty.R")
    with open(dirty, "w") as f:
        f.write("old <- 1\n")
    go_to_file(tab, "ark-dirty.R")
    tab.locator(".monaco-editor .view-lines").first.click()
    tab.keyboard.press("Control+End")
    tab.keyboard.type("new <- 2\n")
    editor(tab)
    tab.keyboard.press("Control+End")
    tab.keyboard.type(f'.rs.api.documentSaveAll(); writeLines("returned", "{folder}/ark-saveall")\n'
                      f'writeLines(getOption("askpass")("Pw"), "{folder}/ark-password")\n'
                      f'writeLines(readline("Name: "), "{folder}/ark-readline")\n')

    def wait_file(name, seconds=30):
        path = os.path.join(folder, name)
        for _ in range(seconds * 2):
            if os.path.exists(path):
                tab.wait_for_timeout(300)
                return open(path).read().strip()
            tab.wait_for_timeout(500)
        return None

    run_line(tab, 4)
    returned = wait_file("ark-saveall")
    check("R's \"save all\" request returns", returned == "returned", tab.locator(".statusbar").inner_text())
    check("and saves the modified file", "new <- 2" in open(dirty).read(), repr(open(dirty).read()))

    run_line(tab, 5)
    box = tab.locator(".quick-input-widget input[type=password]")
    try:
        box.wait_for(timeout=30000)
        box.type("typed-in-box")
        tab.keyboard.press("Enter")
    except Exception as e:
        print("note: no password box:", repr(e)[:200], flush=True)
    check("a password prompt is answered in VS Code's masked input box", wait_file("ark-password") == "typed-in-box")
    con = console(tab)
    check("and the password is not in the Console", con is not None and "typed-in-box" not in con.inner_text("body"))

    run_line(tab, 6)
    answered = False
    try:
        answer = console(tab).locator("input[aria-label='Answer to R']")
        answer.wait_for(timeout=30000)
        answer.type("typed-in-console")
        answer.press("Enter")
        answered = True
    except Exception as e:
        print("note: no answer box in the Console:", repr(e)[:200], flush=True)
    check("readline() is answered in the Console", answered and wait_file("ark-readline") == "typed-in-console")

    # Connections (krarkode 0.5.7): a DBI connection made inside a function and returned
    # shows in the Session side bar by itself, named after its variable, with its tables
    # and their columns. DBI and RSQLite go into a throwaway library in the check's
    # folder, as the shiny check does, so the user's library is neither used nor changed.
    def r_console(code):
        box = console(tab).locator(CONSOLE_INPUT)
        if not box.is_visible():  # another panel tab (a job's terminal) is in front
            palette(tab, "Focus on Console View")
            box = console(tab).locator(CONSOLE_INPUT)
        box.click()
        box.fill(code)
        box.press("Enter")

    def session_rows():
        rows = tab.locator("[id='workbench.view.extension.krarkode-session'] .monaco-list-row")
        return " | ".join(rows.all_inner_texts())

    def session_row(label):
        rows = tab.locator("[id='workbench.view.extension.krarkode-session'] .monaco-list-row")
        return rows.filter(has=tab.locator(".label-name", has_text=re.compile(f"^{re.escape(label)}$"))).first

    def connections_shown(want, ms=30000):
        for _ in range(ms // 500):
            if (tab.locator(".pane-header", has_text="Connections").count() > 0) == want:
                return True
            tab.wait_for_timeout(500)
        return False

    check("no Connections view while R has no connection", tab.locator(".pane-header", has_text="Connections").count() == 0)
    r_console(f'lib <- "{folder}/rlib"; dir.create(lib, showWarnings = FALSE); .libPaths(c(lib, .Library.site, .Library)); '
              f'install.packages(c("DBI", "RSQLite"), lib = lib, quiet = TRUE); '
              f'writeLines(as.character(requireNamespace("RSQLite", quietly = TRUE)), "{folder}/conn-installed")')
    check("DBI and RSQLite install into a throwaway library", wait_file("conn-installed", 300) == "TRUE")
    r_console(f'shop_db <- (function() {{ db <- DBI::dbConnect(RSQLite::SQLite(), "{folder}/shop.sqlite"); '
              'DBI::dbWriteTable(db, "orders", data.frame(id = 1:3, amount = c(1.5, 2, 3)), overwrite = TRUE); db })()')
    check("a connection returned by a function shows in Connections by itself", connections_shown(True))
    db_row = session_row("shop_db")
    check("named after its variable", db_row.count() > 0 and "shop.sqlite" in db_row.inner_text(), session_rows())
    if db_row.count():
        db_row.click()
        tab.wait_for_timeout(3000)
        orders = session_row("orders")
        check("it lists its tables", orders.count() > 0, session_rows())
        if orders.count():
            orders.click()
            tab.wait_for_timeout(3000)
            check("and a table's columns", session_row("id").count() > 0 and session_row("amount").count() > 0, session_rows())

    # A browser reload restarts VS Code's extension host, but R keeps running: the
    # Console comes back on the same session, and R's next question must still be
    # answered (atelier-45e587c-F1).
    # The Console keeps its transcript in VS Code's workspace state, which the window
    # writes a moment later: a reload right after output can lose the last of it.
    tab.wait_for_timeout(3000)
    tab.reload()
    tab.wait_for_selector(".monaco-workbench .statusbar", timeout=180000)
    tab.wait_for_timeout(8000)  # extensions settle
    tab.locator(".panel .action-label", has_text=re.compile(r"^Console$")).first.click()  # not Debug Console
    con = console(tab)
    shown = con.inner_text(".transcript") if con is not None else ""
    check("after a browser reload, the Console is back on R, idle", con is not None and idle(con), tab.locator(".statusbar").inner_text())
    check("and still shows what ran before it", "ark-readline" in shown, shown[-300:])
    if con is not None:
        con.locator(CONSOLE_INPUT).click()
        con.locator(CONSOLE_INPUT).type(f'.rs.api.documentSaveAll(); writeLines("after-reload", "{folder}/ark-reload")')
        con.locator(CONSOLE_INPUT).press("Enter")
    check("and R's \"save all\" from the Console returns",
          wait_file("ark-reload", 60) == "after-reload", tab.locator(".statusbar").inner_text())
    # The reloaded window asks Ark which connections are open (comm_info).
    check("Connections lists the open connection again after the reload",
          connections_shown(True) and session_row("shop_db").count() > 0, session_rows())
    if con is not None:
        r_console("DBI::dbDisconnect(shop_db)")
    check("dbDisconnect() takes it out of Connections", connections_shown(False))

    # R's debugger (krarkode 0.5.8): a breakpoint in an R file stops R when the code runs
    # from the editor; VS Code's debug UI shows where, the function's variables and its
    # call stack; F10 steps, F5 runs on, and the debug UI goes when R is done.
    debug_file = os.path.join(folder, "ark-debug.R")
    with open(debug_file, "w") as f:
        f.write("summarise_orders <- function(orders) {\n  total <- sum(orders$amount)\n"
                "  n <- nrow(orders)\n  avg <- total / n\n  list(total = total, n = n, avg = avg)\n}\n\n"
                "orders <- data.frame(id = 1:5, amount = c(120, 80, 45, 300, 99))\n"
                "result <- summarise_orders(orders)\n")
    tab.keyboard.press("Escape")
    go_to_file(tab, "ark-debug.R")

    def debug_line(line, key):
        tab.locator(".monaco-editor .view-lines").first.click()
        tab.keyboard.press("Control+Home")
        for _ in range(line - 1):
            tab.keyboard.press("ArrowDown")
        tab.keyboard.press(key)

    def debug_toolbar():
        bar = tab.locator(".debug-toolbar").filter(has=tab.locator(".action-label")).first
        return bar.count() > 0 and bar.is_visible()

    def stopped_at():
        deco = tab.locator(".monaco-editor .debug-top-stack-frame-line").first
        if deco.count() == 0:
            return None
        top = deco.bounding_box()["y"]
        for row in tab.locator(".monaco-editor .margin-view-overlays .line-numbers").all():
            box = row.bounding_box()
            if box and abs(box["y"] - top) < 4:
                return int(row.inner_text().strip())
        return None

    def debug_vars():
        return " | ".join(tab.locator(".debug-variables .monaco-list-row").all_inner_texts())

    def until(cond, ms=20000):
        for _ in range(ms // 300):
            if cond():
                return True
            tab.wait_for_timeout(300)
        return False

    debug_line(3, "F9")
    tab.wait_for_timeout(800)
    check("F9 sets a breakpoint in an R file", tab.locator(".monaco-editor .codicon-debug-breakpoint").count() > 0)
    debug_line(1, "Control+Enter")
    tab.wait_for_timeout(1500)
    check("no debug toolbar while R just runs", not debug_toolbar())
    debug_line(8, "Control+Enter")
    tab.wait_for_timeout(1500)
    debug_line(9, "Control+Enter")
    check("the breakpoint stops R: the debug toolbar, and line 3 marked",
          until(lambda: debug_toolbar() and stopped_at() == 3), f"toolbar={debug_toolbar()} line={stopped_at()}")
    check("Run and Debug shows the function's variables (total = 644)",
          until(lambda: "total" in debug_vars() and "644" in debug_vars()), debug_vars())
    stack = " | ".join(tab.locator(".debug-call-stack .monaco-list-row").all_inner_texts())
    check("and its call stack", "summarise_orders" in stack, stack)
    tab.keyboard.press("F10")
    check("F10 steps to the next line", until(lambda: stopped_at() == 4), f"line={stopped_at()}")
    tab.keyboard.press("F5")
    check("F5 runs on, and the debug UI goes when R is done", until(lambda: not debug_toolbar()))
    debug_line(3, "F9")  # the breakpoint off again
    palette(tab, "View: Show Explorer")  # the side bar Run and Debug took
    palette(tab, "View: Focus Active Editor Group")  # and keys back to the editor

    # testthat in the Test Explorer (krarkode 0.5.9): a package's tests run in an R of
    # their own, each outcome in the tree, a failure at its line. testthat goes into the
    # check's throwaway library, which the package's .Rprofile puts first (as renv would),
    # so the test R finds it and the user's library stays as it was.
    pkg = os.path.join(folder, "shopcalc")
    os.makedirs(os.path.join(pkg, "R"), exist_ok=True)
    os.makedirs(os.path.join(pkg, "tests", "testthat"), exist_ok=True)
    with open(os.path.join(pkg, "DESCRIPTION"), "w") as f:
        f.write("Package: shopcalc\nTitle: Order Totals\nVersion: 0.1.0\nDescription: Sample.\n"
                "License: MIT\nSuggests: testthat (>= 3.0.0)\nConfig/testthat/edition: 3\n")
    with open(os.path.join(pkg, "NAMESPACE"), "w") as f:
        f.write("export(order_total)\n")
    with open(os.path.join(pkg, "R", "totals.R"), "w") as f:
        f.write("order_total <- function(amounts) round(sum(amounts), 2)\n")
    with open(os.path.join(pkg, ".Rprofile"), "w") as f:
        f.write(f'.libPaths(c("{folder}/rlib", .libPaths()))\n')
    r_console(f'install.packages("testthat", lib = "{folder}/rlib", quiet = TRUE); '
              f'writeLines(as.character(requireNamespace("testthat", lib.loc = "{folder}/rlib", quietly = TRUE)), "{folder}/tt-installed")')
    check("testthat installs into the throwaway library", wait_file("tt-installed", 300) == "TRUE")
    with open(os.path.join(pkg, "tests", "testthat", "test-totals.R"), "w") as f:
        f.write('test_that("adds", {\n  expect_equal(order_total(c(1.5, 2.25)), 3.75)\n})\n\n'
                'test_that("wrong on purpose", {\n  expect_equal(order_total(1), 2)\n})\n')
    go_to_file(tab, "test-totals.R")

    def test_rows():
        return " | ".join(r.get_attribute("aria-label") or "" for r in tab.locator(".test-explorer .monaco-list-row").all())

    def ran():
        rows = test_rows()
        return "adds (Passed" in rows and "wrong on purpose (Failed" in rows

    # The command is listed once krarkode knows the file is in a package (a moment after
    # it opens): wait for it rather than run whatever else matches.
    for _ in range(10):
        tab.keyboard.press("Escape")
        tab.keyboard.press("Control+Shift+P")
        tab.wait_for_selector(".quick-input-widget input", timeout=15000)
        tab.keyboard.type("R: Test Package")
        tab.wait_for_timeout(800)
        first = tab.locator(".quick-input-widget .monaco-list-row").first
        if first.count() and first.inner_text().startswith("R: Test Package"):
            tab.keyboard.press("Enter")
            break
        tab.keyboard.press("Escape")
        tab.wait_for_timeout(1000)
    for _ in range(4):  # the tree opens to the file's tests
        for row in tab.locator(".test-explorer .monaco-list-row[aria-expanded='false']").all():
            row.click()
            tab.keyboard.press("ArrowRight")
        if until(ran, 30000):
            break
    tests_ran = until(ran, 120000)
    if not tests_ran:
        tab.screenshot(path=".logs/debug-testthat.png")
        keep_krarkode_logs()
    check("R: Test Package runs the package's tests: one passes, one fails", tests_ran,
          f'{test_rows()}; notifications: {" | ".join(tab.locator(".notification-list-item").all_inner_texts())[:300]}')
    editor_text = " ".join(tab.locator(".editor-group-container .monaco-editor").all_inner_texts())
    check("the failure shows at its line in the test file", "to equal 2" in editor_text, editor_text[-300:])
    palette(tab, "View: Show Explorer")
    palette(tab, "View: Focus Active Editor Group")

    # Quarto's Run Cell sends an R cell to the same Console (the image edits Quarto to
    # use krarkode when the R extension it asks for isn't there), and suggests installing
    # nothing.
    qmd = os.path.join(folder, "cells.qmd")
    with open(qmd, "w") as f:
        f.write(f'---\ntitle: cells\n---\n\n```{{r}}\nwriteLines(paste("from", "quarto"), "{folder}/quarto-cell")\n```\n')
    tab.keyboard.press("Escape")
    go_to_file(tab, "cells.qmd")
    tab.locator(".monaco-editor .view-lines").first.click()
    tab.keyboard.press("Control+Home")
    for _ in range(5):
        tab.keyboard.press("ArrowDown")
    palette(tab, "Quarto: Run Cell")
    ran = wait_file("quarto-cell", 60)
    toasts = " | ".join(tab.locator(".notification-list-item").all_inner_texts())
    if ran != "from quarto":
        tab.screenshot(path=".logs/debug-quarto-r.png")
    check("Quarto's Run Cell runs an R cell in the Ark session", ran == "from quarto", f"{ran!r}; notifications: {toasts[:300]}")
    check("and asks to install no R extension", "R extension" not in toasts and "Install" not in toasts, toasts[:300])

    tab.keyboard.press("Escape")
    palette(tab, "View: Focus Active Editor Group")  # out of the console (Untitled-1 may not survive the reload)

    # The R version (krarkode 0.5.10): the status bar names the running R; with more R
    # versions in the image (R_EXTRA_VERSIONS, in /opt/R), picking one there starts a
    # session on it, and the project keeps it.
    def r_version_item():
        items = tab.locator(".statusbar-item", has_text=re.compile(r"^R \d+\.\d+\.\d+$"))
        return items.first.inner_text().strip() if items.count() else ""
    r_console(f'writeLines(paste(R.version$major, R.version$minor, sep = "."), "{folder}/r-ver"); '
              f'writeLines(list.files("/opt/R"), "{folder}/opt-r")')
    image_r = wait_file("r-ver", 60)
    extra = [v for v in (wait_file("opt-r", 30) or "").split() if v != image_r]
    until(lambda: r_version_item() == f"R {image_r}", 20000)
    check("the status bar names the running R", r_version_item() == f"R {image_r}",
          f"{r_version_item()!r} vs R {image_r}; {tab.locator('.statusbar').inner_text()[:300]}")
    if extra:
        other = extra[0]
        if os.path.exists(os.path.join(folder, "r-ver")):
            os.remove(os.path.join(folder, "r-ver"))
        # A line typed but not sent while the new session comes up goes with it
        # (krarkode 0.5.12; before, it stayed behind in the old session's box: N2).
        line = f'writeLines(paste(R.version$major, R.version$minor, sep = "."), "{folder}/r-ver")'
        console(tab).locator(CONSOLE_INPUT).fill(line)
        tab.locator(".statusbar-item", has_text=f"R {image_r}").first.click()
        rows = tab.locator(".quick-input-widget .monaco-list-row")
        rows.first.wait_for(timeout=20000)
        listed = " | ".join(rows.all_inner_texts())
        check("R: Select R Version lists each R with its version", f"R {other}" in listed and f"R {image_r}" in listed, listed[:300])
        rows.filter(has_text=f"R {other}").first.click()
        until(lambda: r_version_item() == f"R {other}", 120000)
        con = console(tab, 120000)
        check("picking one starts a session on it", con is not None and idle(con) and r_version_item() == f"R {other}",
              tab.locator(".statusbar").inner_text()[:300])
        typed = con.locator(CONSOLE_INPUT).input_value() if con is not None else ""
        check("the line being typed moves to the new session's input", typed == line, repr(typed[:200]))
        if con is not None:
            con.locator(CONSOLE_INPUT).click()
            con.locator(CONSOLE_INPUT).press("End")
            con.locator(CONSOLE_INPUT).press("Enter")
        got = wait_file("r-ver", 60)
        if got != other:
            tab.screenshot(path=".logs/debug-r-version.png")
            keep_krarkode_logs()
        check(f"and runs there, in R {other}", got == other,
              f"{got!r}; console: {(console(tab, 2000).locator('body').inner_text() if console(tab, 2000) else '')[-400:]!r}")
        tab.keyboard.press("Escape")
        palette(tab, "View: Focus Active Editor Group")

    # Background jobs (krarkode 0.6.0): a script in an R of its own, with a copy of the
    # Console's objects in and its own objects back, as RStudio's; and the jobs a
    # package reports through rstudioapi (installed into the throwaway library).
    def job_rows():
        rows = tab.locator("[id='workbench.view.extension.krarkode-session'] .monaco-list-row")
        return " | ".join(r.get_attribute("aria-label") or "" for r in rows.all())

    jobs_dir = os.path.join(folder, "jobs")
    os.makedirs(jobs_dir, exist_ok=True)
    # krarkode's runtime log at info for this project: the jobs steps' log lines are kept
    # (keep_krarkode_logs) when one fails.
    os.makedirs(os.path.join(folder, ".vscode"), exist_ok=True)
    with open(os.path.join(folder, ".vscode", "settings.json"), "w") as f:
        json.dump({"krarkode.logging.runtime": "info"}, f)
    with open(os.path.join(jobs_dir, "fit.R"), "w") as f:
        f.write('cat("job starts in", basename(getwd()), "\\n")\nSys.sleep(2)\nfit_result <- x_in * 2\n')
    r_console(f'x_in <- 21; install.packages("rstudioapi", lib = "{folder}/rlib", quiet = TRUE); '
              f'writeLines(as.character(requireNamespace("rstudioapi", lib.loc = "{folder}/rlib", quietly = TRUE)), "{folder}/rsapi-installed")')
    check("rstudioapi installs into the throwaway library", wait_file("rsapi-installed", 300) == "TRUE")
    tab.keyboard.press("Escape")
    go_to_file(tab, "fit.R")
    palette(tab, "R: Source as Background Job")
    choice = tab.locator(".quick-input-widget .monaco-list-row").filter(has_text="copy its objects back").first
    try:
        choice.wait_for(timeout=30000)
    except Exception:
        tab.screenshot(path=".logs/debug-jobs-pick.png")
        keep_krarkode_logs()
        palette(tab, "Notifications: Show Notifications")
        tab.wait_for_timeout(1500)
        print("DEBUG notifications:", " | ".join(tab.locator(".notifications-center .notification-list-item").all_inner_texts())[:1500], flush=True)
        raise
    choice.click()
    ok_job = until(lambda: "fit.R, Succeeded" in job_rows(), 90000)
    if not ok_job:
        tab.screenshot(path=".logs/debug-jobs.png")
        keep_krarkode_logs()
    check("R: Source as Background Job runs the script and it succeeds", ok_job, job_rows()[:300])
    # The terminal draws on a canvas.
    term_tab = tab.locator(".panel", has_text="Job: fit.R").count() > 0
    # (xterm writes its rows into the page in screen reader mode: on for a moment.)
    palette(tab, "Toggle Screen Reader Accessibility Mode")
    tab.wait_for_timeout(1500)
    term = " ".join(tab.locator(".xterm-accessibility-tree").all_inner_texts())
    palette(tab, "Toggle Screen Reader Accessibility Mode")
    if "job starts in" not in term:
        tab.screenshot(path=".logs/debug-jobs-term.png")
    palette(tab, "Focus on Console View")
    check("the job's terminal is named after it", term_tab)
    check("its output shows in a terminal of its own, run in the script's folder", "job starts in jobs" in term, term[-300:])
    r_console(f'writeLines(as.character(fit_result), "{folder}/job-result")')
    check("its objects are copied back to the Console's session (made from a copied object)",
          wait_file("job-result", 30) == "42")

    r_console(f'library(rstudioapi, lib.loc = "{folder}/rlib"); '
              f'dl <- jobAdd("Download", progressUnits = 4L, running = TRUE, autoRemove = FALSE); '
              f'jobSetProgress(dl, 2L); jobSetStatus(dl, "file 2 of 4"); '
              f'writeLines("cat(\'from rstudioapi\\\\n\')", "{folder}/jobs/api.R"); '
              f'api_job <- jobRunScript("{folder}/jobs/api.R", name = "API script")')
    ok_api = until(lambda: "Download, Running · 50%" in job_rows() and "file 2 of 4" in job_rows()
                   and "API script, Succeeded" in job_rows(), 60000)
    if not ok_api:
        tab.screenshot(path=".logs/debug-jobs-api.png")
        keep_krarkode_logs()
    check("rstudioapi's jobAdd, jobSetProgress and jobRunScript show in Background Jobs", ok_api, job_rows()[:400])
    r_console(f'jobSetState(dl, "succeeded"); writeLines(jobGetState(api_job), "{folder}/api-state")')
    check("and jobGetState() knows the script job succeeded", wait_file("api-state", 30) == "succeeded")
    # A browser reload restarts the extension host: a job running then keeps running, and
    # is listed again, and its end is seen.
    with open(os.path.join(jobs_dir, "slow.R"), "w") as f:
        f.write(f'Sys.sleep(15)\nwriteLines("slow-done", "{folder}/slow-done")\n')
    r_console(f'slow_job <- jobRunScript("{folder}/jobs/slow.R", name = "Slow job")')
    running = until(lambda: "Slow job, Running" in job_rows(), 30000)
    tab.reload()
    tab.wait_for_selector(".monaco-workbench .statusbar", timeout=180000)
    tab.wait_for_timeout(5000)
    listed = until(lambda: "Slow job, Running" in job_rows() or "Slow job, Succeeded" in job_rows(), 30000)
    done = until(lambda: "Slow job, Succeeded" in job_rows(), 60000)
    if not (running and listed and done):
        tab.screenshot(path=".logs/debug-jobs-reload.png")
    check("a job running when the browser reloads is listed again, and ends as it should",
          running and listed and done and wait_file("slow-done", 10) == "slow-done",
          f"running before: {running}, listed after: {listed}, done: {done}; {job_rows()[:300]}")
    tab.keyboard.press("Escape")
    palette(tab, "View: Focus Active Editor Group")

    # A Python session next to R's, as in Positron: the Console's "+" asks which
    # language. The image's Python has ipykernel (a fresh .venv would offer to install it).
    con = console(tab)
    if con is not None:
        con.locator("button[aria-label='New session']").click()
        tab.locator(".quick-input-widget .monaco-list-row", has_text="Python").first.click()
    py = None
    for _ in range(240):
        py = con and next(iter(frames_with(tab, "textarea[aria-label='Python console input']")), None)
        if py is not None:
            break
        tab.wait_for_timeout(500)
    check("the Console's + starts a Python session", py is not None and idle(py), tab.locator(".statusbar").inner_text())
    if py is not None:
        py.locator("textarea[aria-label='Python console input']").fill('py_answer = 6 * 7\nprint("py", py_answer)')
        py.locator("textarea[aria-label='Python console input']").press("Enter")
        # The dot may still be idle from before the run: wait for the output itself.
        for _ in range(120):
            shown = py.inner_text("body")
            if "py 42" in shown:
                break
            tab.wait_for_timeout(500)
        check("and runs Python code", "py 42" in shown, shown[-300:])
        check("Variables follows it: py_answer", frame_text(tab, "py_answer") is not None)
        # Interactive HTML (here inline script, as Bokeh's and Altair's pages are) goes to
        # the Viewer, and its script runs there.
        box = py.locator("textarea[aria-label='Python console input']")
        box.fill("from IPython.display import HTML\nHTML(\"<p id=v>viewer</p><script>document.getElementById('v').textContent = 'viewer-' + 'ran-js'</script>\")")
        box.press("Enter")
        check("interactive HTML shows in the Viewer, its script run", frame_text(tab, "viewer-ran-js", 60000) is not None)
        check("the status bar names it", tab.locator(".statusbar-item:has-text('Python: Idle')").count() > 0, tab.locator(".statusbar").inner_text())
    # Quarto's Run Cell sends a Python cell there too, without asking for Jupyter.
    pyqmd = os.path.join(folder, "snake.qmd")
    with open(pyqmd, "w") as f:
        f.write(f'---\ntitle: py\njupyter: python3\n---\n\n```{{python}}\nopen("{folder}/quarto-py-cell", "w").write("from " + "python")\n```\n')
    # Opened from the Explorer: keys typed now would go to the Console, which has focus.
    tab.locator(".explorer-folders-view .monaco-list-row", has_text="snake.qmd").first.click(timeout=30000)
    check("the Quarto document opens", wait_tab(tab, "snake.qmd", 15000))
    palette(tab, "View: Focus Active Editor Group")
    tab.keyboard.press("Control+Home")
    for _ in range(6):
        tab.keyboard.press("ArrowDown")
    palette(tab, "Quarto: Run Cell")
    ran = wait_file("quarto-py-cell", 90)
    if ran is None:
        tab.screenshot(path=".logs/debug-quarto-python.png")
    toasts = " | ".join(tab.locator(".notification-list-item").all_inner_texts())
    check("Quarto's Run Cell runs a Python cell in the Python session", ran == "from python", f"{ran!r}; notifications: {toasts[:300]}")
    check("and asks to install no Jupyter extension", "Jupyter" not in toasts, toasts[:300])
    tab.keyboard.press("Escape")
    palette(tab, "View: Focus Active Editor Group")

    # Python: a project's environment, as Positron finds it. Create it from the
    # palette, as the Python extension offers: Venv, with the image's Python.
    palette(tab, "Python: Create Environment")
    tab.locator(".quick-input-widget .monaco-list-row", has_text="Venv").first.click()
    # The image's Python: its row's description is the path. It may also be listed as
    # /bin/python (the same file, /bin links to /usr/bin), so match the text exactly.
    tab.locator(".quick-input-widget .monaco-list-row").get_by_text(re.compile(r"^/usr/bin/python3?$")).first.click()
    # lexists: .venv/bin/python links to the container's Python, not the host's.
    for _ in range(240):  # pip is upgraded inside it: slow without a nearby mirror
        if os.path.lexists(folder + "/.venv/bin/python"):
            break
        tab.wait_for_timeout(1000)
    check("Create Environment makes .venv in the project", os.path.lexists(folder + "/.venv/bin/python"), str(os.listdir(folder)))
    check("and selects it", python_is(tab, "('.venv': venv)", 240000), tab.locator(".statusbar").inner_text())
    note = terminal_note(tab, "terminal-1.txt")
    check("a new terminal runs the project's python", note == f"{folder}/.venv {folder}/.venv/bin/python", note)

    # The Data Explorer for Python, as R's View(): pandas and polars installed into the
    # project's .venv from that terminal (as a user would: the image's Python has
    # neither), then a Python session on .venv, the project's Python.
    tab.locator(".terminal-wrapper.active .xterm").first.click()
    tab.keyboard.type("pip install -q --disable-pip-version-check ipykernel pandas polars"
                      f" && echo ok > {folder}/pip-done || echo failed > {folder}/pip-done\n")
    installed = wait_file("pip-done", 600)
    check("pandas and polars install into .venv", installed == "ok", str(installed))
    palette(tab, "View: Focus Active Editor Group")
    palette(tab, "Krarkode: Create Python Session")
    venv_py = None
    for _ in range(240):
        frames = frames_with(tab, "textarea[aria-label='Python console input']")
        if frames and idle(frames[-1], 1000):
            box = frames[-1].locator("textarea[aria-label='Python console input']")
            box.fill("import sys; print('prefix', sys.prefix)")
            box.press("Enter")
            if frame_text(tab, f"prefix {folder}/.venv", 10000) is not None:
                venv_py = frames[-1]
                break
        tab.wait_for_timeout(500)
    check("a Python session starts on .venv", venv_py is not None, tab.locator(".statusbar").inner_text())
    if venv_py is not None:
        box = venv_py.locator("textarea[aria-label='Python console input']")
        for lib, code in (
            ("polars", 'import polars as pl\nplf = pl.DataFrame({"city": ["Oslo", None, "Bergen"], "temp": [3.5, 7.0, None]})'),
            ("pandas", 'import pandas as pd\npdf = pd.DataFrame({"city": ["Tromsø", "Bodø"], "temp": [-4.5, 1.25]})'),
        ):
            name = "plf" if lib == "polars" else "pdf"
            box.fill(f"{code}\n%view {name}")
            box.press("Enter")
            check(f"%view opens a {lib} DataFrame in the Data Explorer", wait_tab(tab, f"Data: {name}", 60000), str(tabs(tab)))
            # The grid's frame (the Console's echo of the code has the same words).
            want = ["Bergen", "NULL", "3.50"] if lib == "polars" else ["Tromsø", "-4.50", "1.25"]
            grid = ""
            for _ in range(60):
                grids = frames_with(tab, "#table-header .header-cell")
                grid = " ".join(f.evaluate("() => document.body.innerText") for f in grids)
                if all(w in grid for w in want):
                    break
                tab.wait_for_timeout(500)
            check(f"and shows its rows ({lib})", all(w in grid for w in want), grid[:300])
            # Code: the table's own library only, and code that sorts as the view does.
            target = next((f for f in grids if all(w in f.evaluate("() => document.body.innerText") for w in want)), None)
            syntaxes, converted = convert_code(tab, target) if target else ([], "")
            sort = (f"{name}_view = {name}.sort('temp'" if lib == "polars"
                    else f"{name}_view = {name}.sort_values(by='temp'")
            check(f"Code converts the sort to {lib} code", syntaxes == [f"Python ({lib})"] and converted.startswith(sort),
                  f"{syntaxes} {converted!r}")
            tab.keyboard.press("Escape")

    # Notebooks (krarkode 0.5.6): a .ipynb runs with krarkode's kernel (ipykernel in
    # the project's .venv, Ark for R), picked by itself, outputs inline; after an error
    # a Run All stops. Saving keeps the outputs. The needles are computed by the cells,
    # so the cells' own source (also on the page) doesn't match them.
    def notebook(language, sources):
        meta = ({"kernelspec": {"name": "python3", "display_name": "Python 3", "language": "python"},
                 "language_info": {"name": "python"}} if language == "python" else
                {"kernelspec": {"name": "ir", "display_name": "R", "language": "R"}, "language_info": {"name": "R"}})
        return {"nbformat": 4, "nbformat_minor": 5, "metadata": meta,
                "cells": [{"cell_type": "code", "id": f"c{i}", "metadata": {}, "execution_count": None,
                           "outputs": [], "source": src} for i, src in enumerate(sources)]}

    def outputs_text():
        texts = []
        for f in tab.frames[1:]:
            try:
                texts.append(f.evaluate("() => document.body ? document.body.innerText : ''"))
            except Exception:
                pass
        return "\n".join(texts)

    notebooks = [
        ("python", "nb-check-py.ipynb", "Python",
         ["nb_var_py = 6 * 7",
          "print('nb-py-' + str(6 * 7))",
          "import pandas as pd\npd.DataFrame({'city': ['Os' + 'lo', 'Ber' + 'gen'], 'temp': [3.5, 7.25]})",
          "raise ValueError('nb-' + 'boom')",
          "print('never-' + 'run')"],
         ["nb-py-42", "Oslo", "Bergen", "nb-boom"]),
        ("r", "nb-check-r.ipynb", "R (Ark)",
         ["nb_var_r <- 6 * 7",
          "cat('nb-r-', 6 * 7, ' on R ', paste('v', R.version$major, R.version$minor, sep = '.'), '\\n', sep = '')",
          "head(mtcars, 3)",
          "plot(mpg ~ wt, data = mtcars)",
          "stop('r-', 'boom')",
          "cat('never-', 'run', sep = '')"],
         # The project's R (krarkode 0.6.1): the one picked above, if the image has two,
         # kept across the browser reload in the jobs step.
         ["nb-r-42", f"on R v.{extra[0] if extra else image_r}", "Mazda RX4 Wag", "r-boom"]),
    ]
    for language, name, label, sources, want in notebooks:
        path = os.path.join(folder, name)
        with open(path, "w") as f:
            json.dump(notebook(language, sources), f)
        # From the Explorer: Go to File's search doesn't find a file this new.
        tab.keyboard.press("Escape")
        tab.locator(".explorer-folders-view .monaco-list-row", has_text=name).first.dblclick(timeout=30000)
        wait_tab(tab, name, 30000)
        tab.wait_for_timeout(4000)
        kernel = " ".join(tab.locator(".kernel-label").all_inner_texts())
        if label not in kernel:
            tab.screenshot(path=f".logs/debug-notebook-{language}.png")
        check(f"a {language} notebook gets krarkode's kernel by itself", label in kernel, f"{kernel!r} {tabs(tab)}")
        palette(tab, "Notebook: Run All")
        # Collected while scrolling: VS Code unrenders the outputs scrolled out of view.
        text = ""
        for i in range(120):
            tab.mouse.move(900, 500)
            tab.mouse.wheel(0, -20000 if i % 8 == 0 else 500)
            tab.wait_for_timeout(500)
            text += "\n" + outputs_text()
            if all(w in text for w in want):
                break
            tab.wait_for_timeout(500)
        shown_all = all(w in text for w in want)
        check(f"Run All shows its outputs inline ({language})", shown_all, str({w: w in text for w in want}))
        check(f"and stops at the error ({language})", "never-run" not in text)
        if language == "r":
            img = 0
            for f in tab.frames[1:]:
                try:
                    img += f.evaluate("() => [...document.querySelectorAll('img')].filter(i => i.naturalWidth > 100).length")
                except Exception:
                    pass
            check("an R plot draws in the notebook", img > 0)
        # Variables follows the notebook's kernel while it is the active editor (krarkode
        # 0.6.1), named in the view's title; a text editor brings back the Console's
        # session. Checked before saving: a save can put a compare editor in front.
        nb_var = "nb_var_py" if language == "python" else "nb_var_r"

        def variables_text():
            # The Variables view's webview: the frame with its filter box.
            for f in tab.frames:
                try:
                    if f.locator("input[placeholder='filter']").count():
                        return f.evaluate("() => document.body.innerText")
                except Exception:
                    pass
            return ""

        def title():
            return " ".join(tab.locator("[id='workbench.view.extension.krarkode-session'] .pane-header", has_text="Variables").all_inner_texts())

        seen = until(lambda: nb_var in variables_text() and name in title(), 30000)
        if not seen:
            tab.screenshot(path=f".logs/debug-notebook-vars-{language}.png")
            keep_krarkode_logs()
        check(f"Variables shows the notebook's variables, named after it ({language})", seen, f"{title()[:100]} | {variables_text()[:200]}")
        go_to_file(tab, "fit.R")
        back = until(lambda: "NAME" in variables_text() and nb_var not in variables_text(), 30000)
        if not back:
            tab.screenshot(path=f".logs/debug-notebook-vars-back-{language}.png")
            keep_krarkode_logs()
        check(f"and the Console session's again when a text editor is in front ({language})", back, variables_text()[:200])
        tab.keyboard.press("Control+W")  # fit.R: the notebook is in front again
        tab.wait_for_timeout(1500)
        palette(tab, "File: Save")
        tab.wait_for_timeout(3000)
        with open(path) as f:
            saved = json.load(f)
        if not shown_all:
            # What the kernel sent, as saved, against what the page showed.
            with open(f".logs/debug-notebook-{language}.ipynb", "w") as f:
                json.dump(saved, f)
            tab.screenshot(path=f".logs/debug-notebook-{language}-outputs.png")
            keep_krarkode_logs()
        counts = [c.get("execution_count") for c in saved["cells"]]
        kinds = {o.get("output_type") for c in saved["cells"] for o in c.get("outputs", [])}
        check(f"saving keeps the outputs ({language})",
              counts[:3] == [1, 2, 3] and {"stream", "execute_result" if language == "python" else "display_data", "error"} <= kinds,
              f"{counts} {sorted(kinds)}")
        tab.keyboard.press("Control+W")
        tab.wait_for_timeout(1500)

    # Ports (remote.autoForwardPortsSource: output): the kernels' own ports, R's and
    # Python's both running now, aren't forwarded; a server started in a terminal is,
    # with VS Code's "open in browser" notice. From /tmp: the folder's own files mustn't
    # shadow the standard library.
    def forwarded():
        palette(tab, "Ports: Focus on Ports View")
        tab.wait_for_timeout(2500)
        rows = tab.locator("[id='~remote.forwardedPortsContainer'] .monaco-list-row, .ports-view .monaco-list-row")
        return [" ".join(t.split()) for t in rows.all_inner_texts() if "Add Port" not in t]

    kernels = forwarded()
    check("no kernel port is forwarded", kernels == [], str(kernels)[:300])
    palette(tab, "Terminal: Create New Terminal")
    tab.wait_for_timeout(5000)
    tab.locator(".terminal-wrapper.active .xterm").first.click()
    tab.keyboard.type("cd /tmp && python3 -m http.server 8622\n")
    notice = ""
    for _ in range(40):
        notice = " ".join(tab.locator(".notification-toast").all_inner_texts())
        if "8622" in notice:
            break
        tab.wait_for_timeout(500)
    if "port 8622 is available" not in notice:
        tab.screenshot(path=".logs/debug-ports.png")
    check("a server started in a terminal gets the open-in-browser notice", "port 8622 is available" in notice, notice[:300])
    served = forwarded()
    check("and is forwarded", any(row.startswith("8622 ") and "/proxy/8622/" in row for row in served), str(served)[:300])
    tab.close()  # the server stops with the suspend below

    # Through a suspend and resume.
    pg.goto(main + "/")
    sid = pg.locator("li[id^='s-']").first.get_attribute("id")[2:]
    pg.click(f"#s-{sid} details.more summary")
    pg.click(f"#s-{sid} a:has-text('Suspend')")
    pg.wait_for_selector("dialog[open]")
    pg.click("dialog button:has-text('Suspend session')")
    try:
        pg.wait_for_function(f"() => document.querySelector('#s-{sid}').innerText.includes('by you')", timeout=120000)
        suspended = True
    except Exception:
        suspended = False
    check("the session suspends", suspended, pg.inner_text(f"#s-{sid}"))
    tab = open_ide(ctx, lambda: pg.click(f"#s-{sid} button:has-text('Resume')"))
    if tab:
        # A terminal opened at once, as an eager user would: it gets the project's
        # environment once the Python extension is up.
        note = terminal_note(tab, "terminal-2.txt", settle=45000)
        check("after resume, a terminal opened at once uses .venv", note == f"{folder}/.venv {folder}/.venv/bin/python", note)
    check("after resume, .venv is still the project's Python", tab is not None and python_is(tab, "('.venv': venv)"), tab and tab.locator(".statusbar").inner_text())
    if tab:
        tab.close()

    # Quit: removes the per-session data folder (Ark's session files with it). A new
    # session on the same folder finds .venv again by itself.
    check("Quit removes the session", quit_all(pg))
    tab = start(ctx, pg)
    check("a new session on the folder picks .venv by itself", tab is not None and python_is(tab, "('.venv': venv)"), tab and tab.locator(".statusbar").inner_text())
    if tab:
        tab.close()
    check("Quit removes the new session", quit_all(pg))
    browser.close()

sys.exit(1 if failed else 0)
