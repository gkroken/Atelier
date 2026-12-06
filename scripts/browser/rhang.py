"""Waiting for R to become idle in VS Code, and what to keep when it doesn't.

Now and then R never becomes idle after the first Ctrl+Enter (atelier-38203b1-N1), and
the evidence is gone by the time anyone looks: a later step restarts the session and
replaces its folder, and the check removes the container. So on that timeout this
saves, under .logs/r-hang-<label>-<time>/: a screenshot, this run's session containers'
processes, the krarkode session folders' listings, Ark's logs and the extension host
logs. Not the connection files or anything else with a key in it.
"""

import os
import subprocess
import time

# Run inside a session container (as its user): what the hang needs to be understood.
_SCRIPT = r"""
echo "== $(date -u +%FT%TZ) processes"
ps -eo pid,ppid,etime,stat,args | cut -c1-300
base=$HOME/.local/share/code-server/atelier
for s in "$base"/*/User/globalStorage/gkroken.krarkode-atelier; do
  [ -d "$s" ] || continue
  echo "== $s"
  ls -laR --time-style=+%T "$s/ark-sessions" 2>&1 | head -60
  for f in "$s"/ark-sessions/*/ark.log; do
    [ -f "$f" ] && { echo "== $f"; tail -n 200 "$f"; }
  done
done
for f in "$base"/*/logs/*/exthost*/remoteexthost.log; do
  [ -f "$f" ] && { echo "== $f"; tail -n 300 "$f"; }
done
"""


def dump(tab, label):
    """Saves what a hang needs (see the module's docstring); returns the folder."""
    out = os.path.join(".logs", f"r-hang-{label}-{int(time.time())}")
    os.makedirs(out, exist_ok=True)
    try:
        tab.screenshot(path=os.path.join(out, "screen.png"))
    except Exception as err:
        print("note: no screenshot:", repr(err)[:200], flush=True)
    # Only this run's sessions (browser-check.sh sets its instance ID), never those of
    # a dev Atelier running beside it.
    instance = os.environ.get("ATELIER_CHECK_INSTANCE", "")
    if not instance:
        print("note: no ATELIER_CHECK_INSTANCE; only the screenshot is kept", flush=True)
        return out
    names = subprocess.run(
        ["docker", "ps", "--filter", f"label=atelier.instance={instance}", "--format", "{{.Names}}"],
        capture_output=True, text=True, timeout=30,
    ).stdout.split()
    for name in names:
        with open(os.path.join(out, f"{name}.txt"), "w") as f:
            try:
                subprocess.run(["docker", "exec", name, "sh", "-c", _SCRIPT],
                               stdout=f, stderr=subprocess.STDOUT, timeout=60)
            except subprocess.TimeoutExpired:
                f.write("\n(timed out)\n")
    return out


def wait_idle(tab, label, ms=180000):
    """Waits for R: Idle in the status bar; on a timeout, saves the evidence and says
    where. True when R became idle."""
    try:
        tab.wait_for_selector(".statusbar-item:has-text('R: Idle')", timeout=ms)
        return True
    except Exception:
        print(f"note: R never became idle; kept in {dump(tab, label)}", flush=True)
        return False
