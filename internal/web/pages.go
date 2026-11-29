package web

import "html/template"

// The pages, server-rendered, working without JavaScript (ui-spec §1.7). The look
// follows ui-spec §2 and the mockups in docs/design/mockups: its colour tokens are the
// CSS variables below; menus are <details> disclosures, so they need no script.

const style = `<style>
:root{--surface:#FAF9F7;--surface-2:#F3F1ED;--raised:#FFF;--border:#E3E0DA;--border-strong:#CBC6BD;
--text:#1F2328;--muted:#5B6169;--accent:#2F5D62;--accent-hover:#24494D;--accent-soft:#EAF1F1;
--running:#2E7D4F;--busy:#8A6D1A;--suspended:#5B6169;--problem:#B3261E;--problem-soft:#FBEDEC;
--config:#4A4A8A;--config-soft:#EEEEF7;--shadow:0 1px 2px rgba(31,35,40,.06);--pop:0 8px 24px rgba(31,35,40,.14);
color-scheme:light;font:15px/1.45 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif;color:var(--text);background:var(--surface);
-webkit-font-smoothing:antialiased;font-variant-numeric:tabular-nums}
@media (prefers-color-scheme:dark){:root{color-scheme:dark;--surface:#16181B;--surface-2:#1B1E22;--raised:#1F2226;--border:#34383E;--border-strong:#4A4F57;
--text:#E6E3DD;--muted:#A3A9B1;--accent:#7FB3B8;--accent-hover:#9CC6CA;--accent-soft:#1E2E30;--running:#6BC48F;--busy:#D9B85C;
--suspended:#A3A9B1;--problem:#F08A82;--problem-soft:#3A2220;--config:#B9B9EE;--config-soft:#2A2A40;--shadow:none;--pop:0 8px 24px rgba(0,0,0,.5)}}
*{box-sizing:border-box}body{margin:0;min-height:100vh}
a{color:var(--accent);text-underline-offset:2px}a:hover{color:var(--accent-hover)}
:focus-visible{outline:2px solid var(--accent);outline-offset:2px;border-radius:4px}
code,.mono{font-family:ui-monospace,"SF Mono",Menlo,Consolas,monospace;font-size:13px}
h1{font-size:24px;line-height:1.25;margin:0;letter-spacing:-.01em}
h2{font-size:15px;margin:28px 0 8px;font-weight:600}
p{margin:0 0 12px}
.muted,.meta{color:var(--muted)}.meta{font-size:13px}
.sr{position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0 0 0 0);white-space:nowrap}
.dev{background:#FCEFC7;color:#5C4813;padding:6px 24px;margin:0;font-size:13px;text-align:center;border-bottom:1px solid #EBD88F}

/* Top bar */
.bar{height:56px;display:flex;align-items:stretch;gap:28px;padding:0 24px;background:var(--raised);border-bottom:1px solid var(--border)}
.bar .brand{display:flex;align-items:center;font-weight:700;font-size:18px;color:var(--text);text-decoration:none;letter-spacing:-.01em}
.bar nav{display:flex;gap:24px;margin-right:auto}
.bar nav a{display:flex;align-items:center;color:var(--muted);text-decoration:none;font-weight:600;border-bottom:2px solid transparent;margin-bottom:-1px}
.bar nav a:hover{color:var(--text)}.bar nav a[aria-current]{color:var(--text);border-bottom-color:var(--accent)}
.bar .menu{align-self:center}

/* Menus: a <details> disclosure with a popover panel */
.menu{position:relative}
.menu>summary{list-style:none;cursor:pointer;display:flex;align-items:center;gap:6px;height:36px;padding:0 10px;border-radius:6px;color:var(--text)}
.menu>summary::-webkit-details-marker{display:none}
.menu>summary:hover{background:var(--surface-2)}
.menu[open]>summary{background:var(--surface-2)}
.menu .pop{position:absolute;right:0;top:calc(100% + 4px);z-index:10;min-width:200px;padding:6px;background:var(--raised);
border:1px solid var(--border);border-radius:8px;box-shadow:var(--pop);animation:fade .12s ease-out}
.menu .pop a,.menu .pop button{display:flex;width:100%;align-items:center;height:36px;padding:0 10px;border:0;border-radius:6px;
background:none;color:var(--text);font:inherit;text-align:left;text-decoration:none;cursor:pointer}
.menu .pop a:hover,.menu .pop button:hover{background:var(--surface-2)}
.menu .pop .danger{color:var(--problem)}
.menu .pop form{margin:0}.menu .pop hr{border:0;border-top:1px solid var(--border);margin:6px 0}
.menu .pop .who{padding:6px 10px 8px}.menu .pop .who strong{display:block}
.menu .pop .foot-note{padding:6px 10px 4px;font-size:13px;color:var(--muted)}
.chev{width:10px;height:10px;opacity:.7}
.more>summary{width:36px;justify-content:center;font-size:18px;letter-spacing:1px;color:var(--muted)}

/* Layout */
main{max-width:1120px;margin:0 auto;padding:32px 24px 64px}
main.wide{max-width:1360px}
main.narrow{max-width:640px}
.head{display:flex;align-items:center;gap:16px;flex-wrap:wrap;margin-bottom:20px}
.head h1{margin-right:auto}
.head .title{display:flex;align-items:center;gap:12px;margin-right:auto}
.sub{color:var(--muted);margin:-12px 0 20px}

/* Buttons */
button,a.button{font:inherit;font-weight:600;font-size:14px;height:36px;padding:0 14px;border-radius:6px;
border:1px solid var(--border-strong);background:var(--raised);color:var(--text);cursor:pointer;text-decoration:none;
display:inline-flex;align-items:center;justify-content:center;gap:6px;white-space:nowrap;transition:background .15s,border-color .15s}
button:hover,a.button:hover{background:var(--surface-2);color:var(--text)}
.primary,a.button.primary{background:var(--accent);border-color:var(--accent);color:#fff}
.primary:hover,a.button.primary:hover{background:var(--accent-hover);border-color:var(--accent-hover);color:#fff}
@media (prefers-color-scheme:dark){.primary,a.button.primary,.primary:hover,a.button.primary:hover{color:#10292B}}
.outline,a.button.outline{border-color:var(--accent);color:var(--accent);min-width:88px}
.outline:hover,a.button.outline:hover{background:var(--accent-soft);color:var(--accent)}
.quiet,a.button.quiet{border-color:transparent;background:transparent;color:var(--accent)}
.quiet:hover,a.button.quiet:hover{background:var(--accent-soft);color:var(--accent)}
.danger,a.button.danger{border-color:var(--problem);color:var(--problem)}
.danger:hover,a.button.danger:hover{background:var(--problem-soft);color:var(--problem)}
.danger.primary{background:var(--problem);color:#fff}.danger.primary:hover{background:var(--problem);filter:brightness(.92);color:#fff}
button[disabled]{opacity:.5;cursor:not-allowed}
.block{width:100%;height:42px}
.ico{width:14px;height:14px;flex:none}

/* IDE tiles */
.mark{flex:none;width:36px;height:36px;display:inline-grid;place-items:center;border-radius:6px;font:600 13px ui-monospace,"SF Mono",Menlo,Consolas,monospace;
background:color-mix(in srgb,var(--tint,var(--accent)) 13%,var(--raised));color:color-mix(in srgb,var(--tint,var(--accent)) 85%,var(--text))}
.mark.sm{width:22px;height:22px;font-size:11px;border-radius:4px}
.ide{display:inline-flex;align-items:center;gap:8px;white-space:nowrap}

/* Status */
.st{display:inline-flex;align-items:center;gap:6px;font-weight:600;font-size:14px;white-space:nowrap}
.st .glyph{font-size:.72em;line-height:1}
.dot{width:8px;height:8px;border-radius:50%;background:currentColor;flex:none}
.running{color:var(--running)}.busy{color:var(--busy)}.suspended{color:var(--suspended)}.problem{color:var(--problem)}
@media (prefers-reduced-motion:no-preference){.busy .glyph{animation:pulse 1.6s ease-in-out infinite}.menu .pop{animation:fade .12s ease-out}}
@keyframes pulse{50%{opacity:.4}}
@keyframes fade{from{opacity:0;transform:translateY(-2px)}to{opacity:1;transform:none}}

/* Panels, notices, badges */
.panel{background:var(--raised);border:1px solid var(--border);border-radius:8px;box-shadow:var(--shadow)}
.notice{display:flex;gap:10px;align-items:flex-start;padding:12px 16px;margin:0 0 20px;border-radius:8px;border:1px solid var(--border);background:var(--raised)}
.notice.info{background:var(--accent-soft);border-color:color-mix(in srgb,var(--accent) 25%,transparent)}
.notice.warn{background:#FCF6E6;border-color:#EAD9A6}
.notice.err{background:var(--problem-soft);border-color:color-mix(in srgb,var(--problem) 30%,transparent);color:var(--text)}
@media (prefers-color-scheme:dark){.notice.warn{background:#2E2814;border-color:#5C4E22}}
.output{white-space:pre-wrap;word-break:break-word;font:13px/1.5 var(--mono,ui-monospace,monospace);background:var(--raised);border:1px solid var(--border);border-radius:8px;padding:12px 16px;max-height:70vh;overflow:auto}
.notice p{margin:0}.notice.ended p{flex:1}.notice form.dismiss{margin:-6px -8px -6px 0}.notice .ico{width:18px;height:18px;margin-top:1px;color:var(--accent)}
.notice.err .ico{color:var(--problem)}.notice.warn .ico{color:var(--busy)}
.badge{display:inline-flex;align-items:center;height:22px;padding:0 9px;border-radius:999px;font-size:12px;font-weight:600;
background:var(--surface-2);color:var(--muted);border:1px solid var(--border)}
.badge.config{background:var(--config-soft);color:var(--config);border-color:transparent}
.source{margin:-12px 0 18px}
.chip{display:inline-flex;align-items:center;height:22px;padding:0 8px;margin:0 4px 4px 0;border-radius:6px;border:1px solid var(--border);font-size:12.5px;color:var(--muted)}
.chip.on{background:var(--config-soft);color:var(--config);border-color:transparent;font-weight:600}
.lookup{padding:20px 24px;margin-bottom:8px}.lookup h2{margin:0 0 12px}
.lookup form{display:flex;gap:8px;align-items:flex-end;max-width:520px}.lookup form label{flex:1}
.lookup form input{width:100%}
.result{margin-top:18px;padding-top:18px;border-top:1px solid var(--border)}
dl.kv{display:grid;grid-template-columns:max-content minmax(0,1fr);gap:10px 24px;margin:0}
dl.kv dt{color:var(--muted)}dl.kv dd{margin:0}
.cols{display:grid;grid-template-columns:repeat(auto-fit,minmax(320px,1fr));gap:20px;margin-top:32px}
.cols .panel{padding:20px 24px}.cols h2{margin:0 0 14px}
a.rowlink{color:inherit;text-decoration:none}a.rowlink:hover{color:var(--accent);text-decoration:underline}
.crumbs{display:flex;gap:8px;font-size:13px;color:var(--muted);margin:0 0 14px}.crumbs a{color:var(--muted)}
.head .acts{display:flex;gap:8px}
.note{display:flex;gap:6px;align-items:flex-start;margin-top:6px;font-size:13px}.note.warn{color:var(--busy)}
details.tech{margin-top:18px;border-top:1px solid var(--border);padding-top:12px}details.tech summary{cursor:pointer;color:var(--muted);font-size:13px}
details.tech dl{margin-top:12px}details.tech code{font-size:12px;word-break:break-all}
ol.timeline{list-style:none;margin:0;padding:0}
ol.timeline li{display:grid;grid-template-columns:110px minmax(0,1fr);gap:12px;padding:9px 0;border-bottom:1px solid var(--border)}
ol.timeline li:last-child{border-bottom:0}
ol.timeline .when{color:var(--muted);font-variant-numeric:tabular-nums;font-size:13px}
ol.timeline .what .meta{display:block;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
ol.timeline li.problem .what{color:var(--problem)}
.err{color:var(--problem)}

/* Dashboard rows */
.rows{background:var(--raised);border:1px solid var(--border);border-radius:8px;margin:0;padding:0;list-style:none;box-shadow:var(--shadow)}
.rows li{display:grid;grid-template-columns:36px minmax(0,1fr) 280px 148px;align-items:center;gap:16px;padding:14px 16px;border-top:1px solid var(--border)}
.rows li:first-child{border-top:0}
.rows li:hover{background:color-mix(in srgb,var(--surface-2) 55%,var(--raised))}
.rows li:first-child:hover{border-radius:8px 8px 0 0}.rows li:last-child:hover{border-radius:0 0 8px 8px}
.what{min-width:0}
.what .name{font-weight:600;font-size:16px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.what .meta,.state .meta{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.state{min-width:0}.state .st{white-space:normal;display:block}.state .st .glyph{display:inline-block;width:1em;margin-right:4px}
.acts{display:flex;gap:8px;align-items:center;justify-content:flex-end}.acts form{margin:0}
.empty{text-align:center;padding:48px 24px}
.empty h2{font-size:18px;margin:0 0 6px}.empty p{color:var(--muted);max-width:44ch;margin:0 auto 20px}

/* Forms */
form{margin:0}
label{display:block}
.field{margin:0 0 16px}
.field>span:first-child,.lbl{display:block;font-weight:600;font-size:14px;margin-bottom:6px}
.opt{font-weight:400;color:var(--muted)}
input[type=text],input[type=password]{width:100%;height:40px;padding:0 12px;font:inherit;color:var(--text);background:var(--raised);
border:1px solid var(--border-strong);border-radius:6px;transition:border-color .15s,box-shadow .15s}
input[type=text]:hover,input[type=password]:hover{border-color:var(--muted)}
input[type=text]:focus,input[type=password]:focus{outline:0;border-color:var(--accent);box-shadow:0 0 0 3px color-mix(in srgb,var(--accent) 22%,transparent)}
input::placeholder{color:color-mix(in srgb,var(--muted) 75%,transparent)}
.affix{display:flex;align-items:stretch}
.affix>span{display:flex;align-items:center;padding:0 10px;border:1px solid var(--border-strong);border-right:0;border-radius:6px 0 0 6px;
background:var(--surface-2);color:var(--muted);font:13px ui-monospace,"SF Mono",Menlo,Consolas,monospace}
.affix input{border-radius:0 6px 6px 0;font-family:ui-monospace,"SF Mono",Menlo,Consolas,monospace;font-size:14px}
.help{font-size:13px;color:var(--muted);margin-top:6px}
.two{display:grid;grid-template-columns:1fr 1fr;gap:16px}
fieldset{border:0;padding:0;margin:0 0 22px;min-width:0}fieldset .notice{margin:0}
legend{font-weight:600;font-size:14px;margin-bottom:8px;padding:0}
input[type=radio]{accent-color:var(--accent);width:16px;height:16px;margin:0;flex:none}

/* Choice cards (IDE) and option rows (image, size) */
.cards{display:grid;grid-template-columns:repeat(auto-fit,minmax(150px,1fr));gap:10px}
.cards label{position:relative;display:flex;align-items:center;gap:10px;padding:12px;border:1px solid var(--border-strong);border-radius:8px;
background:var(--raised);cursor:pointer;font-weight:600;transition:border-color .15s,background .15s}
.cards label:hover{border-color:var(--muted)}
.cards input{position:absolute;inset:0;z-index:1;width:100%;height:100%;margin:0;opacity:0;cursor:pointer}
.cards label:has(input:checked){border-color:var(--accent);background:var(--accent-soft);box-shadow:inset 0 0 0 1px var(--accent)}
.cards label:has(input:focus-visible){outline:2px solid var(--accent);outline-offset:2px}
.options{display:grid;gap:8px}
.options label{display:flex;align-items:center;gap:12px;min-height:44px;padding:10px 14px;border:1px solid var(--border-strong);border-radius:8px;
background:var(--raised);cursor:pointer;transition:border-color .15s,background .15s}
.options label:hover{border-color:var(--muted)}
.options label:has(input:checked){border-color:var(--accent);background:var(--accent-soft)}
.options .t{font-weight:600}.options .d{margin-left:auto;color:var(--muted);font-size:13px;text-align:right}
.fixed{display:flex;gap:12px;align-items:center;padding:10px 14px;border:1px solid var(--border);border-radius:8px;background:var(--surface-2);margin:0}
.fixed .t{font-weight:600}.fixed .d{margin-left:auto;color:var(--muted);font-size:13px}

/* Dialog-styled pages */
.dialog{background:var(--raised);border:1px solid var(--border);border-radius:10px;box-shadow:var(--pop)}
.dialog>header{display:flex;align-items:center;gap:12px;padding:18px 24px;border-bottom:1px solid var(--border)}
.dialog>header h1{font-size:20px;margin-right:auto}
.dialog .close{width:32px;height:32px;display:grid;place-items:center;border-radius:6px;color:var(--muted);text-decoration:none;font-size:20px;line-height:1}
.dialog .close:hover{background:var(--surface-2);color:var(--text)}
.dialog .body{padding:22px 24px 4px}
.dialog .body>.notice{margin-bottom:18px}
.foot{display:flex;gap:10px;align-items:center;justify-content:flex-end;padding:16px 24px;border-top:1px solid var(--border);
background:color-mix(in srgb,var(--surface-2) 60%,var(--raised));border-radius:0 0 10px 10px}
.foot .count{margin-right:auto;color:var(--muted);font-size:14px}
.confirm .body{padding:24px}
.confirm h1{font-size:20px;margin:0 0 12px}
ul.points{list-style:none;padding:0;margin:16px 0 0;display:grid;gap:10px}
ul.points li{position:relative;padding-left:22px}
ul.points li::before{content:"";position:absolute;left:4px;top:.55em;width:7px;height:7px;border-radius:50%;background:var(--border-strong)}
ul.points li.keep::before{background:var(--running)}ul.points li.lose::before{background:var(--problem)}

/* Sign-in */
.signin{max-width:400px;margin:0 auto;padding:12vh 24px 48px}
.signin .brandline{text-align:center;margin:0 -120px 24px}
.signin .brandline h1{font-size:30px;font-weight:700}
.signin .brandline p{color:var(--muted);margin:6px 0 0}
.signin .panel{padding:28px}
.signin h2{font-size:18px;margin:0 0 18px}
.signin .or{display:flex;align-items:center;gap:12px;color:var(--muted);font-size:13px;margin:18px 0}
.signin .or::before,.signin .or::after{content:"";flex:1;border-top:1px solid var(--border)}
.signin .alert{margin-bottom:16px}

/* Admin */
.tabs{display:flex;gap:28px;margin:0 0 24px;border-bottom:1px solid var(--border)}
.tabs a{text-decoration:none;padding:10px 0;color:var(--muted);font-weight:600;border-bottom:2px solid transparent;margin-bottom:-1px}
.tabs a:hover{color:var(--text)}.tabs a[aria-current]{color:var(--text);border-bottom-color:var(--accent)}
.table{background:var(--raised);border:1px solid var(--border);border-radius:8px;overflow-x:auto;box-shadow:var(--shadow)}
table.data{width:100%;border-collapse:collapse}
.data th,.data td{text-align:left;padding:12px 14px;border-top:1px solid var(--border);vertical-align:top}
.data th{font-size:12px;text-transform:uppercase;letter-spacing:.04em;color:var(--muted);font-weight:600;border-top:0;background:var(--surface-2);white-space:nowrap}
.data tbody tr:hover{background:color-mix(in srgb,var(--surface-2) 55%,var(--raised))}
.data td.acts{display:table-cell;vertical-align:top;padding-top:6px;padding-bottom:6px;text-align:right;white-space:nowrap}.data td.acts>*+*{margin-left:6px}.data td.acts form{display:inline-block}
.data .strong{font-weight:600}
.data .ide+.ide{margin-top:6px}
.ref{display:inline-block;max-width:30ch;overflow:hidden;text-overflow:ellipsis;white-space:nowrap;direction:rtl;text-align:left;vertical-align:bottom}
.errtext{display:-webkit-box;-webkit-line-clamp:3;-webkit-box-orient:vertical;overflow:hidden;margin-top:4px;color:var(--problem);font-size:12px;word-break:break-word}
pre.errtext{display:block;-webkit-line-clamp:none;overflow:auto;white-space:pre-wrap;margin:6px 0 0}
.data .nw{white-space:nowrap}.data .first{min-width:190px}
.subhead{display:flex;align-items:baseline;gap:8px;margin:32px 0 10px}.subhead h2{margin:0}

@media (max-width:760px){
.bar{gap:16px;padding:0 16px}.bar nav{gap:16px}
main{padding:24px 16px 48px}
.rows li{grid-template-columns:36px minmax(0,1fr);row-gap:8px}
.rows li .state{grid-column:2}.rows li .acts{grid-column:1/-1;justify-content:flex-start}
.two{grid-template-columns:1fr}
.dialog{border-radius:0;border-left:0;border-right:0}.foot{border-radius:0}
main.narrow{padding:0 0 32px}
}
dialog.modal{border:0;padding:0;background:none;width:min(640px,calc(100vw - 32px));max-height:calc(100vh - 32px);overflow:auto;color:inherit}
dialog.modal::backdrop{background:rgb(0 0 0 / .4)}
dialog.modal .dialog{margin:0}
@media (prefers-reduced-motion:no-preference){dialog.modal[open]{animation:fade .15s ease-out}}
@media (max-width:640px){dialog.modal{width:100vw;max-width:none;height:100%;max-height:none;margin:0}dialog.modal .dialog{min-height:100%}}
</style>`

