"""krarkode alongside the R extension (REditorSupport.r, "vscode-R"), in the VS Code site
image, through Atelier, in headless Chromium. The user's decisions of 2026-12-11:
krarkode's Console is the R. Atelier leaves the shared run keys to krarkode (a new
user's keybindings) and turns vscode-R's language server off, and Quarto's R cells go
to krarkode even with vscode-R installed. browser-check.sh installs vscode-R (and the
R syntax extension it needs) from Open VSX, pinned, into the user's extensions for this
run only.

It runs twice: as a Linux browser with Ctrl, then as a Mac browser with Cmd (VS Code
takes the OS from the user agent, and applies keybindings, vscode-R's Mac ones included,
by it; the extension host is Linux either way). Cmd+Enter is bound to nothing on Linux,
so the Mac pass passing shows VS Code used its Mac keybindings.

Each line of R writes whether it ran in Ark (ARK_CONNECTION_FILE is set there, not in
vscode-R's R terminal), so a key that went to vscode-R shows as FALSE, not as a pass.
Prints "ok <check>" or "FAIL <check>: why"; exit status 1 if anything failed.
Run by FLOWS=vscode-r scripts/browser-check.sh.

Usage: vscode_r.py <atelier log> <port> <user>
"""
import os
import sys

from playwright.sync_api import sync_playwright

import vscodelib
from vscodelib import *  # noqa: F403 (the helpers and the run's settings)

IN_ARK = 'as.character(nzchar(Sys.getenv("ARK_CONNECTION_FILE")))'


def toasts(tab):
    return " | ".join(tab.locator(".notification-list-item").all_inner_texts())


MAC_UA = ("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 "
          "(KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")


def run(browser, mac):
    vscodelib.MOD = "Meta" if mac else "Control"
    mod, name, tag = vscodelib.MOD, ("Cmd" if mac else "Ctrl"), ("mac" if mac else "pc")
    where = " (Mac browser)" if mac else ""
    opts = {"viewport": {"width": 1600, "height": 1000}}
    if mac:
        opts["user_agent"] = MAC_UA
    ctx = browser.new_context(**opts)
    pg = ctx.new_page()
    pg.goto(main + "/signin")
    pg.fill("input[name=user]", user)
    pg.fill("input[name=password]", password)
    pg.click("button:has-text('Sign in')")
    pg.wait_for_url(main + "/")
    tab = start(ctx, pg)
    check("VS Code opens" + where, tab is not None)
    if tab is None:
        return

    def wait_file(fname, seconds=30):
        path = os.path.join(folder, fname)
        for _ in range(seconds * 2):
            if os.path.exists(path):
                tab.wait_for_timeout(300)
                return open(path).read().strip()
            tab.wait_for_timeout(500)
        return None

    def keys_in(fname, key, line=None):
        """Opens fname, puts the cursor on line (1-based), presses key."""
        tab.keyboard.press("Escape")
        go_to_file(tab, fname)
        # The editor area's editor: the Extensions view's search box is a Monaco editor too.
        tab.locator(".part.editor .monaco-editor .view-lines").first.click()
        tab.keyboard.press("Meta+ArrowUp" if mac else "Control+Home")
        for _ in range((line or 1) - 1):
            tab.keyboard.press("ArrowDown")
        tab.keyboard.press(key)

    if not mac:
        palette(tab, "Extensions: Show Installed Extensions")
        tab.wait_for_timeout(4000)
        installed = " ".join(tab.locator(".extensions-viewlet .monaco-list-row").all_inner_texts())
        check("vscode-R is installed for this run", "REditorSupport" in installed, installed[:300])
        tab.keyboard.press("Escape")
        palette(tab, "View: Close Primary Side Bar")

    with open(os.path.join(folder, f"coexist-{tag}.R"), "w") as f:
        f.write(f'writeLines({IN_ARK}, "{folder}/co-enter-{tag}")\n'
                f'writeLines({IN_ARK}, "{folder}/co-alt-{tag}")\n')
    with open(os.path.join(folder, f"sourced-{tag}.R"), "w") as f:
        f.write(f'writeLines({IN_ARK}, "{folder}/co-source-{tag}")\n')
    with open(os.path.join(folder, f"cells-{tag}.qmd"), "w") as f:
        f.write(f'---\ntitle: cells\n---\n\n```{{r}}\nwriteLines({IN_ARK}, "{folder}/co-quarto-{tag}")\n```\n')

    # Ctrl+Enter (Cmd+Enter on a Mac), the key both extensions bind: Atelier's
    # keybindings leave it to krarkode.
    keys_in(f"coexist-{tag}.R", mod + "+Enter", 1)
    got = wait_file(f"co-enter-{tag}", 180)
    if got != "TRUE":
        tab.screenshot(path=f".logs/debug-vscode-r-enter-{tag}.png")
    check(f"{name}+Enter runs the line in krarkode's Console, not vscode-R's terminal{where}", got == "TRUE", repr(got))
    con = console(tab, 30000)
    check("and the Console is up" + where, con is not None and idle(con))

    # Keys krarkode took from vscode-R (krarkode 0.6.4), same commands: Alt+Enter
    # (Option+Enter) runs the line and keeps the cursor on it; Ctrl+Shift+S
    # (Cmd+Shift+S) sources the file.
    keys_in(f"coexist-{tag}.R", "Alt+Enter", 2)
    got = wait_file(f"co-alt-{tag}", 60)
    check(f"{'Option' if mac else 'Alt'}+Enter runs the line in krarkode's Console{where}", got == "TRUE", repr(got))
    keys_in(f"sourced-{tag}.R", mod + "+Shift+S")
    got = wait_file(f"co-source-{tag}", 60)
    check(f"{name}+Shift+S sources the file in krarkode's Console{where}", got == "TRUE", repr(got))

    if not mac:
        # Quarto's R cells go to krarkode even with vscode-R installed (the image's Quarto edit).
        keys_in(f"cells-{tag}.qmd", "Escape", 6)
        palette(tab, "Quarto: Run Cell")
        got = wait_file(f"co-quarto-{tag}", 60)
        if got != "TRUE":
            tab.screenshot(path=".logs/debug-vscode-r-quarto.png")
        check("Quarto's Run Cell runs an R cell in krarkode's Console", got == "TRUE", f"{got!r}; {toasts(tab)[:300]}")

        # vscode-R's language server is off (Atelier's default), so it doesn't ask to
        # install R's languageserver package; krarkode's notice is off too (Atelier set
        # the keybindings itself). Notifications so far, from the toasts and the centre.
        palette(tab, "Notifications: Show Notifications")
        tab.wait_for_timeout(1500)
        seen = toasts(tab)
        check("vscode-R doesn't ask to install languageserver", "languageserver" not in seen, seen[:400])
        check("and krarkode's vscode-R notice stays off in Atelier", "is installed too" not in seen, seen[:400])
        tab.keyboard.press("Escape")

    if vscodelib.failed:
        keep_krarkode_logs()
    quit_all(pg)
    ctx.close()


with sync_playwright() as p:
    browser = p.chromium.launch()
    run(browser, mac=False)
    run(browser, mac=True)
    browser.close()
sys.exit(1 if vscodelib.failed else 0)
