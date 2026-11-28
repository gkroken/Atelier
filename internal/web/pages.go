package web

import "html/template"

// The pages, server-rendered, working without JavaScript (ui-spec §1.7). The look
// follows ui-spec §2: its colour tokens are the CSS variables below.

const style = `<style>
:root{--surface:#FAF9F7;--raised:#FFF;--border:#E3E0DA;--text:#1F2328;--muted:#5B6169;
--accent:#2F5D62;--running:#2E7D4F;--busy:#8A6D1A;--suspended:#5B6169;--problem:#B3261E;
font:15px/1.45 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;color:var(--text);background:var(--surface)}
@media (prefers-color-scheme:dark){:root{--surface:#16181B;--raised:#1F2226;--border:#34383E;
--text:#E6E3DD;--muted:#A3A9B1;--accent:#7FB3B8;--running:#6BC48F;--busy:#D9B85C;--suspended:#A3A9B1;--problem:#F08A82}}
*{box-sizing:border-box}body{margin:0}
.bar{display:flex;align-items:center;gap:1em;padding:.6em 1.5em;background:var(--raised);border-bottom:1px solid var(--border)}
.bar .brand{font-weight:600;margin-right:auto}.bar form{margin:0}
main{max-width:1120px;margin:0 auto;padding:1.5em}
main.narrow{max-width:40em}
h1{font-size:24px;margin:.2em 0 .6em}h2{font-size:18px;margin:1.4em 0 .4em}
.muted,.meta{color:var(--muted)}.meta{font-size:13px}
.head{display:flex;align-items:baseline;gap:1em;flex-wrap:wrap}.head h1{margin-right:auto}
.rows{background:var(--raised);border:1px solid var(--border);border-radius:8px;margin:0;padding:0;list-style:none}
.rows li{display:flex;align-items:center;gap:.8em;padding:.7em 1em;border-top:1px solid var(--border)}
.rows li:first-child{border-top:0}
.mark{flex:none;width:2.2em;height:2.2em;display:grid;place-items:center;border-radius:6px;
background:color-mix(in srgb,var(--accent) 12%,transparent);font-weight:600;font-size:13px}
.what{flex:1;min-width:0}.what .name{font-weight:600;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.state{flex:none;font-size:13px;white-space:nowrap}
.running{color:var(--running)}.busy{color:var(--busy)}.suspended{color:var(--suspended)}.problem{color:var(--problem)}
.acts{flex:none;display:flex;gap:.4em;align-items:center}.acts form{margin:0}
button,a.button{font:inherit;padding:.35em .9em;border-radius:6px;border:1px solid var(--border);
background:var(--raised);color:var(--text);cursor:pointer;text-decoration:none;display:inline-block}
.primary{background:var(--accent);border-color:var(--accent);color:#fff}
.quiet{border-color:transparent;background:transparent;color:var(--accent)}
.danger{border-color:var(--problem);color:var(--problem)}.danger.primary{background:var(--problem);color:#fff}
:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
a{color:var(--accent)}
.notice{padding:.6em 1em;border-radius:8px;border:1px solid var(--border);background:var(--raised)}
table.data{width:100%;border-collapse:collapse;background:var(--raised);border:1px solid var(--border);border-radius:8px}
.data th,.data td{text-align:left;padding:.5em .8em;border-top:1px solid var(--border);vertical-align:middle}
.data th{font-size:13px;color:var(--muted);font-weight:600;border-top:0}
.data .mark{display:inline-grid;width:1.8em;height:1.8em;vertical-align:middle}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0)}
.bar a{text-decoration:none}.bar .brand{color:var(--text)}
.err{color:var(--problem)}.dev{background:#fe9;color:#1F2328;padding:.5em 1.5em;margin:0}
label{display:block;margin:.6em 0}input[type=text],input[type=password]{width:100%;padding:.4em;font:inherit;border:1px solid var(--border);border-radius:6px}
fieldset{border:0;padding:0;margin:0 0 1em}legend{font-weight:600;margin-bottom:.4em}
.cards{display:flex;gap:.6em;flex-wrap:wrap}.cards label{margin:0;display:flex;align-items:center;gap:.5em;
padding:.6em 1em;border:1px solid var(--border);border-radius:8px;background:var(--raised);cursor:pointer}
.cards label:has(input:checked){border-color:var(--accent);box-shadow:inset 0 0 0 1px var(--accent)}
.foot{display:flex;gap:.6em;justify-content:flex-end;margin-top:1.5em}
ul.points{padding-left:1.2em}
.tabs{display:flex;gap:1.2em;margin-bottom:1em;border-bottom:1px solid var(--border)}
.tabs a{text-decoration:none;padding:.4em 0;color:var(--muted)}.tabs a[aria-current]{color:var(--text);border-bottom:2px solid var(--accent)}
.badge{font-size:12px;padding:.1em .6em;border:1px solid var(--border);border-radius:999px;color:var(--muted)}
code.ref{font-size:13px;word-break:break-all}
@media (max-width:600px){.rows li{flex-wrap:wrap}.what{flex-basis:calc(100% - 3em)}}
@media (prefers-reduced-motion:no-preference){.busy{animation:pulse 1.6s ease-in-out infinite}}
@keyframes pulse{50%{opacity:.55}}
</style>`