// Icons are inline SVG: the CSP fetches nothing, not even images.
const (
	iconPlus  = `<svg class="ico" viewBox="0 0 16 16" aria-hidden="true"><path d="M8 3v10M3 8h10" stroke="currentColor" stroke-width="2" stroke-linecap="round" fill="none"/></svg>`
	iconInfo  = `<svg class="ico" viewBox="0 0 20 20" aria-hidden="true"><circle cx="10" cy="10" r="9" fill="currentColor"/><path d="M10 9v5" stroke="#fff" stroke-width="2" stroke-linecap="round"/><circle cx="10" cy="6" r="1.2" fill="#fff"/></svg>`
	iconAlert = `<svg class="ico" viewBox="0 0 20 20" aria-hidden="true"><circle cx="10" cy="10" r="9" fill="currentColor"/><path d="M10 5.5v5.5" stroke="#fff" stroke-width="2" stroke-linecap="round"/><circle cx="10" cy="14.2" r="1.2" fill="#fff"/></svg>`
	iconChev  = `<svg class="chev" viewBox="0 0 10 10" aria-hidden="true"><path d="M2 3.5l3 3 3-3" stroke="currentColor" stroke-width="1.5" fill="none" stroke-linecap="round"/></svg>`
)

const devBanner = `{{if .Dev}}<p class="dev">Development sign-in is on: the password is in the terminal Atelier runs in.</p>{{end}}`

