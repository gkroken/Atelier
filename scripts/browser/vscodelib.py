"""Shared by the VS Code browser checks (vscode.py, vscode_r.py): the session, the
palette, the Console and the check lines. Reads the same arguments as they do:
<atelier log> <port> <user>, and ATELIER_CHECK_FOLDER."""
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
# The modifier VS Code's keys use: Control, or Meta when the flow plays a Mac browser
# (vscode_r.py's second pass sets it; VS Code takes the OS from the user agent).
MOD = "Control"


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
    tab.keyboard.press(MOD + "+Shift+P")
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
        tab.keyboard.press(MOD + "+W")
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
