package db

import (
	"context"
	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/login"
	"github.com/gkroken/Atelier/internal/web"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type reviewerChecker struct{}

func (reviewerChecker) Check(context.Context, string, string) (string, error) { return "alice", nil }

func TestReviewerWebAuditPreservesOrdinaryNeighbors(t *testing.T) {
	store := loginsStore(t)
	sink := NewEvents(store.pool)
	if err := sink.Write(ctx(t), []audit.Event{{At: time.Now(), Kind: audit.SignIn, Account: "allow-control"}}); err != nil {
		t.Fatal(err)
	}
	quiet := slog.New(slog.DiscardHandler)
	rec := audit.NewAsync(sink, 10, quiet)
	resolve := func(name string) (account.Account, error) {
		if name != "alice" {
			return account.Account{}, account.ErrNoAccount
		}
		var a account.Account
		a.Name = "alice"
		a.UID = 2000
		a.GID = 2000
		a.Home = "/home/alice"
		return a, nil
	}
	front := web.New(web.Options{MainHost: "atelier.test", SessionsHost: "sessions.atelier.test", Logins: login.New(), Password: reviewerChecker{}, Accounts: resolve, Audit: rec, Logger: quiet, MinFailure: time.Nanosecond})
	request := func(path string, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "http://atelier.test"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Origin", "http://atelier.test")
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		front.ServeHTTP(w, r)
		return w
	}
	signed := request("/signin", url.Values{"user": {"alice"}, "password": {"synthetic-only"}}, nil)
	if signed.Code != http.StatusSeeOther {
		t.Fatalf("allow sign-in=%d", signed.Code)
	}
	var cookie *http.Cookie
	for _, c := range signed.Result().Cookies() {
		if c.Name == web.MainCookie {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("allow sign-in has no cookie")
	}
	refused := request("/signin", url.Values{"user": {"typed\x00name"}, "password": {"synthetic-only"}}, nil)
	if refused.Code != http.StatusUnauthorized {
		t.Fatalf("refused=%d", refused.Code)
	}
	if w := request("/signout", nil, cookie); w.Code != http.StatusSeeOther {
		t.Fatalf("signout=%d", w.Code)
	}
	c, cancel := context.WithCancel(context.Background())
	cancel()
	rec.Run(c)
	var count int
	if err := store.pool.QueryRow(ctx(t), `SELECT count(*) FROM events`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count < 3 {
		t.Fatalf("HTTP-generated valid audit neighbors lost: rows=%d, want at least 3 including the allow control", count)
	}
}
