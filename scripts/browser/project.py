"""A real project's Shiny app, run the way its developers run it, in RStudio and in
VS Code through Atelier's session URL, in Chromium.

Run by scripts/browser-check.sh (FLOWS=project): the arguments are Atelier's log (for
the dev password), its port and the user. Settings, from the environment:
  ATELIER_CHECK_PROJECT  the project's folder, relative to the home folder: the
                         session starts there
  ATELIER_CHECK_RUN      R code that starts the app, run from the folder (default
                         golem's dev/run_dev.R, its last value printed as running it
                         line by line does: a golem app starts when printed)
  ATELIER_CHECK_RLIB     a library to put first, for packages the project needs that
                         the user's own library doesn't have (optional)
  ATELIER_CHECK_IDES     rstudio,code-server (the default) or one of them
  ATELIER_CHECK_QUIT_BUSY  1: in RStudio, quit as soon as the app connects, while R is
                         still busy with its first load
In each IDE, checks that the app opens, that its websocket is connected, that it
settles, and that none of its outputs shows an error. A screenshot of each app goes
to ATELIER_CHECK_SHOTS. The check writes nothing into the project; the run script may.
"""
import os
import re
import sys

from playwright.sync_api import sync_playwright

log, port, user = sys.argv[1], sys.argv[2], sys.argv[3]
main = f"http://localhost:{port}"
sessions = f"http://sessions.localhost:{port}"
password = re.search(r"password (\S+) \(new each start\)", open(log).read()).group(1)
project = os.environ["ATELIER_CHECK_PROJECT"].strip("/")
folder = os.path.join(os.path.expanduser("~"), project)
shots = os.environ.get("ATELIER_CHECK_SHOTS", "/tmp")
ides = os.environ.get("ATELIER_CHECK_IDES", "rstudio,code-server").split(",")
rlib = os.environ.get("ATELIER_CHECK_RLIB", "")
code = os.environ.get("ATELIER_CHECK_RUN", 'print(source("dev/run_dev.R")$value)')
run = (f'.libPaths(c("{rlib}", .libPaths())); ' if rlib else "") + f'setwd("{folder}"); {code}'
name = os.path.basename(folder)
failed = False


def check(what, ok, why=""):
    global failed
    print(("ok " if ok else "FAIL ") + what + ("" if ok else ": " + why), flush=True)
    failed |= not ok


def note(*a):
    print("note:", *a, flush=True)


CONNECTED = "() => !!(window.Shiny && Shiny.shinyapp && Shiny.shinyapp.isConnected && Shiny.shinyapp.isConnected())"


