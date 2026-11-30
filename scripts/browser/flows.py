"""The user's flows in headless Chromium. Prints "ok <check>" or "FAIL <check>: why";
exit status 1 if anything failed. Never prints the dev password.

Usage: flows.py <atelier log> <port> <user>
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
console = []


def check(name, ok, why=""):
    global failed
    print(("ok " if ok else "FAIL ") + name + ("" if ok else ": " + why), flush=True)
    failed |= not ok


def wait_for_ide(page, sid, ms=120000):
    """Waits until page shows the session's IDE on the sessions host."""
    try:
        page.wait_for_url(f"{sessions}/s/{sid}/**", timeout=ms)
        return True
    except Exception:
        return False


def wait_text(page, selector, text, ms=30000):
    """Waits until selector's text contains text (the dashboard updates in place)."""
    try:
        page.wait_for_function("([s, t]) => { const e = document.querySelector(s); return !!e && e.innerText.includes(t) }", arg=[selector, text], timeout=ms)
        return True
    except Exception:
        return False


def dialog(page, selector="dialog[open]"):
    """Waits for a dialog the dashboard opens (its content is fetched first)."""
    try:
        page.wait_for_selector(selector, timeout=10000)
        return True
    except Exception:
        return False


def signin(page):
    page.goto(main + "/signin")
    page.fill("input[name=user]", user)
    page.fill("input[name=password]", password)
    page.click("button:has-text('Sign in')")
    page.wait_for_url(main + "/")


def csp_errors():
    return [m for m in console if "Content Security Policy" in m]