// head starts every page; bar is the signed-in top bar (ui-spec §3 TopBar, UserMenu):
// Sessions, Administration for admins (current on the admin pages, which set Tab),
// and the user menu with Sign out.
const head = `<!doctype html><html lang="en"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">`

const bar = devBanner + `<header class="bar"><a class="brand" href="/">Atelier</a>
<nav aria-label="Main"><a href="/"{{if not .Tab}} aria-current="page"{{end}}>Sessions</a>{{if .Admin}}<a href="/admin/sessions"{{if .Tab}} aria-current="page"{{end}}>Administration</a>{{end}}</nav>
<details class="menu"><summary aria-label="Account: {{.User}}"><span class="who">{{.User}}</span>` + iconChev + `</summary>
<div class="pop"><div class="who"><strong>{{.User}}</strong><span class="meta">Signed in to Atelier</span></div><hr>
<form method="post" action="/signout"><button>Sign out</button></form>
<div class="foot-note">Your sessions keep running.</div></div></details></header>`

func page(name, title, body string) *template.Template {
	return template.Must(template.New(name).Parse(head + `<title>` + title + `</title>` + style + body))
}

var signinPage = page("signin", "Sign in · Atelier", devBanner+`<main class="signin">
<div class="brandline"><h1>Atelier</h1><p>RStudio, VS Code and JupyterLab in your browser</p></div>
<div class="panel"><h2>Sign in</h2>
{{with .Error}}<p class="notice err alert" role="alert">`+iconAlert+`<span>{{.}}</span></p>{{end}}
{{with .OIDCName}}<a class="button primary block" href="/signin/oidc?next={{$.Next}}">Sign in with {{.}}</a>{{end}}
{{if .PasswordOn}}{{if .OIDCName}}<div class="or">Or with your user name and password</div>{{end}}
<form method="post" action="/signin">
<input type="hidden" name="next" value="{{.Next}}">
<label class="field"><span>User name</span><input type="text" name="user" value="{{.User}}" autocomplete="username" autocapitalize="none" spellcheck="false"{{if not .OIDCName}} autofocus{{end}} required></label>
<label class="field"><span>Password</span><input type="password" name="password" autocomplete="current-password" required></label>
<button class="primary block">Sign in</button>
</form>{{end}}</div></main>`)

