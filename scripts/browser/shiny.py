"""A Shiny app in RStudio and in VS Code, through Atelier's session URL, in Chromium.

Run by scripts/browser-check.sh (FLOWS=shiny): the arguments are Atelier's log (for
the dev password), its port and the user. In each IDE, runs a two-widget app from the
check's folder and checks that it opens and that its websocket works: typing in the
input changes the output, which only the server can do.
"""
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

with open(os.path.join(folder, "app.R"), "w") as f:
    f.write('''library(shiny)
ui <- fluidPage(textInput("who", "Name"), textOutput("greeting"))
server <- function(input, output) output$greeting <- renderText(paste0("Hello, ", input$who, "!"))
shinyApp(ui, server)
''')
# shiny installed fresh into a throwaway library in the check's folder, with the
# user's own library left out: the check neither depends on nor changes it.
run = (f'lib <- "{folder}/rlib"; dir.create(lib, showWarnings = FALSE); .libPaths(c(lib, .Library.site, .Library)); '
       f'install.packages("shiny", lib = lib, quiet = TRUE); '
       f'shiny::runApp("{folder}", port = 7654)')


def check(name, ok, why=""):
    global failed
    print(("ok " if ok else "FAIL ") + name + ("" if ok else ": " + why), flush=True)
    failed |= not ok


def note(*a):
    print("note:", *a, flush=True)


def start(ctx, pg, ide):
    """Starts a session; None (and a note) if it doesn't open, so the caller reports
    a FAIL line instead of the script ending in a traceback (atelier-5515c04-N2)."""
    try:
        pg.goto(main + "/")
        pg.click("a:has-text('New session')")
        pg.wait_for_selector("dialog[open] form[action='/start']")
        pg.check(f"input[name=ide][value={ide}]")
        pg.fill("dialog input[name=folder]", "~/" + os.environ["ATELIER_CHECK_FOLDER"])
        with ctx.expect_page() as opened:
            pg.click("button:has-text('Start session')")
        tab = opened.value
        try:
            tab.wait_for_url(re.compile(re.escape(sessions) + r"/s/([a-z0-9]+)/"), timeout=180000)
        except Exception:
            return None
        return tab
    except Exception as e:
        print("note: the session didn't open:", repr(e)[:300], flush=True)
        return None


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


def app_frame(pages, ms):
    """Finds the app, in any page or frame (a viewer pane's iframe, a webview, a new
    tab): the frame with the app's Name input. Returns it, or None."""
    for _ in range(ms // 1000):
        for page in pages():
            for fr in page.frames:
                try:
                    if fr.locator("input#who").count():
                        return fr
                except Exception:
                    pass
        pages()[0].wait_for_timeout(1000)
    return None


def greets(fr):
    """Types a name and waits for the server's reply in the output."""
    try:
        fr.locator("input#who").fill("Atelier")
        fr.wait_for_function("() => (document.getElementById('greeting') || {}).innerText === 'Hello, Atelier!'", timeout=30000)
        return True
    except Exception:
        return False


def where(pages):
    out = []
    for page in pages():
        out.append(page.url)
        out += ["  frame " + fr.url for fr in page.frames[1:]]
    return " | ".join(out)[:1500]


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

    # RStudio: runApp() from the console shows the app in the Viewer pane.
    tab = start(ctx, pg, "rstudio")
    check("RStudio opens", tab is not None)
    if tab is not None:
        try:
            tab.wait_for_selector("#rstudio_console_input", timeout=180000)
            tab.wait_for_timeout(3000)
            tab.click("#rstudio_console_input")
            tab.keyboard.type(run + "\n")
            fr = app_frame(pages, 120000)
            check("the app opens in RStudio", fr is not None, where(pages))
            if fr is None:
                note("RStudio console:", tab.inner_text("#rstudio_console_output")[-800:].replace("\n", " / "))
                tab.screenshot(path=os.path.join(os.environ.get("ATELIER_CHECK_SHOTS", "/tmp"), "shiny-rstudio.png"))
            if fr is not None:
                note("RStudio app at", fr.url)
                check("and answers through its websocket in RStudio", greets(fr))
        except Exception as e:
            check("RStudio runs the app", False, repr(e)[:300])
        check("quit the RStudio session", quit_all(pg))
        for t in pages():
            t.close()

    # VS Code: the same line from an R file, run with Ctrl+Enter in the Ark console.
    tab = start(ctx, pg, "code-server")
    check("VS Code opens", tab is not None)
    if tab is not None:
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
            tab.keyboard.press("Control+Home")
            tab.keyboard.press("Control+Enter")
            if not rhang.wait_idle(tab, "shiny"):
                raise TimeoutError("R never became idle")
            tab.wait_for_timeout(5000)
            tab.keyboard.press("Escape")
            tab.locator(".monaco-editor .view-lines").first.click()
            tab.keyboard.press("Control+Home")
            tab.keyboard.press("ArrowDown")
            tab.keyboard.press("Control+Enter")
            # As in Positron, the app shows in the Viewer (the Session side bar),
            # through code-server's /proxy/<port>/ under the session URL, and the
            # Viewer's "open in the browser" opens it in a tab of its own.
            fr = app_frame(lambda: [tab], 180000)
            check("the app shows in VS Code's Viewer", fr is not None, where(lambda: [tab]))
            if fr is not None:
                note("VS Code Viewer app at", fr.url)
                check("and answers through its websocket in the Viewer", greets(fr))
            opened = None
            try:
                link = None
                for f in tab.frames:
                    if f.locator("a[aria-label='Open in the browser']").count():
                        link = f.locator("a[aria-label='Open in the browser']").first
                with ctx.expect_page(timeout=30000) as newtab:
                    link.click()
                opened = newtab.value
                note("the Viewer's open in the browser went to", opened.url)
            except Exception as e:
                note("no browser tab from the Viewer:", repr(e)[:200])
            check("the Viewer opens the app in a browser tab", opened is not None)
            if opened is None:
                opened = ctx.new_page()
                opened.goto(tab.url.split("?")[0] + "proxy/7654/")
            fr = app_frame(lambda: [opened], 120000)
            check("the app opens in that tab", fr is not None, where(lambda: [opened]))
            if fr is not None:
                note("VS Code app at", fr.url)
                check("and answers through its websocket in the tab", greets(fr))
            else:
                tab.screenshot(path=os.path.join(os.environ.get("ATELIER_CHECK_SHOTS", "/tmp"), "shiny-vscode.png"))
        except Exception as e:
            check("VS Code runs the app", False, repr(e)[:300])
        check("quit the VS Code session", quit_all(pg))

    browser.close()
sys.exit(1 if failed else 0)
