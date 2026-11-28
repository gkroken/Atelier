package limits

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os/user"
	"slices"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/config"
	"github.com/gkroken/Atelier/internal/launcher"
)

// Groups on the test "host": research-hpc 500, staff 100 (alice's primary), gpu 600.
var groupIDs = map[string]int{"research-hpc": 500, "staff": 100, "gpu": 600}

var accounts = map[string]account.Account{
	"alice": {Account: launcher.Account{Name: "alice", GID: 100}, Groups: []int{500}},
	"bob":   {Account: launcher.Account{Name: "bob", GID: 200}},
	"carol": {Account: launcher.Account{Name: "carol", GID: 200}, Groups: []int{500, 600}},
}

func policy(t *testing.T, cfg config.Limits) *Policy {
	t.Helper()
	return policyWith(t, cfg, config.Admin{})
}

func policyWith(t *testing.T, cfg config.Limits, admin config.Admin) *Policy {
	t.Helper()
	p, err := New(cfg, admin, func(name string) (account.Account, error) {
		if a, ok := accounts[name]; ok {
			return a, nil
		}
		return account.Account{}, account.ErrNoAccount
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	p.group = func(name string) (int, error) {
		if id, ok := groupIDs[name]; ok {
			return id, nil
		}
		if name == "flaky" {
			return 0, errors.New("sss_nss: connection refused")
		}
		return 0, user.UnknownGroupError(name)
	}
	return p
}

var cfg = config.Limits{
	Sessions:      4,
	GroupSessions: []config.GroupSessions{{Group: "research-hpc", Sessions: 8}, {Group: "gpu", Sessions: 6}},
	Profiles: []config.Profile{
		{Name: "large", Title: "Large", CPUs: 8, Memory: "64GiB", Groups: []string{"research-hpc"}},
		{Name: "small", Title: "Small", CPUs: 2, Memory: "8GiB", Everyone: true},
		{Name: "staff", Title: "Staff", CPUs: 4, Memory: "8GiB", Groups: []string{"staff"}},
		{Name: "ghost", Title: "Ghost", CPUs: 1, Memory: "1GiB", Groups: []string{"no-such-group"}},
	},
}

func names(g launcher.Grant) string {
	var n []string
	for _, p := range g.Profiles {
		n = append(n, p.Name)
	}
	return strings.Join(n, ",")
}

func TestGrant(t *testing.T) {
	p := policy(t, cfg)
	for _, tc := range []struct {
		user, profiles, capGroup string
		cap                      int
	}{
		// alice: everyone's, her primary group's, and research-hpc's; smallest first
		// (8GiB/2, 8GiB/4, 64GiB); research-hpc's cap.
		{"alice", "small,staff,large", "research-hpc", 8},
		// bob: only everyone's, and the default cap. The deny case for groups.
		{"bob", "small", "", 4},
		// carol: in two cap groups, gets the highest.
		{"carol", "small,large", "research-hpc", 8},
	} {
		g, err := p.Grant(context.Background(), tc.user)
		if err != nil {
			t.Fatal(err)
		}
		// ghost is granted to nobody, so everyone has More.
		if !g.Limited || names(g) != tc.profiles || g.Cap != tc.cap || g.CapGroup != tc.capGroup || !g.More {
			t.Errorf("%s: limited %v, profiles %s, cap %d from %q; want %s, %d from %q", tc.user, g.Limited, names(g), g.Cap, g.CapGroup, tc.profiles, tc.cap, tc.capGroup)
		}
	}
	g, _ := p.Grant(context.Background(), "alice")
	if l := g.Profiles[2]; l.CPUs != 8 || l.Memory != 64<<30 || l.Title != "Large" {
		t.Errorf("large converted as %+v", l)
	}
}

// A profile granted only to a group the OS doesn't know is granted to nobody.
func TestUnknownGroupGrantsNothing(t *testing.T) {
	p := policy(t, cfg)
	for user := range accounts {
		g, _ := p.Grant(context.Background(), user)
		if strings.Contains(names(g), "ghost") {
			t.Errorf("%s granted ghost", user)
		}
	}
}

// No profiles configured: not limited, no profiles, the cap still applies.
func TestNoProfiles(t *testing.T) {
	g, err := policy(t, config.Limits{Sessions: 3}).Grant(context.Background(), "bob")
	if err != nil || g.Limited || len(g.Profiles) != 0 || g.Cap != 3 {
		t.Errorf("%+v %v", g, err)
	}
}

// Limited, but nothing granted to this user: the launcher must refuse every start.
func TestLimitedWithNothingGranted(t *testing.T) {
	c := config.Limits{Sessions: 4, Profiles: []config.Profile{{Name: "hpc", Title: "HPC", CPUs: 8, Memory: "64GiB", Groups: []string{"research-hpc"}}}}
	g, err := policy(t, c).Grant(context.Background(), "bob")
	if err != nil || !g.Limited || len(g.Profiles) != 0 {
		t.Errorf("%+v %v", g, err)
	}
}

// An account the OS can't resolve gets an error, never a default grant.
func TestUnresolvableAccount(t *testing.T) {
	if _, err := policy(t, cfg).Grant(context.Background(), "mallory"); !errors.Is(err, account.ErrNoAccount) {
		t.Errorf("err %v", err)
	}
}

// A group lookup that fails for now (SSSD unreachable) fails the decision: never a
// lower cap or fewer profiles in silence (atelier-1e50f6c-N1).
func TestGroupLookupFailureFailsTheGrant(t *testing.T) {
	for _, c := range []config.Limits{
		{Sessions: 4, GroupSessions: []config.GroupSessions{{Group: "flaky", Sessions: 8}}},
		{Sessions: 4, Profiles: []config.Profile{{Name: "x", Title: "X", CPUs: 1, Memory: "1GiB", Groups: []string{"flaky"}}}},
	} {
		if g, err := policy(t, c).Grant(context.Background(), "alice"); err == nil {
			t.Errorf("granted %+v despite a failed group lookup", g)
		}
	}
}

// More is false when everything configured is granted.
func TestNoMoreWhenAllGranted(t *testing.T) {
	c := config.Limits{Sessions: 4, Profiles: []config.Profile{{Name: "s", Title: "S", CPUs: 1, Memory: "1GiB", Everyone: true}}}
	if g, _ := policy(t, c).Grant(context.Background(), "bob"); g.More {
		t.Error("More with everything granted")
	}
}

// Admins are the members of an admin group, primary group included; nobody else, and
// nobody at all without admin groups. An unknown group makes nobody an admin; a lookup
// that fails, or an account that can't be resolved, is an error, never a yes, even
// when another group would have said yes (D3).
func TestAdmin(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		groups []string
		yes    []string
	}{
		{nil, nil},
		{[]string{"gpu"}, []string{"carol"}},
		{[]string{"staff"}, []string{"alice"}}, // alice's primary group
		{[]string{"nosuchgroup", "research-hpc"}, []string{"alice", "carol"}},
		{[]string{"nosuchgroup"}, nil},
	} {
		p := policyWith(t, config.Limits{Sessions: 4}, config.Admin{Groups: tc.groups})
		for _, u := range []string{"alice", "bob", "carol"} {
			got, err := p.Admin(ctx, u)
			if want := slices.Contains(tc.yes, u); err != nil || got != want {
				t.Errorf("groups %v: Admin(%s) = %v, %v; want %v", tc.groups, u, got, err, want)
			}
		}
	}
	for _, groups := range [][]string{{"flaky", "gpu"}, {"gpu", "flaky"}} {
		p := policyWith(t, config.Limits{Sessions: 4}, config.Admin{Groups: groups})
		if yes, err := p.Admin(ctx, "carol"); err == nil || yes {
			t.Errorf("groups %v: Admin(carol) = %v, %v despite a failed lookup", groups, yes, err)
		}
	}
	p := policyWith(t, config.Limits{Sessions: 4}, config.Admin{Groups: []string{"gpu"}})
	if yes, err := p.Admin(ctx, "mallory"); err == nil || yes {
		t.Errorf("unresolvable: %v, %v", yes, err)
	}
}