// homePage is the session dashboard (ui-spec §5.2). Actions per state follow the
// availability table (§5): running, Open, and Rename, Suspend and Quit in the row's
// menu; suspended, Resume, and Rename and Quit; suspending or resuming, nothing but the
// busy label. New session is the only filled button.
var homePage = page("home", "Your sessions · Atelier", bar+`<main data-live>
<div class="head"><h1 tabindex="-1">Your sessions</h1>{{template "count" .Limits}}
<a class="button primary" href="/new" data-dialog>`+iconPlus+`New session</a></div>
{{range .Notices}}<div class="notice warn ended" role="status" id="n-{{.ID}}">`+iconAlert+`<p>An administrator ended <strong>{{.Name}}</strong> at {{.At}}{{if .Message}}: “{{.Message}}”{{else}}.{{end}} Files in your home folder are unchanged.</p>
<form method="post" action="/dismiss" class="dismiss"><input type="hidden" name="id" value="{{.ID}}"><button class="quiet">Dismiss</button></form></div>{{end}}
{{template "capnotice" .Limits}}
{{if not .Rows}}<div class="panel empty"><h2>No sessions yet</h2>
<p>Start {{.IDEList}}. Your files in your home folder are available in every session.</p>
<a class="button primary" href="/new" data-dialog>`+iconPlus+`New session</a></div>{{end}}
{{with .Running}}<h2 class="section">Running · {{len .}}</h2><ul class="rows">{{range .}}{{template "row" .}}{{end}}</ul>{{end}}
{{with .Suspended}}<h2 class="section">Suspended · {{len .}}</h2><ul class="rows">{{range .}}{{template "row" .}}{{end}}</ul>{{end}}
</main>
<div id="live" class="sr" aria-live="polite"></div><script src="/assets/atelier.js" defer></script>
{{define "row"}}<li id="s-{{.ID}}" data-name="{{.Name}}" data-state="{{.Class}}" data-say="{{.StateText}}"><span class="mark" style="--tint:{{.Tint}}" aria-hidden="true">{{.Mark}}</span>
<div class="what"><div class="name">{{.Name}}</div><div class="meta">{{if .Named}}{{.IDE}} · {{end}}{{with .Folder}}<span class="mono">{{.}}</span>{{else}}Home folder{{end}}</div></div>
<div class="state"><div class="st {{.Class}}"><span class="glyph" aria-hidden="true">{{.Icon}}</span> {{.StateText}}</div><div class="meta">{{.Started}}</div>{{with .Idle}}<div class="meta idle">{{.}}</div>{{end}}</div>
<div class="acts">{{if .Busy}}<button disabled>{{.StateText}}</button>
{{else if .Running}}<a class="button outline" href="/open/{{.ID}}" target="atelier-{{.ID}}" rel="noopener">Open</a>
{{else if .Suspended}}<form method="post" action="/resume" target="atelier-{{.ID}}"><input type="hidden" name="id" value="{{.ID}}"><button class="outline">Resume</button></form>{{end}}
{{if not .Busy}}<details class="menu more"><summary aria-label="More actions for {{.Name}}">⋯</summary><div class="pop">
<a href="/rename?id={{.ID}}" data-dialog>Rename</a>{{if .Running}}<a href="/suspend?id={{.ID}}" data-dialog>Suspend</a>{{end}}
{{if .KeepFor}}<form method="post" action="/keep"><input type="hidden" name="id" value="{{.ID}}">{{if .Kept}}<input type="hidden" name="on" value="0"><button>Let it suspend when idle</button>{{else}}<input type="hidden" name="on" value="1"><button title="For a job that waits without using CPU: a remote query, a download, a script polling a queue. Without it, a session nobody uses is suspended in the end, even with a program still running. You can still suspend or quit it.">Keep running for {{.KeepFor}}</button>{{end}}</form>{{end}}<hr><a class="danger" href="/quit?id={{.ID}}" data-dialog>Quit</a></div></details>{{end}}</div></li>{{end}}`+limitsParts)

// limitsParts are the cap counter and notice, on the dashboard and the New Session
// page.
const limitsParts = `{{define "count"}}{{if .Cap}}<span class="count muted">{{.Running}} of {{.Cap}} running</span>{{else if .Running}}<span class="count muted">{{.Running}} running</span>{{end}}{{end}}
{{define "capnotice"}}{{if .AtCap}}<p class="notice warn" role="status">` + iconAlert + `<span>You're at your limit of {{.Cap}} running sessions. Suspend or quit one to start another.</span></p>{{end}}{{end}}`

