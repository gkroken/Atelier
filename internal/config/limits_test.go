package config

import (
	"strings"
	"testing"
	"time"
)

const withLimits = minimal + `limits:
  sessions: 3
  groupSessions:
    - group: research-hpc
      sessions: 8
  profiles:
    - name: small
      title: Small
      cpus: 2
      memory: 8GiB
      everyone: true
    - name: large
      title: Large
      cpus: 8
      memory: 64GiB
      groups: [research-hpc, "Domain Admins"]
`

func TestLimitsLoad(t *testing.T) {
	c, err := Load([]byte(withLimits), env(nil))
	if err != nil {
		t.Fatal(err)
	}
	l := c.Limits
	if l.Sessions != 3 || len(l.GroupSessions) != 1 || l.GroupSessions[0] != (GroupSessions{"research-hpc", 8}) || len(l.Profiles) != 2 {
		t.Fatalf("limits %+v", l)
	}
	if l.IdleTimeout != DefaultIdle || l.Idle() != 4*time.Hour {
		t.Errorf("idle default: %q %v", l.IdleTimeout, l.Idle())
	}
	if p := l.Profiles[1]; p.Name != "large" || p.CPUs != 8 || p.Memory != "64GiB" || p.Everyone || len(p.Groups) != 2 || p.Groups[1] != "Domain Admins" {
		t.Errorf("large %+v", p)
	}
}

// Every way a profile could grant more than meant, or a cap mean nothing, is refused.
func TestLimitsRefusals(t *testing.T) {
	for _, tc := range []struct{ name, from, to, want string }{
		{"both everyone and groups", "      everyone: true\n", "      everyone: true\n      groups: [x]\n", "limits.profiles[0]: give everyone: true or groups, not both"},
		{"neither everyone nor groups", "      everyone: true\n", "", "limits.profiles[0]: say who may use it"},
		{"everyone false is not a grant", "      everyone: true\n", "      everyone: false\n", "limits.profiles[0]: say who may use it"},
		{"empty groups", "      groups: [research-hpc, \"Domain Admins\"]\n", "      groups: []\n", "limits.profiles[1]: say who may use it"},
		{"blank group", "research-hpc, \"Domain Admins\"", "research-hpc, \" \"", "limits.profiles[1].groups[1]: want a group name"},
		{"duplicate name", "name: large", "name: small", `limits.profiles[1].name: "small" is used twice`},
		{"bad name", "name: large", "name: Large", "limits.profiles[1].name: want lowercase"},
		{"no title", "      title: Large\n", "", "limits.profiles[1].title: required"},
		{"zero CPUs", "cpus: 8", "cpus: 0", "limits.profiles[1].cpus: want 1-1024"},
		{"fractional CPUs", "cpus: 8", "cpus: 1.5", "limits.profiles[1].cpus: want a whole number"},
		{"memory without a unit", "memory: 64GiB", "memory: 64", "limits.profiles[1].memory: want a string, got a number"},
		{"memory in GB", "memory: 64GiB", "memory: 64GB", "limits.profiles[1].memory: want a whole number"},
		{"too little memory", "memory: 64GiB", "memory: 128MiB", "less than 256MiB"},
		{"too much memory", "memory: 64GiB", "memory: 17TiB", "more than 16TiB"},
		{"zero cap", "sessions: 3\n", "sessions: -1\n", "limits.sessions: want 1-1000"},
		{"group cap not higher", "      sessions: 8\n", "      sessions: 3\n", "limits.groupSessions[0].sessions: 3 is not more than limits.sessions (3)"},
		{"group listed twice", "    - group: research-hpc\n      sessions: 8\n", "    - group: research-hpc\n      sessions: 8\n    - group: research-hpc\n      sessions: 9\n", `limits.groupSessions[1].group: "research-hpc" is listed twice`},
		{"idle not a duration", "sessions: 3\n", "sessions: 3\n  idleTimeout: 4 hours\n", `limits.idleTimeout: want a duration like "4h"`},
		{"idle a number", "sessions: 3\n", "sessions: 3\n  idleTimeout: 4\n", "limits.idleTimeout: want a string"},
		{"idle too short", "sessions: 3\n", "sessions: 3\n  idleTimeout: 5m\n", "limits.idleTimeout: want 15m to 720h"},
		{"idle too long", "sessions: 3\n", "sessions: 3\n  idleTimeout: 1000h\n", "limits.idleTimeout: want 15m to 720h"},
		{"unknown profile key", "      cpus: 2\n", "      cpus: 2\n      gpus: 1\n", "limits.profiles[0].gpus: unknown key"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !strings.Contains(withLimits, tc.from) {
				t.Fatalf("test: %q not in the document", tc.from)
			}
			_, err := Load([]byte(strings.Replace(withLimits, tc.from, tc.to, 1)), env(nil))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %v\nwant it to contain %q", err, tc.want)
			}
		})
	}
}