const devBanner = `{{if .Dev}}<p class="dev">Development sign-in is on: the password is in the terminal Atelier runs in.</p>{{end}}`

// head starts every page; bar is the signed-in top bar.
const head = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">`

const bar = devBanner + `<header class="bar"><a class="brand" href="/">Atelier</a>{{if .Admin}}<a href="/admin/sessions">Administration</a>{{end}}<span class="muted">{{.User}}</span>
<form method="post" action="/signout"><button class="quiet">Sign out</button></form></header>`

func page(name, title, body string) *template.Template {
	return template.Must(template.New(name).Parse(head + `<title>` + title + `</title>` + style + body))
}

var signinPage = page("signin", "Sign in · Atelier", devBanner+`<main class="narrow">
<h1>Atelier</h1>
{{with .Error}}<p class="err" role="alert">{{.}}</p>{{end}}
{{with .OIDCName}}<p><a class="button primary" href="/signin/oidc?next={{$.Next}}">Sign in with {{.}}</a></p>{{end}}
{{if .PasswordOn}}{{if .OIDCName}}<p>Or with your user name and password:</p>{{end}}
<form method="post" action="/signin">
<input type="hidden" name="next" value="{{.Next}}">
<label>User name <input type="text" name="user" value="{{.User}}" autocomplete="username"{{if not .OIDCName}} autofocus{{end}} required></label>
<label>Password <input type="password" name="password" autocomplete="current-password" required></label>
<button class="primary">Sign in</button>
</form>{{end}}</main>`)

// homePage is the session dashboard (ui-spec §5.2). Actions per state follow the
// availability table (§5): running, Open (primary), Suspend, Quit; suspended, Resume
// (primary), Quit; suspending or resuming, nothing but the busy label.
var homePage = page("home", "Your sessions · Atelier", bar+`<main>
<div class="head"><h1>Your sessions</h1>{{template "count" .Limits}}
<a class="button primary" href="/new">+ New session</a></div>
{{template "capnotice" .Limits}}
{{if not .Rows}}<div class="notice"><h2>No sessions yet</h2>
<p>Start {{.IDEList}}. Your files in your home folder are available in every session.</p>
<p><a class="button primary" href="/new">New session</a></p></div>{{end}}
{{with .Running}}<h2>Running · {{len .}}</h2><ul class="rows">{{range .}}{{template "row" .}}{{end}}</ul>{{end}}
{{with .Suspended}}<h2>Suspended · {{len .}}</h2><ul class="rows">{{range .}}{{template "row" .}}{{end}}</ul>{{end}}
</main>
{{define "row"}}<li id="s-{{.ID}}"><span class="mark" aria-hidden="true">{{.Mark}}</span>
<div class="what"><div class="name">{{.Name}}</div><div class="meta">{{if .Named}}{{.IDE}} · {{end}}{{with .Folder}}{{.}} · {{end}}{{.Started}}{{if not .Busy}} · <a href="/rename?id={{.ID}}">Rename</a>{{end}}</div></div>
<span class="state {{.Class}}">{{.Icon}} {{.StateText}}</span>
<div class="acts">{{if .Busy}}<button disabled>{{.StateText}}</button>
{{else if .Running}}<a class="button primary" href="/open/{{.ID}}" target="atelier-{{.ID}}" rel="noopener">Open</a>
<a class="button quiet" href="/suspend?id={{.ID}}">Suspend</a><a class="button quiet" href="/quit?id={{.ID}}">Quit</a>
{{else if .Suspended}}<form method="post" action="/resume" target="atelier-{{.ID}}"><input type="hidden" name="id" value="{{.ID}}"><button class="primary">Resume</button></form>
<a class="button quiet" href="/quit?id={{.ID}}">Quit</a>{{end}}</div></li>{{end}}`+limitsParts)