// newPage is the New Session dialog as a page (ui-spec §5.3): IDE, image (one field
// per IDE, shown for the chosen IDE with CSS :has, no JavaScript), size, name, folder.
var newPage = page("new", "New session · Atelier", bar+`<main class="narrow">
<form method="post" action="/start" class="dialog">
<header><h1>New session</h1><a class="close" href="/" aria-label="Cancel">×</a></header>
<div class="body">
{{template "capnotice" .Limits}}
{{if .Limits.LoadErr}}<p class="notice err" role="alert">`+iconAlert+`<span>We couldn't load your options. Try again in a moment.</span></p>{{end}}
{{if .NoneGranted}}<p class="notice" role="status">`+iconInfo+`<span>No session size is available to you yet. Ask your administrator for access.</span></p>{{end}}
<fieldset><legend>IDE</legend><div class="cards">{{range $i, $d := .IDEs}}
<label><input type="radio" name="ide" id="ide-{{$i}}" value="{{$d.Name}}"{{if eq $i 0}} checked{{end}} required><span class="mark" style="--tint:{{$d.Tint}}" aria-hidden="true">{{$d.Mark}}</span>{{$d.Title}}</label>{{end}}
</div></fieldset>
{{if .Catalogue}}<style>
.imgs{display:none}
{{range $i, $d := .IDEs}}form:has(#ide-{{$i}}:checked) .img-{{$i}}{display:block}
{{if not $d.Images}}form:has(#ide-{{$i}}:checked) button.primary{opacity:.5;pointer-events:none}
{{end}}{{end}}</style>
{{range $i, $d := .IDEs}}<fieldset class="imgs img-{{$i}}"><legend>Image <span class="opt">for {{$d.Title}}</span></legend>
{{with $d.Images}}{{if eq (len .) 1}}{{with index . 0}}<input type="hidden" name="image-{{$d.Name}}" value="{{.Name}}"><p class="fixed"><span class="t">{{.Title}}</span>{{with .Description}}<span class="d">{{.}}</span>{{end}}</p>{{end}}
{{else}}<div class="options">{{range $j, $m := .}}<label><input type="radio" name="image-{{$d.Name}}" value="{{$m.Name}}"{{if eq $j 0}} checked{{end}}><span class="t">{{$m.Title}}</span>{{with $m.Description}}<span class="d">{{.}}</span>{{end}}</label>{{end}}</div>{{end}}
{{else}}<p class="notice" role="status">`+iconInfo+`<span>No image for {{$d.Title}} is available right now. Try another IDE, or ask your administrator.</span></p>{{end}}
</fieldset>{{end}}{{end}}
{{with .Profiles}}<fieldset><legend>Resources</legend>{{if eq (len .) 1}}{{with index . 0}}<input type="hidden" name="profile" value="{{.Name}}"><p class="fixed"><span class="t">{{.Title}}</span><span class="d">{{.Spec}}</span></p>{{end}}
{{else}}<div class="options">{{range $i, $p := .}}<label><input type="radio" name="profile" value="{{$p.Name}}"{{if eq $i 0}} checked{{end}}><span class="t">{{$p.Title}}</span><span class="d">{{$p.Spec}}</span></label>{{end}}</div>{{end}}
{{if $.Limits.Grant.More}}<p class="help">Need more? Ask your administrator about access to larger sizes.</p>{{end}}</fieldset>{{end}}
<div class="two">
<label class="field"><span>Name <span class="opt">· optional</span></span><input type="text" name="name" maxlength="{{.MaxName}}" placeholder="For example: Thesis chapter 3"></label>
<div class="field"><label for="folder" class="lbl">Folder <span class="opt">· optional</span></label><div class="affix"><span aria-hidden="true">~/</span><input type="text" id="folder" name="folder" maxlength="1024" placeholder="projects/thesis" aria-describedby="folder-help" autocapitalize="none" spellcheck="false"></div>
<p class="help" id="folder-help">The IDE opens here. Your whole home folder is available in the session.</p></div>
</div></div>
<div class="foot">{{template "count" .Limits}}<a class="button" href="/">Cancel</a><button class="primary"{{if .Off}} disabled{{end}}>Start session</button></div>
</form></main>`+limitsParts)

// renamePage changes a session's name; an empty name goes back to the IDE's title.
var renamePage = page("rename", "{{.Title}} · Atelier", bar+`<main class="narrow">
{{with .Session}}<form method="post" action="/rename" class="dialog"><input type="hidden" name="id" value="{{.ID}}">
<header><h1>{{$.Title}}</h1><a class="close" href="/" aria-label="Cancel">×</a></header>
<div class="body"><label class="field"><span>Name</span><input type="text" name="name" value="{{.Name}}" maxlength="80" autofocus></label>
<p class="help">Leave it empty to show the IDE's name ({{$.IDE}}).</p></div>
<div class="foot"><a class="button" href="/">Cancel</a><button class="primary">Save</button></div></form>{{end}}
</main>`)

// confirmPage asks before a suspend or quit (ui-spec §5.4), naming what happens to the
// user's work. The safe choice comes first and has focus for a quit.
var confirmPage = page("confirm", "{{.Title}} · Atelier", bar+`<main class="narrow">
{{with .Session}}<form method="post" action="/{{$.Action}}" class="dialog confirm"><input type="hidden" name="id" value="{{.ID}}">
<div class="body"><h1>{{$.Title}}</h1>
{{if eq $.Action "suspend"}}<p class="muted">Suspending frees this session's memory. You can resume it later; resuming takes about as long as starting a session.</p>
<ul class="points"><li class="keep">Files saved in your home folder are kept.</li>
<li class="lose"><strong>Running code stops.</strong> Anything still computing is lost.</li>
<li>{{if $.Keeps}}{{$.Keeps}}{{else}}Save your files first. Variables in memory and running kernels are not kept.{{end}}</li></ul>
{{else}}<p class="muted">The session ends and can't be resumed.</p>
<ul class="points"><li class="keep">Files saved in your home folder are kept, including installed R and Python packages.</li>
<li class="lose"><strong>Not kept:</strong> unsaved changes in editors, variables in memory, running code, and this session's open tabs and history.</li>
<li>Save your work in {{$.IDE}} before you quit. Atelier can't tell whether anything is unsaved.</li></ul>{{end}}</div>
<div class="foot"><a class="button" href="/"{{if eq $.Action "quit"}} autofocus{{end}}>Cancel</a>
<button class="primary{{if eq $.Action "quit"}} danger{{end}}">{{$.Confirm}}</button></div></form>{{end}}
</main>`)

var suspendedPage = page("suspended", "Suspended · Atelier", devBanner+`<main class="narrow">
<form method="post" action="/resume" class="dialog confirm"><input type="hidden" name="id" value="{{.ID}}">{{if .To}}<input type="hidden" name="to" value="{{.To}}">{{end}}
<div class="body"><h1>{{.IDE}} is suspended</h1>
<p class="muted">Its files are safe. Resuming takes about as long as starting a session.</p></div>
<div class="foot"><a class="button" href="/">Back to Atelier</a><button class="primary" autofocus>Resume</button></div></form></main>`)

