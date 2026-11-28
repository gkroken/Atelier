package web

import (
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/config"
	"github.com/gkroken/Atelier/internal/launcher"
)

// exampleSettings is the access page's view of deploy/config/atelier.example.yaml.
func exampleSettings(t *testing.T) Settings {
	t.Helper()
	data, err := os.ReadFile("../../deploy/config/atelier.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(data, func(string) (string, bool) { return "s3cret", true })
	if err != nil {
		t.Fatal(err)
	}
	return Settings{
		Source: "/etc/atelier/atelier.yaml", Loaded: time.Now(), Limits: c.Limits, Admin: c.Admin,
		RetentionDays: c.Database.RetentionDays,
		GroupName: func(gid int) (string, error) {
			return map[int]string{1001: "alice", 1002: "staff", 7001: "research-hpc"}[gid], nil
		},
	}
}

// Every value on the access page is the loaded configuration's (ui-spec §6.4,
// acceptance 1), rendered from the example config.
func TestAccessPageShowsTheLoadedConfig(t *testing.T) {
	e, admin, _, _ := adminEnv(t)
	s := exampleSettings(t)
	e.front.o.Settings = s
	page := admin.do("GET", mainOrigin+"/admin/access", nil, nil).Body.String()
	want := []string{
		`aria-current="page">Access</a>`, "From /etc/atelier/atelier.yaml · loaded ", "badge config",
		"Running sessions keep the limits they started with.",
		`<td class="nw">2 CPUs</td><td class="nw">8 GB</td>`, `<td class="nw">4 CPUs</td><td class="nw">16 GB</td>`,
		`<td class="nw">8 CPUs</td><td class="nw">64 GB</td>`,
		`<span class="strong mono">research-hpc</span>`, "8 running sessions",
		"<td>Small, Medium</td><td class=\"nw\">4 running sessions</td>",
		`<dd id="default-cap">4 running sessions per person</dd>`,
		`<span class="mono">research-hpc</span>: 8`,
		`Keep ended sessions and events for 400 days`, `<span class="chip on mono">atelier-admins</span>`,
	}
	if len(s.Limits.Profiles) != 3 || s.Limits.Sessions != 4 || s.RetentionDays != 400 {
		t.Fatalf("the example config changed; update this test: %+v", s.Limits)
	}
	for _, p := range s.Limits.Profiles {
		want = append(want, `<tr id="profile-`+p.Name+`"><td class="first"><span class="strong">`+p.Title+`</span>`)
	}
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("the page lacks %q", w)
		}
	}
	// Large is granted to research-hpc only; Small and Medium to everyone.
	if large := page[strings.Index(page, `id="profile-large"`):]; !strings.Contains(large[:strings.Index(large, "</tr>")], `<span class="chip">research-hpc</span>`) ||
		strings.Contains(large[:strings.Index(large, "</tr>")], "Everyone") {
		t.Errorf("large's grant: %s", large[:strings.Index(large, "</tr>")])
	}
	// Acceptance 2: no editing controls. The only form fields are the lookup's user
	// name and the bar's sign-out form; the only POST is sign-out.
	main := page[strings.Index(page, "<main"):]
	for _, m := range regexp.MustCompile(`name="([^"]+)"`).FindAllStringSubmatch(main, -1) {
		if m[1] != "user" {
			t.Errorf("an editing control on the access page: name=%q", m[1])
		}
	}
	if strings.Contains(main, `method="post"`) || strings.Contains(main, "<select") || strings.Contains(main, "<textarea") {
		t.Errorf("the access page can change something")
	}
	// The images page has the source line too.
	if img := admin.do("GET", mainOrigin+"/admin/images", nil, nil).Body.String(); !strings.Contains(img, "From /etc/atelier/atelier.yaml") {
		t.Errorf("no source line on the images page")
	}
}

// The lookup shows what the launcher enforces for the user: the same Grant as at every
// start (acceptance 3), for the canonical account; and their sessions now.
func TestAccessLookupIsTheEnforcedGrant(t *testing.T) {
	e, admin, _, _ := adminEnv(t)
	e.front.o.Settings = exampleSettings(t)
	e.front.o.Accounts = func(name string) (account.Account, error) {
		a, err := accounts(name)
		if a.Name == "bob" {
			a.Groups = []int{7001, 7002} // research-hpc is in atelier.yaml; 7002 has no name
		}
		return a, err
	}
	e.policy.grants["bob"] = launcher.Grant{Limited: true, Cap: 8, CapGroup: "research-hpc", More: true,
		Profiles: []launcher.Profile{{Name: "small", Title: "Small", CPUs: 2, Memory: 8 << 30}, {Name: "large", Title: "Large", CPUs: 8, Memory: 64 << 30}}}
	page := admin.do("GET", mainOrigin+"/admin/access?user=BOB%40corp", nil, nil).Body.String()
	enforced, err := e.l.Grant(context.Background(), "bob")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{`<span class="strong">bob</span>`, "1 running · 0 suspended", "from group " + enforced.CapGroup,
		capText(enforced.Cap) + " <span", `<span class="chip">staff</span>`,
		`<span class="chip on" title="Named in atelier.yaml">research-hpc</span>`, `<span class="chip">7002</span>`}
	for _, p := range enforced.Profiles {
		want = append(want, p.Title+` <span class="muted">(`+sizeText(p)+`)</span>`)
	}
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("bob's lookup lacks %q", w)
		}
	}
	if strings.Contains(page, `>Administrator</span>`) {
		t.Errorf("bob shown as an administrator")
	}
	// The admin is marked as one; nothing granted says so; the default cap says so.
	e.policy.grants["alice"] = launcher.Grant{Limited: true, Cap: 4}
	page = admin.do("GET", mainOrigin+"/admin/access?user=alice", nil, nil).Body.String()
	for _, w := range []string{`<span class="badge config">Administrator</span>`, "None: this user can't start sessions", "4 running sessions <span class=\"muted\">from the default"} {
		if !strings.Contains(page, w) {
			t.Errorf("alice's lookup lacks %q", w)
		}
	}
	for q, w := range map[string]string{
		"nobody":   "No account named nobody on this server.",
		"refused":  "the account is refused",
		"nss-down": "look up nss-down right now",
	} {
		if page := admin.do("GET", mainOrigin+"/admin/access?user="+q, nil, nil).Body.String(); !strings.Contains(page, w) || strings.Contains(page, "Session cap</dt>") {
			t.Errorf("%s: want %q", q, w)
		}
	}
	e.policy.err = errors.New("sssd down")
	if page := admin.do("GET", mainOrigin+"/admin/access?user=bob", nil, nil).Body.String(); !strings.Contains(page, "work out what bob may use") {
		t.Errorf("a failing grant: no notice")
	}
}
