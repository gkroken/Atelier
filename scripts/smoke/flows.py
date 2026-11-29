"""The v1 smoke flows (WORKPLAN #8), two users in headless Chromium against the
stand-in server that scripts/smoke.sh starts. Prints "ok <check>" or "FAIL <check>:
why"; exit status 1 if anything failed. Never prints the password.

Usage: SMOKE_PASSWORD=... flows.py <port> <homes folder>
"""
import json
import os
import re
import statistics
import subprocess
import sys
import time

from playwright.sync_api import sync_playwright

port, homes = sys.argv[1], sys.argv[2]
password = os.environ["SMOKE_PASSWORD"]
main = f"http://localhost:{port}"
sessions = f"http://sessions.localhost:{port}"
UID = {"alice": 20001, "bob": 20002}
failed = False


def check(name, ok, why=""):
    global failed
    print(("ok " if ok else "FAIL ") + name + ("" if ok else ": " + str(why)[:300]), flush=True)
    failed |= not ok


def docker(*args):
    r = subprocess.run(["docker", *args], capture_output=True, text=True)
    return r.returncode, r.stdout.strip() + r.stderr.strip()


def container(sid):
    return docker("ps", "-aq", "--filter", f"label=atelier.session={sid}")[1]


def sign_in(browser, user):
    ctx = browser.new_context()
    pg = ctx.new_page()
    pg.goto(main + "/signin")
    pg.fill("input[name=user]", user)
    pg.fill("input[name=password]", password)
    pg.click("button:has-text('Sign in')")
    pg.wait_for_url(main + "/")
    return ctx, pg


def start(pg, ide, name, profile=None):
    """Starts a session from New Session; returns its ID and the seconds until the IDE
    answered through the proxy (None if it didn't open)."""
    pg.goto(main + "/new")
    pg.check(f"input[name=ide][value={ide}]")
    if profile:
        pg.check(f"input[name=profile][value={profile}]")
    pg.fill("input[name=name]", name)
    t0 = time.monotonic()
    pg.click("button:has-text('Start session')")
    try:
        pg.wait_for_url(re.compile(re.escape(sessions) + r"/s/([a-z0-9]+)/"), timeout=120000)
    except Exception:
        return None, None
    return re.search(r"/s/([a-z0-9]+)/", pg.url).group(1), time.monotonic() - t0


def post(ctx, path, form):
    """A form post the way the main host's own pages send one."""
    return ctx.request.post(main + path, form=form, max_redirects=0,
                            headers={"Origin": main, "Sec-Fetch-Site": "same-origin"})


