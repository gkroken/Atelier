// Atelier's dashboard script (ui-spec §1.7, §4.1, §5.3-5.4), on the user's dashboard
// and the admin sessions overview. The pages work without it: every action is a form
// or a link with a full page load. With it:
//
//   - the sessions list follows changes made elsewhere (another tab, another browser,
//     an idle suspend, an administrator) within 5 s, without a reload, keeping focus;
//     state changes are announced through one polite live region, at most every 2 s;
//   - New session, Rename, Suspend and Quit open as dialogs over the list, and their
//     forms are sent in the background, the row showing "Suspending…" at once;
//   - Start session opens the session in a new tab, leaving the list where it was.
//
// Polling pauses while the tab is hidden, and stops after 30 minutes without any
// input in the tab, so a forgotten tab neither loads the server nor counts as use of
// the sign-in for ever; the next key press, click or return to the tab resumes it.
// Nothing here reads cookies or builds HTML from strings: content comes from Atelier's
// own server-rendered pages, moved over as DOM nodes; messages are set as text.
(() => {
  "use strict";
  const main = document.querySelector("main[data-live]");
  if (!main || typeof HTMLDialogElement !== "function") return;

  const POLL = 5000, FAST = 1000, FAST_FOR = 15000, IDLE = 30 * 60 * 1000, SAY_EVERY = 2000;
  const live = document.getElementById("live");
  const dialog = document.createElement("dialog");
  dialog.className = "modal";
  document.body.append(dialog);

  // The page polls itself; a row is any element with an id and a data-state (and
  // data-name and data-say for announcements).
  const here = location.pathname + location.search, ROW = "[id][data-state]";
  let lastInput = Date.now(), fastUntil = 0, timer = 0, inFlight = 0, opener = null;

  // ---- polling ----

  const idle = () => Date.now() - lastInput > IDLE;
  const blocked = () => inFlight > 0 || dialog.open || main.querySelector("details[open]");

  function schedule(ms) {
    clearTimeout(timer);
    timer = setTimeout(tick, ms ?? (Date.now() < fastUntil ? FAST : POLL));
  }
  function soon() {
    fastUntil = Date.now() + FAST_FOR;
    schedule(FAST);
  }

  async function tick() {
    if (document.hidden || idle()) return; // input or a return to the tab resumes
    if (!blocked()) {
      try {
        const res = await fetch(here, { cache: "no-store", credentials: "same-origin" });
        if (new URL(res.url).pathname !== location.pathname) {
          location.reload(); // signed out: the page load goes to sign-in
          return;
        }
        if (res.ok) apply(await res.text());
      } catch (_) {
        // Offline or restarting: try again on the next tick.
      }
    }
    schedule();
  }

  for (const ev of ["keydown", "pointerdown", "pointermove", "wheel", "focus"]) {
    addEventListener(ev, () => {
      const was = idle();
      lastInput = Date.now();
      if (was) schedule(0);
    }, { passive: true, capture: true });
  }
  document.addEventListener("visibilitychange", () => {
    if (!document.hidden) schedule(0);
  });

  // apply puts a fresh dashboard's list in place of the current one, unless the user
  // is in the middle of something (a menu or dialog open, an action on its way).
  function apply(html) {
    const next = new DOMParser().parseFromString(html, "text/html").querySelector("main[data-live]");
    if (!next || blocked() || next.innerHTML === main.innerHTML) return;
    const before = states(main), order = [...before.keys()], focus = focusKey();
    main.replaceChildren(...next.childNodes);
    restoreFocus(focus, order);
    announce(before, states(main));
  }

  function states(root) {
    const m = new Map();
    for (const r of root.querySelectorAll(ROW)) m.set(r.id, { name: r.dataset.name, state: r.dataset.state, say: r.dataset.say });
    return m;
  }

  // focusKey is where focus is in the list: its row, and which of the row's controls.
  function focusKey() {
    const el = document.activeElement;
    if (!el || !main.contains(el) || el === main) return null;
    const row = el.closest(ROW);
    if (!row) return { selector: el.id ? "#" + CSS.escape(el.id) : null };
    return { row: row.id, index: controls(row).indexOf(el) };
  }
  function controls(row) {
    return [...row.querySelectorAll("a[href], button, summary, input:not([type=hidden])")];
  }
  function restoreFocus(key, order) {
    if (!key) return;
    if (!key.row) {
      const el = key.selector && main.querySelector(key.selector);
      (el || main.querySelector("h1")).focus();
      return;
    }
    const row = document.getElementById(key.row);
    if (row) {
      const cs = controls(row);
      (cs[key.index] || cs[0] || row).focus();
      return;
    }
    // The row went (quit elsewhere): the next row that is still here, else the heading.
    for (const id of order.slice(order.indexOf(key.row) + 1).concat(order.slice(0, order.indexOf(key.row)).reverse())) {
      const r = document.getElementById(id);
      if (r) {
        (controls(r)[0] || r).focus();
        return;
      }
    }
    main.querySelector("h1").focus();
  }

  // ---- announcements ----

  let said = 0, queue = [], sayTimer = 0;
  function announce(before, after) {
    for (const [id, s] of after) {
      const old = before.get(id);
      // data-state is the state alone ("running"); data-say its words, which also
      // carry a clock ("Suspended 2 min ago") that mustn't be announced every minute.
      if (!old || old.state !== s.state) queue.push(s.name + ": " + s.say + ".");
    }
    for (const [id, s] of before) if (!after.has(id)) queue.push(s.name + " has ended.");
    flush();
  }
  function flush() {
    if (!queue.length || sayTimer) return;
    const wait = Math.max(0, said + SAY_EVERY - Date.now());
    sayTimer = setTimeout(() => {
      sayTimer = 0;
      said = Date.now();
      live.textContent = queue.join(" ");
      queue = [];
    }, wait);
  }

  // ---- dialogs ----

  document.addEventListener("click", async (e) => {
    const a = e.target.closest && e.target.closest("a[data-dialog]");
    if (!a || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    e.preventDefault();
    const menu = a.closest("details");
    if (menu) menu.open = false;
    opener = menu ? menu.querySelector("summary") : a;
    try {
      const res = await fetch(a.href, { credentials: "same-origin" });
      const form = res.ok && new URL(res.url).pathname === new URL(a.href).pathname &&
        new DOMParser().parseFromString(await res.text(), "text/html").querySelector("main .dialog");
      if (!form) throw new Error("no dialog");
      show(form);
    } catch (_) {
      location.href = a.href; // the page itself says what's wrong
    }
  });

  function show(content) {
    dialog.replaceChildren(content);
    if (!dialog.open) dialog.showModal();
    const first = dialog.querySelector("[autofocus]") ||
      dialog.querySelector("input:not([type=hidden]):checked, input:not([type=hidden]):not([type=radio]), select, textarea") ||
      dialog.querySelector(".foot a, .foot button");
    if (first) first.focus();
  }

  // Cancel and × are links home: in a dialog they close it.
  dialog.addEventListener("click", (e) => {
    const a = e.target.closest && e.target.closest("a[href='/']");
    if (a) {
      e.preventDefault();
      dialog.close();
    }
  });
  dialog.addEventListener("close", () => {
    dialog.replaceChildren();
    if (opener && opener.isConnected) opener.focus();
    else main.querySelector("h1").focus();
    opener = null;
    schedule(0);
  });

  // ---- forms ----

  const verbs = { "/suspend": "Suspending…", "/quit": "Quitting…" };

  document.addEventListener("submit", (e) => {
    const form = e.target;
    if (!(main.contains(form) || dialog.contains(form)) || form.method === "dialog") return;
    const action = new URL(form.action).pathname;
    if (action === "/start") {
      // The session opens in a tab of its own, as Open and Resume do; the list stays.
      form.target = "_blank";
      form.rel = "noopener";
      setTimeout(() => dialog.close(), 0);
      soon();
      return;
    }
    if (form.target) {
      soon(); // Resume: its own tab
      return;
    }
    e.preventDefault();
    send(form, action);
  });

  async function send(form, action) {
    const body = new URLSearchParams(new FormData(form));
    const id = body.get("id");
    const menu = form.closest("details");
    if (menu) menu.open = false;
    if (dialog.open) dialog.close();
    const row = id && document.getElementById("s-" + id);
    if (row && verbs[action]) busyRow(row, verbs[action]);
    inFlight++;
    let res = null, html = "";
    try {
      res = await fetch(form.action, { method: "POST", body, credentials: "same-origin" });
      html = await res.text();
    } catch (_) {
      // res stays null: said below
    }
    inFlight--;
    if (res && res.ok && new URL(res.url).pathname === location.pathname) {
      apply(html);
    } else {
      failed(html);
    }
    soon();
  }

  function busyRow(row, verb) {
    const acts = row.querySelector(".acts");
    const b = document.createElement("button");
    b.disabled = true;
    b.textContent = verb;
    if (acts) acts.replaceChildren(b);
    const st = row.querySelector(".st");
    if (st) {
      st.className = "st busy";
      st.textContent = verb;
    }
  }

  // failed shows why an action didn't happen, from Atelier's own error page, in a
  // dialog; the next poll puts the row back in its real state.
  function failed(html) {
    let msg = "";
    if (html) {
      const n = new DOMParser().parseFromString(html, "text/html").querySelector("[role=alert], .notice.err");
      msg = n ? n.textContent.trim() : "";
    }
    const box = document.createElement("form");
    box.method = "dialog";
    box.className = "dialog confirm";
    const body = document.createElement("div");
    body.className = "body";
    const p = document.createElement("p");
    p.className = "notice err";
    p.setAttribute("role", "alert");
    p.textContent = msg || "That didn't work: Atelier didn't answer. Check your connection and try again.";
    body.append(p);
    const foot = document.createElement("div");
    foot.className = "foot";
    const ok = document.createElement("button");
    ok.className = "primary";
    ok.textContent = "Close";
    foot.append(ok);
    box.append(body, foot);
    opener = null;
    show(box);
  }

  schedule();
})();