// adminTabs are the admin pages' own navigation.
const adminTabs = `<nav class="tabs" aria-label="Administration"><a href="/admin/sessions"{{if eq .Tab "sessions"}} aria-current="page"{{end}}>Sessions</a><a href="/admin/images"{{if eq .Tab "images"}} aria-current="page"{{end}}>Images</a><a href="/admin/access"{{if eq .Tab "access"}} aria-current="page"{{end}}>Access</a></nav>`

// adminSessionsPage is the session overview (ui-spec §6.1), without live CPU and
// memory figures yet: the limits each session got, and the memory they reserve.
var adminSessionsPage = page("admin-sessions", "Sessions · Administration · Atelier", bar+`<main class="wide" data-live>
`+adminTabs+`
<div class="head"><h1 tabindex="-1">Sessions</h1></div>
<p class="sub">{{.Summary}}</p>
{{if not .Rows}}<div class="panel empty"><h2>No sessions</h2><p>No sessions are running or suspended.</p></div>{{else}}
<div class="table"><table class="data"><thead><tr><th scope="col">Owner</th><th scope="col">Session</th><th scope="col">IDE</th><th scope="col">State</th><th scope="col">Profile</th><th scope="col">Limits</th><th scope="col">Age</th><th scope="col"><span class="sr">Actions</span></th></tr></thead><tbody>
{{range .Rows}}<tr id="a-{{.ID}}" data-name="{{.Name}} ({{.Owner}})" data-state="{{.Class}}" data-say="{{.StateText}}"><td>{{.Owner}}</td><td><a class="strong rowlink" href="/admin/sessions/{{.ID}}">{{.Name}}</a>{{with .Folder}}<div class="meta mono">{{.}}</div>{{end}}</td>
<td><span class="ide"><span class="mark sm" style="--tint:{{.Tint}}" aria-hidden="true">{{.Mark}}</span>{{.IDE}}</span></td>
<td><span class="st {{.Class}}">{{.StateText}}</span></td><td>{{.Profile}}</td><td>{{.Limits}}</td><td>{{.Age}}</td>
<td class="acts">{{if .Running}}<a class="button quiet" href="/admin/suspend?id={{.ID}}">Suspend</a>{{end}}{{if or .Running .Suspended}}<a class="button quiet danger" href="/admin/terminate?id={{.ID}}">Terminate</a>{{end}}</td></tr>
{{end}}</tbody></table></div>{{end}}
</main>
<div id="live" class="sr" aria-live="polite"></div><script src="/assets/atelier.js" defer></script>`)

// adminSessionPage is one session's details (ui-spec §6.2): overview, timeline, and
// the actions open to it now. No control opens the IDE or links to its URL.
var adminSessionPage = page("admin-session", "Session · Administration · Atelier", bar+`<main class="wide">
`+adminTabs+`
{{with .S}}<nav class="crumbs" aria-label="Breadcrumb"><a href="/admin/sessions">Sessions</a><span aria-hidden="true">/</span><span>{{.Name}}</span></nav>
<div class="head"><div class="title"><span class="mark" style="--tint:{{.Tint}}" aria-hidden="true">{{.Mark}}</span><div><h1>{{.Name}}</h1>
<div class="meta">{{.Owner}} <span class="mono">(account ID {{.UID}})</span></div></div></div>
<span class="st {{.Class}}">{{.StateText}}</span>
<div class="acts">{{if .Running}}<a class="button" href="/admin/suspend?id={{.ID}}">Suspend</a>{{end}}{{if or .Running .Suspended}}<a class="button{{if .Suspended}} primary{{end}} danger" href="/admin/terminate?id={{.ID}}">Terminate</a>{{end}}</div></div>
<div class="cols"><section class="panel" aria-labelledby="ov-h"><h2 id="ov-h">Overview</h2><dl class="kv">
<dt>IDE</dt><dd><span class="ide"><span class="mark sm" style="--tint:{{.Tint}}" aria-hidden="true">{{.Mark}}</span>{{.IDE}}</span></dd>
<dt>Image</dt><dd>{{with .ImageTitle}}<div>{{.}}</div>{{end}}<code class="ref" title="{{.Reference}}"><bdi>{{.Reference}}</bdi></code>{{with .ImageIDShort}}<div class="meta mono" title="{{$.S.ImageID}}">{{.}}</div>{{end}}</dd>
<dt>Profile</dt><dd>{{.Profile}} <span class="muted">· {{.Limits}}</span>{{with .ProfileNote}}<div class="note warn" id="profile-note">`+iconAlert+`<span>{{.}}</span></div>{{end}}</dd>
<dt>Folder</dt><dd>{{if .Folder}}<span class="mono">{{.Folder}}</span>{{else}}Home folder{{end}}</dd>
<dt>Started</dt><dd>{{.Created}} <span class="muted">· {{.Age}} ago</span></dd>
{{if .Running}}<dt>Using</dt><dd id="usage">{{if .MemoryUse}}{{with .CPUUse}}CPU {{.}} <span class="muted">· {{$.S.CPUSpan}}</span><br>{{end}}Memory {{.MemoryUse}}{{else}}<span class="muted">Not measured yet: read once a minute</span>{{end}}</dd>{{end}}
{{if .Running}}<dt>Idle</dt><dd id="idle">{{with .IdleRule}}{{.}}{{with $.S.IdleAt}} <span class="muted">· at {{.}} if nobody uses it before then</span>{{end}}{{else}}Not suspended for being idle{{end}}</dd>{{end}}
<dt>Session ID</dt><dd><code title="{{.ID}}">{{.ShortID}}</code></dd></dl>
<details class="tech"><summary>Technical details</summary><dl class="kv"><dt>Session ID</dt><dd><code>{{.ID}}</code></dd><dt>Container</dt><dd><code>{{.ContainerID}}</code></dd>{{with .ImageID}}<dt>Image ID</dt><dd><code>{{.}}</code></dd>{{end}}{{if $.Output}}<dt>Output</dt><dd id="output-link"><a href="/admin/sessions/{{.ID}}/output">Last {{$.OutputLines}} lines</a> <span class="muted">· it can hold what {{.Owner}} printed; each view is recorded</span></dd>{{end}}</dl></details></section>
<section class="panel" aria-labelledby="tl-h"><h2 id="tl-h">Timeline</h2>
{{if .TimelineErr}}<p class="notice warn">`+iconAlert+`<span>The timeline couldn't be loaded. Try again in a moment.</span></p>
{{else if not .Timeline}}<p class="muted">No events recorded for this session.</p>
{{else}}<ol class="timeline">{{range .Timeline}}<li{{if .Problem}} class="problem"{{end}}><span class="when">{{.When}}</span><span class="what">{{.Text}}{{with .Detail}}<span class="meta" title="{{.}}">{{.}}</span>{{end}}</span></li>{{end}}</ol>{{end}}
</section></div>{{end}}
</main>`)