with sync_playwright() as p:
    browser = p.chromium.launch()
    ctx = browser.new_context()
    ctx.on("page", lambda pg: pg.on("console", lambda m: console.append(m.text)))
    pg = ctx.new_page()
    pg.on("console", lambda m: console.append(m.text))

    signin(pg)
    check("sign in lands on the dashboard", "No sessions yet" in pg.content())

    # Without JavaScript every action is a page: New session is a page of its own.
    nojs = browser.new_context(java_script_enabled=False)
    npg = nojs.new_page()
    signin(npg)
    npg.click("a:has-text('New session')")
    check("without JavaScript, New session is a page", npg.url == main + "/new" and npg.locator("form[action='/start']").count() == 1, npg.url)

    # Start from the New Session dialog: the session opens in a tab of its own.
    pg.click("a:has-text('New session')")
    check("New session opens as a dialog over the list", dialog(pg, "dialog[open] form[action='/start']") and pg.url == main + "/", pg.url)
    check("the dialog's focus is on the chosen IDE", pg.evaluate("() => document.activeElement.name") == "ide")
    pg.keyboard.press("Escape")
    check("Escape closes the dialog and focus goes back to New session", pg.locator("dialog[open]").count() == 0
          and "New session" in pg.evaluate("() => document.activeElement.textContent"))
    pg.click("a:has-text('New session')")
    dialog(pg)
    check("the smallest size is chosen", pg.is_checked("input[name=profile][value=small]"))
    # The image fields follow the IDE (CSS :has, no JavaScript): only the chosen IDE's
    # images show; an IDE without a ready image says so and Start can't be clicked.
    pg.check("input[name=ide][value=jupyterlab]")
    check("an IDE without a ready image says so", pg.is_visible("text=No image for JupyterLab is available right now"))
    check("Start can't be clicked for it", pg.eval_on_selector("button.primary", "b => getComputedStyle(b).pointerEvents") == "none")
    pg.check("input[name=ide][value=code-server]")
    check("VS Code shows its image only", pg.is_visible("text=VS Code") and not pg.is_visible("text=No image for JupyterLab") and not pg.is_visible("text=rocker/rstudio"))
    pg.check("input[name=ide][value=rstudio]")
    check("RStudio shows its image", pg.is_visible("text=R 4.5") and pg.eval_on_selector("button.primary", "b => getComputedStyle(b).pointerEvents") != "none")
    pg.check("input[name=profile][value=medium]")
    pg.fill("input[name=name]", "Thesis")
    pg.fill("input[name=folder]", "~/" + os.environ["ATELIER_CHECK_FOLDER"])
    with ctx.expect_page() as opened:
        pg.click("button:has-text('Start session')")
    tab = opened.value
    try:
        tab.wait_for_url(re.compile(re.escape(sessions) + r"/s/([a-z0-9]+)/"), timeout=120000)
        sid = re.search(r"/s/([a-z0-9]+)/", tab.url).group(1)
    except Exception:
        sid = None
    check("Start opens the IDE in a new tab", sid is not None, f"tab on {tab.url}; CSP: {csp_errors()}")
    if sid is None:
        sys.exit(1)
    check("the new tab has no window.opener", tab.evaluate("() => window.opener === null"))
    check("the dashboard stayed and shows the session without a reload", pg.url == main + "/" and pg.locator("dialog[open]").count() == 0
          and wait_text(pg, f"#s-{sid}", "Running", 15000), pg.content()[-2000:])
    check("no CSP violation on Start", not csp_errors(), str(csp_errors()))
    tab.close()

    # Open from the dashboard: a named tab, with no handle on the dashboard.
    pg.goto(main + "/")
    check("the dashboard counts it against the cap", "1 of 2 running" in pg.content())
    check("the row shows its name", "Thesis" in pg.inner_text(f"#s-{sid} .name"), pg.inner_text(f"#s-{sid}"))
    check("the running RStudio row says when idle suspends it", "Suspends after 4 h idle" in pg.inner_text(f"#s-{sid}"), pg.inner_text(f"#s-{sid}"))
    pg.click(f"#s-{sid} summary")
    pg.click(f"#s-{sid} button:has-text('Keep running for 7 days')")
    check("Keep running from the row's menu says until when", wait_text(pg, f"#s-{sid}", "Kept running until"), pg.inner_text(f"#s-{sid}"))
    pg.click(f"#s-{sid} summary")
    pg.click(f"#s-{sid} button:has-text('Let it suspend when idle')")
    check("turning it off brings the idle line back", wait_text(pg, f"#s-{sid}", "Suspends after 4 h idle"), pg.inner_text(f"#s-{sid}"))
    pg.click("a:has-text('Administration')")
    check("the admin overview lists the session", pg.locator(f"#a-{sid}").count() == 1 and "1 running" in pg.content(), pg.url)
    check("no CSP violation on the admin pages", not csp_errors(), str(csp_errors()))
    pg.click(f"#a-{sid} a.rowlink")
    for _ in range(20):  # events are written in the background
        if "Started by" in pg.content():
            break
        pg.wait_for_timeout(500)
        pg.reload()
    check("the session details show its timeline from the database", pg.url.endswith("/admin/sessions/" + sid) and "Started by " + user in pg.inner_text("ol.timeline"), pg.content()[-2000:])
    check("the session details say what it uses, or that it isn't measured yet",
          re.search(r"Memory \d|Not measured yet", pg.inner_text("#usage") if pg.locator("#usage").count() else "") is not None, pg.content()[-2000:])
    check("the session details have no way into the IDE", pg.locator(f"main a[href*='/open/'], main a[href*='/s/{sid}']").count() == 0)
    check("no CSP violation on the session details", not csp_errors(), str(csp_errors()))
    pg.click("summary:has-text('Technical details')")
    pg.click("#output-link a")
    out = pg.inner_text("#output")
    check("the output page shows the IDE's log as plain text", pg.url.endswith(f"/admin/sessions/{sid}/output") and pg.locator("pre#output").count() == 1 and "\x1b" not in out and len(out.strip()) > 0, out[-500:])
    check("no CSP violation on the output page", not csp_errors(), str(csp_errors()))
    pg.go_back()
    pg.reload()
    check("viewing the output is on the session's timeline", "Output viewed by " + user in pg.inner_text("ol.timeline"), pg.inner_text("ol.timeline")[-500:])
    pg.click("nav.crumbs a:has-text('Sessions')")
    pg.click("nav.tabs a:has-text('Images')")
    for _ in range(60):
        if "Pull failed" in pg.content():
            break
        pg.wait_for_timeout(500)
        pg.reload()
    check("the images page shows ready and failed images", pg.locator("#img-rstudio:has-text('Ready')").count() == 1
          and pg.locator("#img-broken:has-text('Pull failed')").count() == 1 and "1 running" in pg.inner_text("#img-rstudio"), pg.content()[-3000:])
    pg.click("#img-rstudio a:has-text('R 4.5')")
    pg.wait_for_url(main + "/admin/images/rstudio")
    body = pg.inner_text("main")
    check("the image details show size, build date and the session using it", "GB" in pg.inner_text("#size") and "—" not in pg.inner_text("#built")
          and pg.locator(f"a[href='/admin/sessions/{sid}']").count() == 1 and os.environ["ATELIER_CHECK_RSTUDIO"] in body, body[-2000:])
    check("the image details show its history from the database", "Ready" in pg.inner_text("ol.timeline"), body[-2000:])
    check("no CSP violation on the image details", not csp_errors(), str(csp_errors()))
    pg.goto(main + "/admin/images/broken")
    check("a failed image's details show the whole error", pg.locator("pre.errtext").count() == 1 and "Pull failed" in pg.inner_text("ol.timeline"), pg.content()[-2000:])
    pg.click("nav.crumbs a:has-text('Images')")
    pg.click("#img-broken button:has-text('Retry pull')")
    pg.wait_for_url(main + "/admin/images")
    check("Retry pull goes back to the images page", pg.locator("#img-broken").count() == 1 and pg.locator("#img-broken button").count() <= 1)
    check("no CSP violation on the images page", not csp_errors(), str(csp_errors()))
    pg.click("nav.tabs a:has-text('Access')")
    check("the access page shows the profiles", pg.locator("#profile-small").count() == 1 and pg.locator("#profile-medium").count() == 1)
    pg.fill("input[name=user]", user)
    pg.click(".lookup button:has-text('Check')")
    res = pg.inner_text("#check") if pg.locator("#check").count() else pg.content()[-2000:]
    check("Check a user shows their real grant and sessions", user in res and "Small" in res and "Medium" in res
          and "2 running sessions" in res and "1 running" in res and "Administrator" in res, res)
    check("no CSP violation on the access page", not csp_errors(), str(csp_errors()))
    pg.goto(main + "/")
    check("the row shows its folder", os.environ["ATELIER_CHECK_FOLDER"] in pg.inner_text(f"#s-{sid}"), pg.inner_text(f"#s-{sid}"))
    with ctx.expect_page() as opened:
        pg.click(f"#s-{sid} a:has-text('Open')")
    tab = opened.value
    check("Open shows the IDE in its own tab", wait_for_ide(tab, sid), tab.url)
    check("the IDE tab has no window.opener", tab.evaluate("() => window.opener === null"))
    tab.close()

    # A second dashboard, as in another tab or browser, follows what the first does.
    other = ctx.new_page()
    other.goto(main + "/")
    other.focus(f"#s-{sid} details.more summary")
    overview = ctx.new_page()
    overview.goto(main + "/admin/sessions")

    # Suspend through its confirmation dialog.
    pg.goto(main + "/")
    pg.click(f"#s-{sid} details.more summary")  # Suspend, Rename and Quit are in the row's menu
    check("the row's menu opens", pg.is_visible(f"#s-{sid} a:has-text('Suspend')"))
    pg.click(f"#s-{sid} a:has-text('Suspend')")
    dialog(pg)
    check("the suspend confirmation is a dialog naming what stops", "Running code stops" in pg.inner_text("dialog[open]"), pg.content()[-1500:])
    pg.click("dialog button:has-text('Suspend session')")
    check("the row shows Suspending… at once", wait_text(pg, f"#s-{sid}", "Suspending…", 2000), pg.inner_text(f"#s-{sid}"))
    check("the row says who suspended it, without a reload", wait_text(pg, f"#s-{sid}", "by you", 120000) and pg.url == main + "/", pg.inner_text(f"#s-{sid}"))
    check("the other dashboard shows it suspended within 5 s, without a reload", wait_text(other, f"#s-{sid}", "by you", 7000), other.inner_text("main"))
    check("the other dashboard kept focus on the row", other.evaluate(f"() => !!document.activeElement.closest('#s-{sid}')"))
    check("the other dashboard announced it", wait_text(other, "#live", "Suspended", 5000), other.inner_text("#live"))
    check("the admin overview shows it suspended without a reload", wait_text(overview, f"#a-{sid}", "Suspended", 7000), overview.inner_text("main")[-800:])
    other.close()
    overview.close()
    pg.click(f"#s-{sid} details.more summary")
    pg.click(f"#s-{sid} a:has-text('Rename')")
    dialog(pg)
    pg.fill("dialog input[name=name]", "Thesis, chapter 4")
    pg.click("dialog button:has-text('Save')")
    check("Rename changes the row", wait_text(pg, f"#s-{sid} .name", "Thesis, chapter 4"), pg.inner_text(f"#s-{sid}"))

    # Resume from the dashboard: the session's tab shows the IDE again.
    before = len(console)
    with ctx.expect_page() as opened:
        pg.click(f"#s-{sid} button:has-text('Resume')")
    tab = opened.value
    check("Resume shows the IDE", wait_for_ide(tab, sid), f"{tab.url}; CSP: {csp_errors()}")
    check("no CSP violation on Resume", not [m for m in console[before:] if "Content Security Policy" in m])
    tab.close()

    # Quit through its confirmation: the session is gone.
    pg.goto(main + "/")
    pg.click(f"#s-{sid} details.more summary")
    pg.click(f"#s-{sid} a:has-text('Quit')")
    dialog(pg)
    check("the quit dialog has focus on Cancel", pg.evaluate("() => document.activeElement.textContent") == "Cancel")
    pg.click("dialog button:has-text('Quit session')")
    check("Quit removes the session", wait_text(pg, "main", "No sessions yet", 120000), pg.inner_text("main"))
    check("no CSP violation on the dashboard", not csp_errors(), str(csp_errors()))
    nojs.close()
    browser.close()

sys.exit(1 if failed else 0)