// limitsParts are the cap counter and notice, on the dashboard and the New Session
// page.
const limitsParts = `{{define "count"}}{{if .Cap}}<span class="muted">{{.Running}} of {{.Cap}} running</span>{{else if .Running}}<span class="muted">{{.Running}} running</span>{{end}}{{end}}
{{define "capnotice"}}{{if .AtCap}}<p class="notice" role="status">You're at your limit of {{.Cap}} running sessions. Suspend or quit one to start another.</p>{{end}}{{end}}`

// newPage is the New Session dialog as a page (ui-spec §5.3). Only the IDE is chosen
// until images, profiles, names and folders exist (spine #4, #6).
var newPage = page("new", "New session · Atelier", bar+`<main class="narrow">
<h1>New session</h1>
{{template "capnotice" .Limits}}
{{if .Limits.LoadErr}}<p class="notice err" role="alert">We couldn't load your options. Try again in a moment.</p>{{end}}
{{if .NoneGranted}}<p class="notice" role="status">No session size is available to you yet. Ask your administrator for access.</p>{{end}}
<form method="post" action="/start">
<fieldset><legend>IDE</legend><div class="cards">{{range $i, $d := .IDEs}}
<label><input type="radio" name="ide" id="ide-{{$i}}" value="{{$d.Name}}"{{if eq $i 0}} checked{{end}} required><span class="mark" aria-hidden="true">{{$d.Mark}}</span>{{$d.Title}}</label>{{end}}
</div></fieldset>
{{if .Catalogue}}<style>
.imgs{display:none}
{{range $i, $d := .IDEs}}form:has(#ide-{{$i}}:checked) .img-{{$i}}{display:block}
{{if not $d.Images}}form:has(#ide-{{$i}}:checked) button.primary{opacity:.5;pointer-events:none}
{{end}}{{end}}</style>
{{range $i, $d := .IDEs}}<fieldset class="imgs img-{{$i}}"><legend>Image <span class="meta">for {{$d.Title}}</span></legend>
{{with $d.Images}}{{if eq (len .) 1}}{{with index . 0}}<input type="hidden" name="image-{{$d.Name}}" value="{{.Name}}"><p>{{.Title}}{{with .Description}} <span class="meta">· {{.}}</span>{{end}}</p>{{end}}
{{else}}<div class="cards">{{range $j, $m := .}}<label><input type="radio" name="image-{{$d.Name}}" value="{{$m.Name}}"{{if eq $j 0}} checked{{end}}><span>{{$m.Title}}{{with $m.Description}}<br><span class="meta">{{.}}</span>{{end}}</span></label>{{end}}</div>{{end}}
{{else}}<p class="notice" role="status">No image for {{$d.Title}} is available right now. Try another IDE, or ask your administrator.</p>{{end}}
</fieldset>{{end}}{{end}}
{{with .Profiles}}<fieldset><legend>Resources</legend>{{if eq (len .) 1}}{{with index . 0}}<input type="hidden" name="profile" value="{{.Name}}"><p>{{.Title}} · {{.Spec}}</p>{{end}}
{{else}}<div class="cards">{{range $i, $p := .}}<label><input type="radio" name="profile" value="{{$p.Name}}"{{if eq $i 0}} checked{{end}}>{{$p.Title}} <span class="meta">{{$p.Spec}}</span></label>{{end}}</div>{{end}}
{{if $.Limits.Grant.More}}<p class="meta">Need more? Ask your administrator about access to larger sizes.</p>{{end}}</fieldset>{{end}}
<label class="field">Name <span class="meta">(optional)</span><input type="text" name="name" maxlength="{{.MaxName}}" placeholder="For example: Thesis chapter 3"></label>
<label>Folder <span class="meta">(optional)</span><input type="text" name="folder" maxlength="1024" placeholder="~/projects/thesis"></label>
<p class="muted">The IDE opens in this folder. Your whole home folder is available in the session.</p>
<div class="foot">{{template "count" .Limits}}<a class="button" href="/">Cancel</a><button class="primary"{{if .Off}} disabled{{end}}>Start session</button></div>
</form></main>`+limitsParts)