// adminImagesPage is the image catalogue (ui-spec §6.3): read-only, configuration
// owned, with Retry pull on a failed or missing image (D5). While an image pulls, the
// page reloads itself every 5 s (no JavaScript).
var adminImagesPage = page("admin-images", "Images · Administration · Atelier", `{{if .Refresh}}<meta http-equiv="refresh" content="5">{{end}}`+bar+`<main class="wide">
`+adminTabs+`
<div class="head"><div class="title"><h1>Images</h1><span class="badge config" title="Managed in atelier.yaml">Config</span></div></div>
{{with .Source}}<p class="meta source">{{.}}</p>{{end}}
<p class="notice info">`+iconInfo+`<span>Images are managed in atelier.yaml. To add, change or retire one, edit the file, check it with <code>atelier -config-check</code>, and restart Atelier. New images are pulled automatically.{{if .BuiltIn}} The file lists no images, so Atelier uses its built-in image for each IDE.{{end}}</span></p>
{{if not .Rows}}<div class="panel empty"><h2>No images</h2><p>No images are configured. Add one to atelier.yaml to let users start sessions.</p></div>{{else}}
<div class="table"><table class="data"><thead><tr><th scope="col">Image</th><th scope="col">Reference</th><th scope="col">IDEs</th><th scope="col">Readiness</th><th scope="col">Pulled</th><th scope="col">In use</th><th scope="col"><span class="sr">Actions</span></th></tr></thead><tbody>
{{range .Rows}}<tr id="img-{{.Name}}"><td class="first"><a class="strong" href="/admin/images/{{.Name}}">{{.Title}}</a>{{with .Description}}<div class="meta">{{.}}</div>{{end}}</td>
<td><code class="ref" title="{{.Reference}}"><bdi>{{.Reference}}</bdi></code></td>
<td>{{range .IDEs}}<div class="ide"><span class="mark sm" style="--tint:{{.Tint}}" aria-hidden="true">{{.Mark}}</span>{{.Title}}</div>{{end}}</td>
<td><span class="st {{.Class}}">{{.State}}</span>{{with .Error}}<code class="errtext" title="{{.}}">{{.}}</code>{{end}}{{with .Detail}}<div class="meta">{{.}}</div>{{end}}</td>
<td class="nw">{{.Pulled}}{{with .Digest}}<div class="meta mono">{{.}}</div>{{end}}{{with .Size}}<div class="meta">{{.}} on disk</div>{{end}}</td><td class="nw">{{.InUse}}</td>
<td class="acts">{{if .Retry}}<form method="post" action="/admin/images/retry"><input type="hidden" name="name" value="{{.Name}}"><button>Retry pull</button></form>{{end}}</td></tr>
{{end}}</tbody></table></div>{{end}}
{{with .Retired}}<div class="subhead"><h2>Retired, still in use</h2><span class="meta">removed from atelier.yaml; listed until no session uses it</span></div>
<div class="table"><table class="data"><thead><tr><th scope="col">Reference</th><th scope="col">Readiness</th><th scope="col">In use</th></tr></thead><tbody>
{{range .}}<tr><td><code class="ref" title="{{.Reference}}"><bdi>{{.Reference}}</bdi></code></td><td><span class="st suspended">⌀ Retired</span><div class="meta">Not offered for new sessions</div></td><td>{{.InUse}}</td></tr>{{end}}</tbody></table></div>{{end}}
</main>`)

// adminImagePage is one image's details (ui-spec §6.3): its configuration entry and
// state in full, size and build date, the sessions using it and its pull history.
// Read-only but for Retry pull; reloads every 5 s while the image pulls.
var adminImagePage = page("admin-image", "Image · Administration · Atelier", `{{if .Refresh}}<meta http-equiv="refresh" content="5">{{end}}`+bar+`<main class="wide">
`+adminTabs+`
{{with .I}}<nav class="crumbs" aria-label="Breadcrumb"><a href="/admin/images">Images</a><span aria-hidden="true">/</span><span>{{.Title}}</span></nav>
<div class="head"><div class="title"><div><h1>{{.Title}}</h1>{{with .Description}}<div class="meta">{{.}}</div>{{end}}</div><span class="badge config" title="Managed in atelier.yaml">Config</span></div>
<span class="st {{.Class}}">{{.State}}</span>
<div class="acts">{{if .Retry}}<form method="post" action="/admin/images/retry"><input type="hidden" name="name" value="{{.Name}}"><input type="hidden" name="back" value="details"><button class="primary">Retry pull</button></form>{{end}}</div></div>
{{if or .Error .Detail}}<div class="notice {{if .Error}}warn{{else}}info{{end}}">`+iconAlert+`<span>{{.Detail}}{{with .Error}}<pre class="errtext">{{.}}</pre>{{end}}</span></div>{{end}}
<div class="cols"><section class="panel" aria-labelledby="ov-h"><h2 id="ov-h">Overview</h2><dl class="kv">
<dt>Name</dt><dd><code>{{.Name}}</code> <span class="muted">· in atelier.yaml</span></dd>
<dt>Reference</dt><dd><code class="ref"><bdi>{{.Reference}}</bdi></code></dd>
<dt>IDEs</dt><dd>{{range .IDEs}}<div class="ide"><span class="mark sm" style="--tint:{{.Tint}}" aria-hidden="true">{{.Mark}}</span>{{.Title}}</div>{{end}}</dd>
<dt>Size</dt><dd id="size">{{if .Size}}{{.Size}} <span class="muted">· on disk, unpacked; layers shared with other images are counted in each</span>{{else}}<span class="muted">Known once the image is on the server</span>{{end}}</dd>
<dt>Built</dt><dd id="built">{{if .Built}}{{.Built}}{{else}}<span class="muted">—</span>{{end}}</dd>
<dt>Pulled</dt><dd>{{.Pulled}}</dd>
{{with .DigestFull}}<dt>Digest</dt><dd><code class="ref">{{.}}</code></dd>{{end}}
<dt>In use</dt><dd>{{.InUse}}</dd></dl></section>{{end}}
<section class="panel" aria-labelledby="tl-h"><h2 id="tl-h">Pull history</h2>
{{if .HistoryErr}}<p class="notice warn">`+iconAlert+`<span>The history couldn't be loaded. Try again in a moment.</span></p>
{{else if not .History}}<p class="muted">No pulls recorded for this image.</p>
{{else}}<ol class="timeline">{{range .History}}<li{{if .Problem}} class="problem"{{end}}><span class="when">{{.When}}</span><span class="what">{{.Text}}{{with .Detail}}<span class="meta" title="{{.}}">{{.}}</span>{{end}}</span></li>{{end}}</ol>{{end}}
</section></div>
<div class="subhead"><h2>Sessions using it</h2></div>
{{if not .Sessions}}<p class="muted">No session uses this image.</p>{{else}}
<div class="table"><table class="data"><thead><tr><th scope="col">Session</th><th scope="col">Owner</th><th scope="col">State</th><th scope="col">Size</th><th scope="col">Age</th></tr></thead><tbody>
{{range .Sessions}}<tr><td class="first"><span class="ide"><span class="mark sm" style="--tint:{{.Tint}}" aria-hidden="true">{{.Mark}}</span><a href="/admin/sessions/{{.ID}}">{{.Name}}</a></span></td><td>{{.Owner}}</td><td><span class="st {{.Class}}">{{.StateText}}</span></td><td>{{.Profile}} <span class="muted">· {{.Limits}}</span></td><td class="nw">{{.Age}}</td></tr>
{{end}}</tbody></table></div>{{end}}
</main>`)