def app_frame(pages, ms):
    """The frame, in any page (a viewer pane's iframe, a new tab), whose Shiny app has
    a connected websocket; or None."""
    for _ in range(ms // 1000):
        for page in pages():
            for fr in page.frames:
                try:
                    if fr.evaluate(CONNECTED):
                        return fr
                except Exception:
                    pass
        pages()[0].wait_for_timeout(1000)
    return None


def settles(fr, ide):
    """Waits, up to 3 min, until some outputs have content and the app isn't busy, then
    reports its outputs and their errors. (Right after connecting, an app can be idle
    before its first recalculation: not busy, nothing filled yet.)"""
    try:
        fr.wait_for_function("""() => !document.documentElement.classList.contains('shiny-busy') &&
          [...document.querySelectorAll('.shiny-bound-output')].some(e => e.innerHTML.trim())""", timeout=180000, polling=1000)
        fr.page.wait_for_timeout(5000)
        fr.wait_for_function("() => !document.documentElement.classList.contains('shiny-busy')", timeout=120000)
    except Exception:
        pass
    state = fr.evaluate("""() => ({
      outputs: document.querySelectorAll('.shiny-bound-output').length,
      filled: [...document.querySelectorAll('.shiny-bound-output')].filter(e => e.innerHTML.trim()).length,
      errors: [...document.querySelectorAll('.shiny-output-error:not(.shiny-output-error-validation)')]
                .map(e => (e.id || '?') + ': ' + e.innerText.trim().slice(0, 120)),
      connected: Shiny.shinyapp.isConnected(),
      title: document.title })""")
    note(f"{ide}: {state['title']!r}, {state['filled']} of {state['outputs']} outputs filled")
    check(f"the app settles in {ide} with outputs filled", state["filled"] > 0, str(state))
    check(f"no output shows an error in {ide}", not state["errors"], "; ".join(state["errors"])[:600])
    check(f"the websocket is still connected in {ide}", state["connected"])
    try:
        fr.page.screenshot(path=os.path.join(shots, f"project-{name}-{ide}.png"))
    except Exception:
        pass


def start(ctx, pg, ide):
    pg.goto(main + "/")
    pg.click("a:has-text('New session')")
    pg.wait_for_selector("dialog[open] form[action='/start']")
    pg.check(f"input[name=ide][value={ide}]")
    pg.fill("dialog input[name=folder]", "~/" + project)
    with ctx.expect_page() as opened:
        pg.click("button:has-text('Start session')")
    tab = opened.value
    try:
        tab.wait_for_url(re.compile(re.escape(sessions) + r"/s/([a-z0-9]+)/"), timeout=180000)
    except Exception:
        return None
    return tab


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


def rstudio(ctx, pg, pages):
    tab = start(ctx, pg, "rstudio")
    check("RStudio opens", tab is not None)
    if tab is None:
        return
    try:
        tab.wait_for_selector("#rstudio_console_input", timeout=180000)
        tab.wait_for_timeout(3000)
        logs = [l for l in tab.inner_text("#rstudio_console_output").splitlines() if "[rsession-" in l]
        check("the R console shows no RStudio log lines", not logs, " / ".join(logs)[:400])
        tab.click("#rstudio_console_input")
        tab.keyboard.type(run + "\n")
        fr = app_frame(pages, 300000)
        check("the app opens in RStudio, websocket connected", fr is not None)
        if fr is None:
            note("RStudio console:", tab.inner_text("#rstudio_console_output")[-1500:].replace("\n", " / "))
            tab.screenshot(path=os.path.join(shots, f"project-{name}-rstudio-failed.png"))
        else:
            note("RStudio app at", fr.url)
            if os.environ.get("ATELIER_CHECK_QUIT_BUSY"):
                return  # quit at once, while the app is still busy with its first load
            settles(fr, "RStudio")
            console = tab.inner_text("#rstudio_console_output")
            note("RStudio console tail:", console[-600:].replace("\n", " / "))
    except Exception as e:
        check("RStudio runs the app", False, repr(e)[:300])


def vscode(ctx, pg, pages):
    tab = start(ctx, pg, "code-server")
    check("VS Code opens", tab is not None)
    if tab is None:
        return
    try:
        tab.wait_for_selector(".monaco-workbench .statusbar", timeout=180000)
        tab.wait_for_timeout(5000)
        if tab.locator(".statusbar-item:has-text('Restricted Mode')").count():
            tab.locator(".statusbar-item:has-text('Restricted Mode')").first.click()
            tab.locator(".workspace-trust-editor .monaco-button:has-text('Trust')").first.click()
            tab.wait_for_timeout(3000)
            tab.keyboard.press("Control+W")
        tab.keyboard.press("Escape")
        tab.keyboard.press("Control+Shift+P")
        tab.wait_for_selector(".quick-input-widget input", timeout=15000)
        tab.keyboard.type("Create: R File")
        tab.wait_for_timeout(800)
        tab.keyboard.press("Enter")
        tab.wait_for_timeout(2000)
        tab.locator(".monaco-editor .view-lines").first.click()
        tab.keyboard.type("1 + 1\n" + run + "\n")
        # The first Ctrl+Enter starts the R console; the app's line goes once it's idle.
        tab.keyboard.press("Control+Home")
        tab.keyboard.press("Control+Enter")
        tab.wait_for_selector(".statusbar-item:has-text('Ark: R Idle')", timeout=180000)
        tab.wait_for_timeout(5000)
        tab.keyboard.press("Escape")
        tab.locator(".monaco-editor .view-lines").first.click()
        tab.keyboard.press("Control+Home")
        tab.keyboard.press("ArrowDown")
        tab.keyboard.press("Control+Enter")
        opened = None
        try:
            btn = tab.locator(".notifications-toasts .monaco-button:has-text('Open in Browser')").first
            btn.wait_for(timeout=90000)
            with ctx.expect_page(timeout=30000) as newtab:
                btn.click()
            opened = newtab.value
        except Exception as e:
            note("no Open in Browser notification:", repr(e)[:200])
        # Not a failure: VS Code doesn't toast every port (a fixed one in the Shiny check
        # does; golem's random high ports here don't); the Ports view lists them all.
        note("VS Code's Open in Browser toast:", "shown" if opened is not None else "not shown")
        if opened is None:
            # The Ports view lists what VS Code forwards (the terminal is a canvas). An
            # app that loads a lot first (golem's document_and_reload) takes minutes.
            tab.locator(".panel .action-label:has-text('Ports')").first.click()
            m = []
            for _ in range(105):
                m = re.findall(r"\b(\d{4,5})\b", tab.inner_text(".panel"))
                if m:
                    break
                tab.wait_for_timeout(2000)
            note("VS Code's Ports view:", m[:5])
            if m:
                opened = ctx.new_page()
                opened.goto(tab.url.split("?")[0] + f"proxy/{m[0]}/")
            else:
                tab.locator(".panel .action-label:has-text('Terminal')").first.click()
                tab.wait_for_timeout(1000)
        fr = app_frame(lambda: [opened], 120000) if opened else None
        check("the app opens in VS Code, websocket connected", fr is not None)
        if fr is None:
            tab.screenshot(path=os.path.join(shots, f"project-{name}-vscode-failed.png"))
        else:
            note("VS Code app at", fr.url)
            settles(fr, "VS Code")
    except Exception as e:
        check("VS Code runs the app", False, repr(e)[:300])
        tab.screenshot(path=os.path.join(shots, f"project-{name}-vscode-failed.png"))


with sync_playwright() as p:
    browser = p.chromium.launch()
    ctx = browser.new_context(viewport={"width": 1600, "height": 1000})
    pg = ctx.new_page()
    pg.goto(main + "/signin")
    pg.fill("input[name=user]", user)
    pg.fill("input[name=password]", password)
    pg.click("button:has-text('Sign in')")
    pg.wait_for_url(main + "/")
    pages = lambda: [t for t in ctx.pages if t is not pg]
    for ide in ides:
        (rstudio if ide == "rstudio" else vscode)(ctx, pg, pages)
        check(f"quit the {ide} session", quit_all(pg))
        for t in pages():
            t.close()
    browser.close()
sys.exit(1 if failed else 0)
