"""R in the VS Code site image, through Atelier, in headless Chromium: the way Positron
does it, View() opens the data explorer and plot() the plots pane. Prints "ok <check>"
or "FAIL <check>: why"; exit status 1 if anything failed. Never prints the dev
password. Run by FLOWS=vscode scripts/browser-check.sh.

Usage: vscode.py <atelier log> <port> <user>

Nothing is saved into the home folder: the R file stays untitled. Ark keeps its
session files in the per-session data folder, which quitting removes.
"""
import os
import re
import sys

from playwright.sync_api import sync_playwright

log, port, user = sys.argv[1], sys.argv[2], sys.argv[3]
main = f"http://localhost:{port}"
sessions = f"http://sessions.localhost:{port}"
password = re.search(r"password (\S+) \(new each start\)", open(log).read()).group(1)
failed = False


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
    pg.click("a:has-text('New session')")
    pg.wait_for_selector("dialog[open] form[action='/start']")
    pg.check("input[name=ide][value=code-server]")
    pg.fill("dialog input[name=folder]", "~/" + os.environ["ATELIER_CHECK_FOLDER"])
    with ctx.expect_page() as opened:
        pg.click("button:has-text('Start session')")
    tab = opened.value
    try:
        tab.wait_for_url(re.compile(re.escape(sessions) + r"/s/([a-z0-9]+)/"), timeout=180000)
        tab.wait_for_selector(".monaco-workbench .statusbar", timeout=180000)
        up = True
    except Exception:
        up = False
    check("VS Code opens", up, tab.url)
    if not up:
        sys.exit(1)
    tab.wait_for_timeout(5000)  # extensions settle

    # Workspace trust is per browser: a fresh one starts in Restricted Mode, where R
    # doesn't run. Trust the folder, as a user would.
    if tab.locator(".statusbar-item:has-text('Restricted Mode')").count():
        tab.locator(".statusbar-item:has-text('Restricted Mode')").first.click()
        tab.locator(".workspace-trust-editor .monaco-button:has-text('Trust')").first.click()
        tab.wait_for_timeout(3000)
        tab.keyboard.press("Control+W")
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

    # The first run starts an Ark session (about a minute on a slow host).
    run_line(tab, 1)
    try:
        tab.wait_for_selector(".statusbar-item:has-text('Ark: R Idle')", timeout=180000)
        ark = True
    except Exception:
        ark = False
    check("running a line starts an Ark session", ark, tab.locator(".statusbar").inner_text())

    run_line(tab, 2)
    check("View(x) opens the data explorer", wait_tab(tab, "Data: x", 60000), str(tabs(tab)))
    grid = ""
    for f in tab.frames:
        try:
            text = f.evaluate("() => document.body ? document.body.innerText : ''")
        except Exception:
            continue
        if "20x11" in text and "mpg" in text:
            grid = text
    check("the data explorer shows x's rows and columns", "Mazda" in grid and "qsec" in grid, grid[:300])

    run_line(tab, 3)
    check("plot() opens the plots pane", wait_tab(tab, "Ark Plots", 60000), str(tabs(tab)))
    img = 0
    for _ in range(30):
        for f in tab.frames:
            try:
                img = max(img, f.evaluate("() => [...document.querySelectorAll('img')].filter(i => i.naturalWidth > 100).length"))
            except Exception:
                pass
        if img:
            break
        tab.wait_for_timeout(1000)
    check("the plots pane shows the plot", img > 0)

    # Quit: removes the per-session data folder (Ark's session files with it).
    pg.goto(main + "/")
    pg.click("li[id^='s-'] details.more summary")
    pg.click("li[id^='s-'] a:has-text('Quit')")
    pg.wait_for_selector("dialog[open]")
    pg.click("dialog button:has-text('Quit session')")
    try:
        pg.wait_for_function("() => document.querySelector('main').innerText.includes('No sessions yet')", timeout=120000)
        quit_ok = True
    except Exception:
        quit_ok = False
    check("Quit removes the session", quit_ok)
    browser.close()

sys.exit(1 if failed else 0)