// renamePage changes a session's name; an empty name goes back to the IDE's title.
var renamePage = page("rename", "{{.Title}} · Atelier", bar+`<main class="narrow">
{{with .Session}}<h1>{{$.Title}}</h1>
<form method="post" action="/rename"><input type="hidden" name="id" value="{{.ID}}">
<label class="field">Name<input type="text" name="name" value="{{.Name}}" maxlength="80" autofocus></label>
<p class="meta">Leave it empty to show the IDE's name ({{$.IDE}}).</p>
<div class="foot"><a class="button" href="/">Cancel</a><button class="primary">Save</button></div></form>{{end}}
</main>`)

// confirmPage asks before a suspend or quit (ui-spec §5.4), naming what happens to the
// user's work. The safe choice comes first and has focus for a quit.
var confirmPage = page("confirm", "{{.Title}} · Atelier", bar+`<main class="narrow">
{{with .Session}}<h1>{{$.Title}}</h1>
{{if eq $.Action "suspend"}}<p>Suspending frees this session's memory. You can resume it later; resuming takes about as long as starting a session.</p>
<ul class="points"><li>Files saved in your home folder are kept.</li>
<li><strong>Running code stops.</strong> Anything still computing is lost.</li>
<li>{{if $.Keeps}}{{$.Keeps}} Save your open files first.{{else}}Save your files first. Variables in memory and running kernels are not kept.{{end}}</li></ul>
{{else}}<p>The session ends and can't be resumed.</p>
<ul class="points"><li>Files saved in your home folder are kept, including installed R and Python packages.</li>
<li><strong>Not kept:</strong> unsaved changes in editors, variables in memory, running code, and this session's open tabs and history.</li>
<li>Save your work in {{$.IDE}} before you quit. Atelier can't tell whether anything is unsaved.</li></ul>{{end}}
<form method="post" action="/{{$.Action}}"><input type="hidden" name="id" value="{{.ID}}">
<div class="foot"><a class="button" href="/"{{if eq $.Action "quit"}} autofocus{{end}}>Cancel</a>
<button class="primary{{if eq $.Action "quit"}} danger{{end}}">{{$.Confirm}}</button></div></form>{{end}}
</main>`)

var suspendedPage = page("suspended", "Suspended · Atelier", devBanner+`<main class="narrow">
<h1>{{.IDE}} is suspended</h1>
<p>Its files are safe. Resuming takes about as long as starting a session.</p>
<form method="post" action="/resume"><input type="hidden" name="id" value="{{.ID}}"><button class="primary" autofocus>Resume</button></form>
<p><a href="/">Back to Atelier</a></p></main>`)

// adminSessionsPage is the session overview (ui-spec §6.1), without live CPU and
// memory figures yet: the limits each session got, and the memory they reserve.
var adminSessionsPage = page("admin-sessions", "Sessions · Administration · Atelier", bar+`<main>
`+adminTabs+`
<div class="head"><h1>Sessions</h1><span class="muted">{{.Summary}}</span></div>
{{if not .Rows}}<p class="notice">No sessions are running or suspended.</p>{{else}}
<table class="data"><thead><tr><th scope="col">Owner</th><th scope="col">Session</th><th scope="col">State</th><th scope="col">Profile</th><th scope="col">Limits</th><th scope="col">Age</th><th scope="col"><span class="sr">Actions</span></th></tr></thead><tbody>
{{range .Rows}}<tr id="a-{{.ID}}"><td>{{.Owner}}</td><td><span class="mark" aria-hidden="true">{{.Mark}}</span> {{.Name}}{{if or (ne .Name .IDE) .Folder}}<div class="meta">{{if ne .Name .IDE}}{{.IDE}}{{end}}{{if and (ne .Name .IDE) .Folder}} · {{end}}{{.Folder}}</div>{{end}}</td>
<td class="{{.Class}}">{{.StateText}}</td><td>{{.Profile}}</td><td>{{.Limits}}</td><td>{{.Age}}</td>
<td class="acts">{{if .Running}}<a class="button quiet" href="/admin/suspend?id={{.ID}}">Suspend</a>{{end}}{{if or .Running .Suspended}}<a class="button quiet danger" href="/admin/terminate?id={{.ID}}">Terminate</a>{{end}}</td></tr>
{{end}}</tbody></table>{{end}}
</main>`)