with sync_playwright() as p:
    browser = p.chromium.launch()
    # Sign-in: a wrong password is refused; both real accounts get in.
    ctx = browser.new_context()
    pg = ctx.new_page()
    pg.goto(main + "/signin")
    pg.fill("input[name=user]", "alice")
    pg.fill("input[name=password]", password + "x")
    pg.click("button:has-text('Sign in')")
    check("a wrong password is refused", "/signin" in pg.url or pg.locator("input[name=password]").count() == 1, pg.url)
    ctx.close()
    actx, apg = sign_in(browser, "alice")
    bctx, bpg = sign_in(browser, "bob")
    check("both users sign in with PAM and land on their home page", "No sessions yet" in apg.content() and "No sessions yet" in bpg.content())

    # Three sessions for alice, two IDEs; one for bob.
    a1, t1 = start(apg, "code-server", "Alpha", profile="large")
    a2, t2 = start(apg, "jupyterlab", "Beta")
    a3, t3 = start(apg, "code-server", "Gamma")
    b1, tb = start(bpg, "code-server", "Bob's")
    check("alice starts three sessions at once (VS Code and JupyterLab)", None not in (a1, a2, a3), (a1, a2, a3))
    check("bob starts a session", b1 is not None)
    if failed:
        sys.exit(1)
    times = [t for t in (t1, t2, t3, tb) if t]
    print(f"info start-to-IDE seconds: {', '.join(f'{t:.1f}' for t in times)} (median {statistics.median(times):.1f})", flush=True)

    # Each session runs as its owner's real account ID, with only the owner's home.
    for who, sid in (("alice", a1), ("alice", a2), ("bob", b1)):
        c = container(sid)
        code, out = docker("inspect", "-f", "{{.Config.User}}|{{json .Mounts}}", c)
        user, mounts = out.split("|", 1)
        binds = [m["Source"] for m in json.loads(mounts) if m.get("Type") == "bind"]
        check(f"{who}'s session {sid[:6]} runs as their account ID", user.split(":")[0] == str(UID[who]), user)
        check(f"{who}'s session {sid[:6]} mounts only their home", binds == [f"{homes}/{who}"], binds)
        code, out = docker("exec", c, "id", "-u")
        check(f"{who}'s session {sid[:6]} processes run as {UID[who]}", out == str(UID[who]), out)

    # A file written in one of alice's sessions is there in another, at once.
    docker("exec", container(a1), "sh", "-c", f"echo shared-$$ > {homes}/alice/shared.txt")
    code, out = docker("exec", container(a2), "cat", f"{homes}/alice/shared.txt")
    check("a file written in one session appears in another of the same user's", code == 0 and out.startswith("shared-"), out)
    # Bob can't reach alice's home from his session.
    code, out = docker("exec", container(b1), "sh", "-c", f"ls {homes}/alice; cat {homes}/alice/shared.txt")
    check("bob's session can't read alice's home", code != 0 and "shared-" not in out, out)

    # Deny cases over HTTP: bob, signed in on both hosts, gets nothing of alice's.
    page = bpg.context.request.get(main + "/").text()
    check("bob's session list doesn't show alice's sessions", all(s not in page for s in (a1, a2, a3)) and b1 in page)
    for sid in (a1, a2):
        r = bctx.request.get(f"{sessions}/s/{sid}/", max_redirects=0)
        check(f"bob can't reach alice's session URL {sid[:6]}", r.status in (403, 404), r.status)
        r = bctx.request.get(f"{main}/open/{sid}", max_redirects=0)
        check(f"bob can't open alice's session {sid[:6]} from the main host", r.status in (403, 404), r.status)
        r = post(bctx, "/quit", {"id": sid})
        check(f"bob can't quit alice's session {sid[:6]}", r.status in (403, 404) and container(sid) != "", r.status)
    r = bctx.request.get(f"{main}/admin", max_redirects=0)
    check("bob can't see the admin pages", r.status == 403, r.status)
    r = bctx.request.get(f"{sessions}/s/{b1}/", max_redirects=0)
    check("bob still reaches his own session", r.status < 400, r.status)

    # Limits: bob is at his cap of 1, and the large profile isn't his.
    r = post(bctx, "/start", {"ide": "code-server", "profile": "small"})
    check("bob can't exceed his session cap", r.status >= 400 and r.status != 404, r.status)
    code, out = docker("inspect", "-f", "{{.HostConfig.NanoCpus}} {{.HostConfig.Memory}}", container(a1))
    check("alice's large session has the large profile's limits", out == f"{2 * 10**9} {4 * 2**30}", out)

    # Rejoin from another device: a fresh browser lists all three and opens each.
    dctx, dpg = sign_in(browser, "alice")
    page = dpg.content()
    check("from another device alice sees all three sessions", all(s in page for s in (a1, a2, a3)) and "3 of 4 running" in page)
    for sid in (a1, a2, a3):
        dpg.goto(f"{main}/open/{sid}")
        try:
            dpg.wait_for_url(f"{sessions}/s/{sid}/**", timeout=60000)
            ok = True
        except Exception:
            ok = False
        check(f"from another device alice rejoins session {sid[:6]}", ok, dpg.url)

    # Admin: alice sees every session, with owner, image, size and age, and suspends
    # bob's; its memory is freed (the container stops) and his files are intact.
    docker("exec", container(b1), "sh", "-c", f"echo kept > {homes}/bob/work.txt")
    # Bob leaves work in VS Code: a new untitled file he hasn't saved, and an edit to
    # a file on disk. VS Code for the web saves edits to files on its own (auto save
    # after a delay); the untitled file lives only in its backup under the session's
    # data folder (hot exit).
    docker("exec", container(b1), "sh", "-c", f"echo original > {homes}/bob/notes.txt")
    bpg.goto(f"{main}/open/{b1}")
    bpg.wait_for_selector(".monaco-workbench", timeout=120000)
    time.sleep(5)
    bpg.keyboard.press("F1")
    bpg.keyboard.type("New Untitled Text File")
    time.sleep(1)
    # The exact command: "Compare New Untitled Text Files" matches the words too.
    bpg.locator(".quick-input-list .monaco-list-row", has_text=re.compile(r"^File: New Untitled Text File")).first.click()
    time.sleep(2)
    bpg.keyboard.type("unsaved-marker-42")
    bpg.keyboard.press("Control+p")
    time.sleep(1)
    bpg.keyboard.type("notes.txt")
    time.sleep(2)
    bpg.keyboard.press("Enter")
    time.sleep(2)
    bpg.keyboard.press("Control+End")
    bpg.keyboard.type("edited-marker-7")
    time.sleep(3)  # auto save and the backups follow about a second after typing stops
    dirty = bpg.locator(".tab.dirty").all_inner_texts()
    code, out = docker("exec", container(b1), "cat", f"{homes}/bob/notes.txt")
    check("VS Code saves an edit to a file on its own", "edited-marker-7" in out, out)
    check("bob has a new file he hasn't saved", len(dirty) == 1 and "unsaved-marker-42" in dirty[0], dirty)
    apg.goto(main + "/admin/sessions")
    rows = apg.inner_text("main")
    check("the admin overview lists both users' sessions", all(apg.locator(f"#a-{s}").count() == 1 for s in (a1, a2, a3, b1)) and "bob" in rows and "alice" in rows)
    row = " ".join(apg.locator(f"#a-{b1} td").all_text_contents())
    check("the admin row shows owner, IDE, size and age", row.startswith("bob") and "VS Code" in row and "Small" in row and "1 CPU" in row and "min" in row, row)
    # A CPU figure needs two readings, a minute apart, on a fixed ticker: it can take
    # up to two minutes after the start, so poll to a deadline that covers that
    # (atelier-5b6aebf-F1).
    usage, deadline = "", time.monotonic() + 150
    while time.monotonic() < deadline:
        apg.goto(f"{main}/admin/sessions/{b1}")
        usage = apg.inner_text("#usage")
        if "Memory" in usage and "CPU" in usage:
            break
        time.sleep(3)
    check("the session details show its CPU and memory against its size", re.search(r"CPU \d+\.\d\d of 1 core", usage) is not None
          and re.search(r"Memory \d+(\.\d)? [MG]B of \d+ [MG]B", usage) is not None, usage)
    print(f"info bob's session uses: {' '.join(usage.split())}", flush=True)
    apg.goto(f"{main}/admin/suspend?id={b1}")
    apg.click("button:has-text('Suspend session')")
    for _ in range(60):
        if docker("inspect", "-f", "{{.State.Running}}", container(b1))[1] == "false":
            break
        time.sleep(1)
    check("an admin suspend stops bob's container (memory freed)", docker("inspect", "-f", "{{.State.Running}}", container(b1))[1] == "false")
    bpg.goto(main + "/")
    check("bob's home page says an administrator suspended it", "by an administrator" in bpg.inner_text(f"#s-{b1}"), bpg.inner_text(f"#s-{b1}"))
    bpg.click(f"#s-{b1} button:has-text('Resume')")
    resumed = False
    for _ in range(60):
        bpg.goto(main + "/")
        if "Running" in bpg.inner_text(f"#s-{b1}"):
            bpg.goto(f"{main}/open/{b1}")
            try:
                bpg.wait_for_url(f"{sessions}/s/{b1}/**", timeout=60000)
                resumed = True
            except Exception:
                pass
            break
        time.sleep(1)
    check("bob resumes it and is back in the IDE", resumed, bpg.url)
    restored, tabs = [], []
    try:
        bpg.wait_for_selector(".tab.dirty", timeout=60000)
        time.sleep(3)
        restored = bpg.locator(".tab.dirty").all_inner_texts()
        tabs = bpg.locator(".tab").all_inner_texts()
    except Exception as e:
        restored.append(str(e)[:200])
    check("VS Code brings back the unsaved new file, and the open editors, after suspend and resume",
          len(restored) == 1 and "unsaved-marker-42" in restored[0] and any("notes.txt" in t for t in tabs), (restored, tabs))
    code, out = docker("exec", container(b1), "cat", f"{homes}/bob/work.txt")
    check("bob's files are intact after suspend and resume", out == "kept", out)

    # Alice terminates bob's session with a message; bob's home page tells him, once,
    # until he dismisses it.
    apg.goto(f"{main}/admin/terminate?id={b1}")
    apg.fill("input[name=message]", "Host maintenance tonight, please save your work.")
    apg.click("button:has-text('Terminate session')")
    for _ in range(60):
        if container(b1) == "":
            break
        time.sleep(1)
    check("an admin terminate removes bob's container", container(b1) == "")
    bpg.goto(main + "/")
    notice = bpg.inner_text(f"#n-{b1}") if bpg.locator(f"#n-{b1}").count() else ""
    check("bob's home page says an administrator ended it, with the message",
          "An administrator ended" in notice and "Host maintenance tonight, please save your work." in notice, notice)
    bpg.click(f"#n-{b1} button:has-text('Dismiss')")
    bpg.goto(main + "/")
    check("bob dismisses the notice and it stays gone", bpg.locator(f"#n-{b1}").count() == 0)

    # Quit ends alice's sessions and leaves no containers.
    for sid in (a1, a2, a3):
        r = post(actx, "/quit", {"id": sid})
        check(f"alice quits {sid[:6]}", r.status == 303 and container(sid) == "", r.status)
    browser.close()

sys.exit(1 if failed else 0)