// adminAccessPage is profiles and access (ui-spec §6.4): everything read-only from
// atelier.yaml, and a lookup of what one user may use. No editing controls.
var adminAccessPage = page("admin-access", "Access · Administration · Atelier", bar+`<main class="wide">
`+adminTabs+`
<div class="head"><div class="title"><h1>Profiles and access</h1><span class="badge config" title="Managed in atelier.yaml">Config</span></div></div>
{{with .Source}}<p class="meta source">{{.}}</p>{{end}}
<p class="notice info">`+iconInfo+`<span>These settings are managed in atelier.yaml. To change a profile, grant or limit, edit the file, check it with <code>atelier -config-check</code>, and restart Atelier. Running sessions keep the limits they started with.</span></p>
<section class="panel lookup" aria-labelledby="check-h"><h2 id="check-h">Check a user</h2>
<form method="get" action="/admin/access"><label>User name<input type="text" name="user" value="{{with .Check}}{{.Query}}{{end}}" autocomplete="off" spellcheck="false" required></label><button>Check</button></form>
{{with .Check}}<div class="result" id="check">{{if .Problem}}<p class="notice warn">`+iconAlert+`<span>{{.Problem}}</span></p>{{else}}
<dl class="kv"><dt>Account</dt><dd><span class="strong">{{.Name}}</span>{{if .Admin}} <span class="badge config">Administrator</span>{{end}}</dd>
<dt>Groups</dt><dd>{{range .Groups}}<span class="chip{{if .Relevant}} on{{end}}"{{if .Relevant}} title="Named in atelier.yaml"{{end}}>{{.Name}}</span>{{end}}</dd>
<dt>Profiles</dt><dd>{{if not .Limited}}Any size: no profiles are configured{{else if not .Profiles}}None: this user can't start sessions{{else}}{{range $i, $p := .Profiles}}{{if $i}}, {{end}}{{$p.Title}} <span class="muted">({{$p.Spec}})</span>{{end}}{{end}}</dd>
<dt>Session cap</dt><dd>{{.Cap}} <span class="muted">from {{.CapFrom}}</span></dd>
<dt>Now</dt><dd>{{.Running}} running · {{.Suspended}} suspended</dd></dl>{{end}}</div>{{end}}
</section>
<div class="subhead"><h2>Profiles</h2><span class="meta">offered smallest first</span></div>
{{if not .Profiles}}<p class="notice warn">`+iconAlert+`<span>No profiles are configured, so sessions run without CPU or memory limits.</span></p>{{else}}
<div class="table"><table class="data"><thead><tr><th scope="col">Profile</th><th scope="col">CPUs</th><th scope="col">Memory</th><th scope="col">Granted to</th><th scope="col">Running now</th></tr></thead><tbody>
{{range .Profiles}}<tr id="profile-{{.Name}}"><td class="first"><span class="strong">{{.Title}}</span><div class="meta mono">{{.Name}}</div></td><td class="nw">{{.CPUs}}</td><td class="nw">{{.Memory}}</td>
<td>{{if .Everyone}}<span class="chip">Everyone</span>{{end}}{{range .Groups}}<span class="chip">{{.}}</span>{{end}}</td><td class="nw">{{.Running}}</td></tr>
{{end}}</tbody></table></div>{{end}}
{{with .Groups}}<div class="subhead"><h2>Group grants</h2></div>
<div class="table"><table class="data"><thead><tr><th scope="col">Group</th><th scope="col">Profiles</th><th scope="col">Session cap</th></tr></thead><tbody>
{{range .}}<tr><td class="first">{{if .Everyone}}<span class="strong">Everyone</span><div class="meta">every user who can sign in</div>{{else}}<span class="strong mono">{{.Group}}</span>{{end}}</td>
<td>{{range $i, $p := .Profiles}}{{if $i}}, {{end}}{{$p}}{{else}}<span class="muted">—</span>{{end}}</td><td class="nw">{{.Cap}}</td></tr>
{{end}}</tbody></table></div>{{end}}
<div class="cols"><section class="panel" aria-labelledby="limits-h"><h2 id="limits-h">Session limits</h2><dl class="kv">
<dt>Default cap</dt><dd id="default-cap">{{.DefaultCap}} per person</dd>
{{with .GroupCaps}}<dt>Group caps</dt><dd>{{range .}}<div><span class="mono">{{.Group}}</span>: {{.Sessions}}</div>{{end}}<div class="meta">Someone in several groups gets the highest.</div></dd>{{end}}
<dt>Suspended sessions</dt><dd>Don't count toward the cap</dd>
<dt>Idle sessions</dt><dd id="idle">{{with .IdleOn}}{{$.IdleRule}}: {{range $i, $t := .}}{{if $i}}, {{end}}{{$t}}{{end}}{{with $.IdleOff}}<div class="meta">Never suspended for being idle: {{range $i, $t := .}}{{if $i}}, {{end}}{{$t}}{{end}}</div>{{end}}{{else}}Never suspended for being idle{{end}}
<div class="meta">Idle means nobody using it and almost no CPU, so a long job keeps running.</div></dd>
<dt>History</dt><dd id="retention">Keep ended sessions and events for {{.Retention}}</dd></dl></section>
<section class="panel" aria-labelledby="admins-h"><h2 id="admins-h">Administrators</h2>
<p class="muted" style="margin:0 0 10px">Members of these groups can use these pages.</p>
{{range .Admins}}<span class="chip on mono">{{.}}</span>{{end}}</section></div>
</main>`)

// adminConfirmPage asks before an admin suspend or terminate (ui-spec §6.2). It names
// the owner, and offers no way into the session.
var adminConfirmPage = page("admin-confirm", "Administration · Atelier", bar+`<main class="narrow">
<form method="post" action="/admin/{{.Action}}" class="dialog confirm"><input type="hidden" name="id" value="{{.ID}}">
<div class="body">{{if eq .Action "suspend"}}<h1>Suspend “{{.Name}}” ({{.Owner}})?</h1>
<p class="muted">Running code in it stops. {{.Owner}} can resume it, and will see it was suspended by an administrator.</p>
{{else}}<h1>Terminate “{{.Name}}” ({{.Owner}})?</h1>
<p class="muted">The session ends and can't be resumed. Files in {{.Owner}}'s home folder are kept; unsaved changes, variables in memory and running code are lost.</p>
<label class="field"><span>Message to {{.Owner}} <span class="opt">(optional)</span></span><input type="text" name="message" maxlength="{{.MaxMessage}}" placeholder="Host maintenance tonight, please save your work."><span class="meta">Shown on {{.Owner}}'s home page for a day.</span></label>{{end}}</div>
<div class="foot"><a class="button" href="/admin/sessions" autofocus>Cancel</a>
<button class="primary{{if eq .Action "terminate"}} danger{{end}}">{{if eq .Action "suspend"}}Suspend session{{else}}Terminate session{{end}}</button></div></form>
</main>`)

// adminOutputPage shows a session's last lines of output (admin.showSessionOutput),
// as plain text: html/template escapes it, and CleanOutput has removed escape codes.
var adminOutputPage = page("admin-output", "Output · Administration · Atelier", bar+`<main class="wide">
<nav class="crumbs" aria-label="Breadcrumb"><a href="/admin/sessions">Sessions</a><span aria-hidden="true">/</span><a href="/admin/sessions/{{.ID}}">{{.Name}} ({{.Owner}})</a><span aria-hidden="true">/</span><span>Output</span></nav>
<div class="head"><h1>Last {{.Lines}} lines of output</h1></div>
<p class="notice" role="note">`+iconInfo+`<span>This is the IDE's log for {{.Owner}}'s session. It can hold whatever they printed; this view is recorded with your name.</span></p>
{{if .Text}}<pre class="output" id="output">{{range .Text}}{{.}}
{{end}}</pre>{{else}}<p class="muted" id="output">Nothing yet.</p>{{end}}
</main>`)

var errorPage = page("error", "Atelier", `<main class="narrow">
<div class="dialog confirm"><div class="body"><p class="notice err" role="alert">`+iconAlert+`<span>{{.Message}}</span></p></div>
<div class="foot"><a class="button primary" href="{{.Back}}">Back to Atelier</a></div></div></main>`)