// adminTabs are the admin pages' own navigation.
const adminTabs = `<nav class="tabs" aria-label="Administration"><a href="/admin/sessions"{{if eq .Tab "sessions"}} aria-current="page"{{end}}>Sessions</a><a href="/admin/images"{{if eq .Tab "images"}} aria-current="page"{{end}}>Images</a></nav>`

// adminImagesPage is the image catalogue (ui-spec §6.3): read-only, configuration
// owned, with Retry pull on a failed or missing image (D5). While an image pulls, the
// page reloads itself every 5 s (no JavaScript).
var adminImagesPage = page("admin-images", "Images · Administration · Atelier", `{{if .Refresh}}<meta http-equiv="refresh" content="5">{{end}}`+bar+`<main>
`+adminTabs+`
<div class="head"><h1>Images</h1><span class="badge">Config</span></div>
<p class="notice">Images are managed in atelier.yaml. To add, change or retire one, edit the file, check it with <code>atelier -config-check</code>, and restart Atelier. New images are pulled automatically.{{if .BuiltIn}} The file lists no images, so Atelier uses its built-in image for each IDE.{{end}}</p>
{{if not .Rows}}<p class="notice">No images are configured. Add one to atelier.yaml to let users start sessions.</p>{{else}}
<table class="data"><thead><tr><th scope="col">Image</th><th scope="col">Reference</th><th scope="col">IDEs</th><th scope="col">Readiness</th><th scope="col">Pulled</th><th scope="col">In use</th><th scope="col"><span class="sr">Actions</span></th></tr></thead><tbody>
{{range .Rows}}<tr id="img-{{.Name}}"><td>{{.Title}}{{with .Description}}<div class="meta">{{.}}</div>{{end}}</td>
<td><code class="ref" title="{{.Reference}}">{{.Reference}}</code></td>
<td>{{range .IDEs}}<div><span class="mark" aria-hidden="true">{{.Mark}}</span> {{.Title}}</div>{{end}}</td>
<td><span class="{{.Class}}">{{.State}}</span>{{with .Error}}<div><code class="ref">{{.}}</code></div>{{end}}{{with .Detail}}<div class="meta">{{.}}</div>{{end}}</td>
<td>{{.Pulled}}</td><td>{{.InUse}}</td>
<td class="acts">{{if .Retry}}<form method="post" action="/admin/images/retry"><input type="hidden" name="name" value="{{.Name}}"><button>Retry pull</button></form>{{end}}</td></tr>
{{end}}</tbody></table>{{end}}
{{with .Retired}}<h2>Retired, still in use</h2>
<p class="muted">No longer in atelier.yaml, so not offered for new sessions. Sessions already using them keep running.</p>
<table class="data"><thead><tr><th scope="col">Reference</th><th scope="col">In use</th></tr></thead><tbody>
{{range .}}<tr><td><code class="ref">{{.Reference}}</code></td><td>{{.InUse}}</td></tr>{{end}}</tbody></table>{{end}}
</main>`)

// adminConfirmPage asks before an admin suspend or terminate (ui-spec §6.2). It names
// the owner, and offers no way into the session.
var adminConfirmPage = page("admin-confirm", "Administration · Atelier", bar+`<main class="narrow">
{{if eq .Action "suspend"}}<h1>Suspend “{{.Name}}” ({{.Owner}})?</h1>
<p>Running code in it stops. {{.Owner}} can resume it, and will see it was suspended by an administrator.</p>
{{else}}<h1>Terminate “{{.Name}}” ({{.Owner}})?</h1>
<p>The session ends and can't be resumed. Files in {{.Owner}}'s home folder are kept; unsaved changes, variables in memory and running code are lost.</p>{{end}}
<form method="post" action="/admin/{{.Action}}"><input type="hidden" name="id" value="{{.ID}}">
<div class="foot"><a class="button" href="/admin/sessions" autofocus>Cancel</a>
<button class="primary{{if eq .Action "terminate"}} danger{{end}}">{{if eq .Action "suspend"}}Suspend session{{else}}Terminate session{{end}}</button></div></form>
</main>`)

var errorPage = page("error", "Atelier", `<main class="narrow">
<p role="alert">{{.Message}}</p><p><a href="{{.Back}}">Back to Atelier</a></p></main>`)
