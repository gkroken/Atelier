"""Sign-in through pam_sss and account lookup through SSSD, over HTTP. Run by
scripts/sssd-check.sh. Prints "ok <check>" or "FAIL <check>: why"; exit status 1 if
anything failed. Never prints the password or a cookie.

Usage: flows.py <port>   (CHECK_PASSWORD in the environment)
"""
import http.client
import os
import subprocess
import sys
import urllib.parse

port = int(sys.argv[1])
password = os.environ["CHECK_PASSWORD"]
main = f"localhost:{port}"
failed = False


def check(name, ok, why=""):
    global failed
    print(("ok " if ok else "FAIL ") + name + ("" if ok else ": " + str(why)[:300]), flush=True)
    failed |= not ok


class Browser:
    """Just enough of a browser: one host, its cookies, same-origin POSTs."""

    def __init__(self):
        self.cookies = {}

    def req(self, method, path, form=None, timeout=60):
        c = http.client.HTTPConnection("127.0.0.1", port, timeout=timeout)
        h = {"Host": main}
        if self.cookies:
            h["Cookie"] = "; ".join(f"{k}={v}" for k, v in self.cookies.items())
        body = None
        if form is not None:
            body = urllib.parse.urlencode(form)
            h["Content-Type"] = "application/x-www-form-urlencoded"
            h["Sec-Fetch-Site"] = "same-origin"
            h["Origin"] = "http://" + main
        c.request(method, path, body=body, headers=h)
        r = c.getresponse()
        for k, v in r.getheaders():
            if k.lower() == "set-cookie":
                name, _, rest = v.partition("=")
                val = rest.split(";")[0]
                if val:
                    self.cookies[name] = val
                else:
                    self.cookies.pop(name, None)
        text = r.read().decode("utf-8", "replace")
        return r.status, r.getheader("Location") or "", text

    def sign_in(self, user, pw):
        return self.req("POST", "/signin", {"user": user, "password": pw, "next": "/"})


alice = Browser()
st, loc, _ = alice.sign_in("alice", password)
check("alice signs in with her password through pam_sss", st == 303 and loc == "/", f"{st} {loc}")
st, _, text = alice.req("GET", "/")
check("and sees her dashboard", st == 200 and "Your sessions" in text, st)
st, _, text = alice.req("GET", "/admin/sessions")
check("alice's SSSD group atelier-admins makes her an admin", st == 200, st)
st, _, text = alice.req("GET", "/new")
check("her SSSD group atelier-power grants the Large profile", st == 200 and 'value="large"' in text, st)

st, loc, text = Browser().sign_in("alice", password + "x")
check("a wrong password is refused", st != 303, f"{st} {loc}")
st, loc, text = Browser().sign_in("carol", password)
check("a name SSSD doesn't know is refused", st != 303, f"{st} {loc}")

bob = Browser()
st, loc, _ = bob.sign_in("bob", password)
check("bob signs in", st == 303 and loc == "/", f"{st} {loc}")
st, _, _ = bob.req("GET", "/admin/sessions")
check("bob, not in atelier-admins, gets no admin pages", st in (403, 404), st)
st, _, text = bob.req("GET", "/new")
check("bob isn't offered Large", st == 200 and 'value="large"' not in text and 'value="small"' in text, st)

# A session runs as alice's account ID as SSSD gives it, with only her home.
st, loc, text = alice.req("POST", "/start", {"ide": "code-server", "profile": "small", "image-code-server": "vscode"}, timeout=300)
check("alice starts a VS Code session", st == 303 and loc.startswith("/open/"), f"{st} {loc} {text[:200]}")
if loc.startswith("/open/"):
    sid = loc[len("/open/"):]
    out = subprocess.run(["docker", "ps", "-q", "--filter", f"label=atelier.session={sid}"], capture_output=True, text=True).stdout.split()
    user = mounts = ""
    if out:
        user = subprocess.run(["docker", "inspect", "-f", "{{.Config.User}}", out[0]], capture_output=True, text=True).stdout.strip()
        mounts = subprocess.run(["docker", "inspect", "-f", "{{range .Mounts}}{{.Source}} {{end}}", out[0]], capture_output=True, text=True).stdout.strip()
    check("it runs as alice's SSSD account ID", user == "1500001:1500001", user)
    check("with only her home mounted", mounts == os.environ["CHECK_HOMES"] + "/alice", mounts)
    st, _, _ = alice.req("POST", "/quit", {"id": sid}, timeout=120)
    check("alice quits it", st in (200, 303), st)

sys.exit(1 if failed else 0)
