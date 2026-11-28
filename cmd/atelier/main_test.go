package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"testing"

	"github.com/gkroken/Atelier/internal/auth/devauth"
	"github.com/gkroken/Atelier/internal/auth/pam"
	"github.com/gkroken/Atelier/internal/config"
)

func load(t *testing.T, doc string) *config.Config {
	t.Helper()
	c, err := config.Load([]byte(doc), func(string) (string, bool) { return "s3cret", true })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

const base = `
server:
  listen: LISTEN
  mainHost: atelier.example.org
  sessionsHost: sessions.atelier.example.org
TLS
auth:
AUTH
`

func doc(listen, tls, auth string) string {
	return strings.NewReplacer("LISTEN", listen, "TLS", tls, "AUTH", auth).Replace(base)
}

const withTLS = "  tls: {certFile: /etc/c.pem, keyFile: /etc/k.pem}"

// Beyond loopback only with TLS: a password never crosses the network in plain text.
func TestListenRule(t *testing.T) {
	for _, tc := range []struct {
		listen, tls string
		ok          bool
	}{
		{"127.0.0.1:8080", "", true},
		{"localhost:8080", "", true},
		{`"[::1]:8080"`, "", true},
		{"0.0.0.0:8443", "", false},
		{`":8443"`, "", false},
		{"192.168.1.5:8443", "", false},
		{"0.0.0.0:8443", withTLS, true},
		{`":8443"`, withTLS, true},
	} {
		err := listenRule(load(t, doc(tc.listen, tc.tls, "  pam: {}")))
		if (err == nil) != tc.ok {
			t.Errorf("listen %s tls=%v: %v", tc.listen, tc.tls != "", err)
		}
	}
}

func TestSignInMethods(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := signInMethods(load(t, doc("127.0.0.1:8080", "", "  dev: {}")), "gakro", false, quiet)
	if dc, ok := s.password.(devauth.Checker); err != nil || !ok || dc.User != "gakro" || len(dc.Password) != 16 || s.oidc != nil {
		t.Errorf("dev: %+v %v", s, err)
	}
	// With dev sign-in, a provider may sign in only the account running Atelier.
	oidcDev := "  dev: {}\n  oidc: {issuer: https://idp.example.org, clientId: a, clientSecret: \"${S}\", displayName: Example ID}"
	s, err = signInMethods(load(t, doc("127.0.0.1:8080", "", oidcDev)), "gakro", false, quiet)
	if err != nil || s.oidc == nil || s.oidcName != "Example ID" || s.accountCheck == nil {
		t.Fatalf("dev + OIDC: %+v %v", s, err)
	}
	if err := s.accountCheck(context.Background(), "gakro"); err != nil {
		t.Errorf("dev account check refused the running account: %v", err)
	}
	if err := s.accountCheck(context.Background(), "bob"); !errors.Is(err, pam.ErrAccount) {
		t.Errorf("dev account check let another account in: %v", err)
	}
	// OIDC alone still needs PAM's account stage, through the service "atelier".
	oidcOnly := "  oidc: {issuer: https://idp.example.org, clientId: a, clientSecret: \"${S}\"}"
	s, err = signInMethods(load(t, doc("127.0.0.1:8080", "", oidcOnly)), "gakro", false, quiet)
	if _, statErr := os.Stat("/etc/pam.d/atelier"); statErr != nil {
		if err == nil || !strings.Contains(err.Error(), "auth.oidc: PAM's account stage") {
			t.Errorf("OIDC only without /etc/pam.d/atelier: %v", err)
		}
	} else if err != nil || s.password != nil || s.oidc == nil || s.accountCheck == nil {
		t.Errorf("OIDC only: %+v %v", s, err)
	}
	// PAM needs /etc/pam.d/<service>: a service that can't exist is refused by pam.New.
	if _, err := signInMethods(load(t, doc("127.0.0.1:8080", "", "  pam: {service: atelier-test-missing-zz9}")), "gakro", false, quiet); err == nil {
		t.Error("PAM with a missing service file was accepted")
	}
}

// Atelier doesn't start without its database, and says which URL it tried.
func TestOpenDatabaseRefusesAnUnreachableServer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now
	url := "postgres://atelier@" + addr + "/atelier?sslmode=disable&connect_timeout=5&application_name=MARKER-in-url"
	pool, err := openDatabase(url, slog.New(slog.DiscardHandler))
	if err == nil {
		pool.Close()
		t.Fatal("opened")
	}
	host, port, _ := net.SplitHostPort(addr)
	if want := "database user=atelier host=" + host + " port=" + port + " database=atelier"; !strings.Contains(err.Error(), want) {
		t.Errorf("error %q doesn't say %q", err, want)
	}
	// Described from its parsed settings, never printed (atelier-9f46558-F1).
	if strings.Contains(err.Error(), "MARKER") || strings.Contains(err.Error(), "postgres://") {
		t.Errorf("error %q prints the URL", err)
	}
}
