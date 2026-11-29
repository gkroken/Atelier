"""OIDC sign-in through Keycloak, in headless Chromium. Run by scripts/oidc-check.sh.
Prints "ok <check>" or "FAIL <check>: why"; exit status 1 if anything failed. Never
prints the password.

Usage: flows.py <port>   (OIDC_PASSWORD in the environment)
"""
import os
import re
import sys

from playwright.sync_api import sync_playwright

port = sys.argv[1]
main = f"http://localhost:{port}"
password = os.environ["OIDC_PASSWORD"]
failed = False


def check(name, ok, why=""):
    global failed
    print(("ok " if ok else "FAIL ") + name + ("" if ok else ": " + why[:300]), flush=True)
    failed |= not ok


def keycloak(pg, user, pw):
    """From Atelier's sign-in page, through the Keycloak button, to Keycloak's form;
    fills it in and submits."""
    pg.goto(main + "/signin")
    pg.click("a:has-text('Sign in with Keycloak')")
    pg.wait_for_selector("#username", timeout=30000)
    pg.fill("#username", user)
    pg.fill("#password", pw)
    pg.click("#kc-login")


def alert(pg):
    el = pg.locator("[role=alert]")
    return el.first.inner_text() if el.count() else ""


with sync_playwright() as p:
    browser = p.chromium.launch(args=["--ignore-certificate-errors"])

    pg = browser.new_context().new_page()
    pg.goto(main + "/signin")
    check("the sign-in page offers Keycloak", pg.locator("a:has-text('Sign in with Keycloak')").count() == 1)
    keycloak(pg, "alice", password)
    try:
        pg.wait_for_url(main + "/", timeout=30000)
        home = True
    except Exception:
        home = False
    # The URL's query holds the code: show only the path.
    check("alice signs in through Keycloak and lands on her dashboard", home, pg.url.split("?")[0] + " " + alert(pg))
    if home:
        check("the dashboard is alice's", "alice" in pg.inner_text("body"), pg.inner_text("body")[:200])
        pg.click("details.menu summary")
        pg.click("button:has-text('Sign out')")
        pg.wait_for_url(re.compile(re.escape(main) + r"/signin"), timeout=15000)
        check("signing out lands on the sign-in page", "/signin" in pg.url, pg.url)

    pg = browser.new_context().new_page()
    keycloak(pg, "carol", password)
    try:
        pg.wait_for_url(re.compile(re.escape(main) + r"/signin/oidc/callback"), timeout=30000)
    except Exception:
        pass
    check("carol, with no account on the host, is refused",
          "has no account on this server" in alert(pg), pg.url.split("?")[0] + " " + alert(pg))
    pg.goto(main + "/")
    check("and isn't signed in", "/signin" in pg.url, pg.url)

    pg = browser.new_context().new_page()
    keycloak(pg, "alice", password + "x")
    pg.wait_for_timeout(1500)
    check("a wrong password stays at Keycloak", pg.url.startswith("https://localhost") and "Invalid" in pg.inner_text("body"), pg.url.split("?")[0])
    pg.goto(main + "/")
    check("and isn't signed in", "/signin" in pg.url, pg.url)

    pg = browser.new_context().new_page()
    pg.goto(main + "/signin")
    pg.fill("input[name=user]", "bob")
    pg.fill("input[name=password]", password)
    pg.click("button:has-text('Sign in')")
    try:
        pg.wait_for_url(main + "/", timeout=15000)
        ok = True
    except Exception:
        ok = False
    check("password sign-in works beside OIDC", ok, pg.url.split("?")[0] + " " + alert(pg))
    browser.close()

sys.exit(1 if failed else 0)