// idleTimeout takes a duration in range, or "never" for 0 (an unquoted "off" would be YAML false).
func TestIdleTimeout(t *testing.T) {
	for in, want := range map[string]time.Duration{"90m": 90 * time.Minute, "15m": 15 * time.Minute, "720h": 720 * time.Hour, "never": 0} {
		c, err := Load([]byte(strings.Replace(withLimits, "sessions: 3\n", "sessions: 3\n  idleTimeout: "+in+"\n", 1)), env(nil))
		if err != nil || c.Limits.Idle() != want {
			t.Errorf("%s: %v %v, want %v", in, c, err, want)
		}
	}
}

func TestKeepRunningMax(t *testing.T) {
	c, err := Load([]byte(withLimits), env(nil))
	if err != nil || c.Limits.KeepRunningMax != DefaultKeepRunning || c.Limits.KeepRunning() != 7*24*time.Hour {
		t.Fatalf("default: %q %v", c.Limits.KeepRunningMax, err)
	}
	for in, want := range map[string]time.Duration{"1h": time.Hour, "24h": 24 * time.Hour, "2160h": 2160 * time.Hour, "never": 0} {
		c, err := Load([]byte(strings.Replace(withLimits, "sessions: 3\n", "sessions: 3\n  keepRunningMax: "+in+"\n", 1)), env(nil))
		if err != nil || c.Limits.KeepRunning() != want {
			t.Errorf("%s: %v %v, want %v", in, c, err, want)
		}
	}
	for _, in := range []string{"30m", "2161h", "7d", "off", "-1h"} {
		_, err := Load([]byte(strings.Replace(withLimits, "sessions: 3\n", "sessions: 3\n  keepRunningMax: "+in+"\n", 1)), env(nil))
		if err == nil || !strings.Contains(err.Error(), "limits.keepRunningMax") {
			t.Errorf("%s accepted: %v", in, err)
		}
	}
}

func TestMemoryBytes(t *testing.T) {
	for in, want := range map[string]int64{"256MiB": 256 << 20, "8GiB": 8 << 30, "1TiB": 1 << 40, "16TiB": 16 << 40} {
		if got, err := MemoryBytes(in); err != nil || got != want {
			t.Errorf("MemoryBytes(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "8", "8G", "8gib", "08GiB", "-1GiB", "1.5GiB", " 8GiB", "99999999GiB"} {
		if _, err := MemoryBytes(in); err == nil {
			t.Errorf("MemoryBytes(%q) accepted", in)
		}
	}
}

func TestAdminConfig(t *testing.T) {
	c, err := Load([]byte(minimal+"admin:\n  groups: [atelier-admins, \"Research IT\"]\n"), env(nil))
	if err != nil || len(c.Admin.Groups) != 2 || c.Admin.Groups[1] != "Research IT" {
		t.Fatalf("%+v %v", c.Admin, err)
	}
	if c, err := Load([]byte(minimal), env(nil)); err != nil || len(c.Admin.Groups) != 0 {
		t.Errorf("no admin section: %+v %v", c.Admin, err)
	}
	for doc, want := range map[string]string{
		"admin:\n  groups: [\" \"]\n": "admin.groups[0]: want a group name",
		"admin:\n  groups: [a, a]\n":  `admin.groups[1]: "a" is listed twice`,
		"admin:\n  users: [alice]\n":  "admin.users: unknown key",
		"admin:\n  groups: atelier\n": "admin.groups: want",
	} {
		if _, err := Load([]byte(minimal+doc), env(nil)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", doc, err, want)
		}
	}
}
