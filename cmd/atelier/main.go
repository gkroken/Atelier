// Command atelier serves browser IDE sessions for the accounts of one host.
//
//	atelier -config atelier.yaml
//	atelier -config-check -config atelier.yaml
//
// People sign in on the main host with their host (AD) password through PAM, or
// through an OpenID Connect provider mapped to their host account; start sessions there, and use them on the sessions host (ADR-0016, ADR-0017). See
// deploy/config/atelier.example.yaml, and atelier.dev.yaml for a development machine.
//
// Atelier listens beyond loopback only with server.tls set, so passwords never cross
// the network in plain text. On shutdown (Ctrl-C, SIGTERM) sessions keep running, and
// the next start adopts them (launcher.Drain, Reconcile).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"syscall"
	"time"

	"github.com/gkroken/Atelier/internal/account"
	"github.com/gkroken/Atelier/internal/audit"
	"github.com/gkroken/Atelier/internal/auth/devauth"
	"github.com/gkroken/Atelier/internal/auth/oidc"
	"github.com/gkroken/Atelier/internal/auth/pam"
	"github.com/gkroken/Atelier/internal/backend/docker"
	"github.com/gkroken/Atelier/internal/config"
	"github.com/gkroken/Atelier/internal/db"
	"github.com/gkroken/Atelier/internal/launcher"
	"github.com/gkroken/Atelier/internal/limits"
	"github.com/gkroken/Atelier/internal/login"
	"github.com/gkroken/Atelier/internal/proxy"
	"github.com/gkroken/Atelier/internal/tlscert"
	"github.com/gkroken/Atelier/internal/web"
	"github.com/jackc/pgx/v5/pgxpool"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "atelier:", err)
		os.Exit(1)
	}
}

// pamConcurrency caps password checks in flight; more get "busy".
const pamConcurrency = 8

func run() error {
	cfgPath := flag.String("config", "", "atelier.yaml (ADR-0018)")
	check := flag.Bool("config-check", false, "check the -config file and exit, starting nothing")
	flag.Parse()

	if *check {
		return checkConfig(*cfgPath, os.Stdout)
	}
	if *cfgPath == "" {
		return errors.New("-config <atelier.yaml> is required; see deploy/config/atelier.example.yaml")
	}
	cfg, err := config.LoadFile(*cfgPath)
	if err != nil {
		return err
	}
	loaded, cfgSource := time.Now(), *cfgPath // for the admin pages' source line
	if abs, err := filepath.Abs(cfgSource); err == nil {
		cfgSource = abs
	}
	if err := listenRule(cfg); err != nil {
		return err
	}
	me, err := user.Current()
	if err != nil {
		return err
	}
	if me.Uid == "0" {
		return errors.New("refusing to run as root: run Atelier as its own account in the docker group (ADR-0017)")
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))

	pool, err := openDatabase(cfg.Database.URL, log)
	if err != nil {
		return err
	}
	defer pool.Close()

	var certs *tlscert.Source
	if t := cfg.Server.TLS; t != nil {
		if certs, err = tlscert.New(t.CertFile, t.KeyFile, log); err != nil {
			return err
		}
	}
	auth, err := signInMethods(cfg, me.Username, certs != nil, log)
	if err != nil {
		return err
	}

	be := docker.New(cfg.Docker.Socket, cfg.Docker.Network, cfg.Docker.Bridge)
	// The audit log: written in the background, never holding up a request.
	events := audit.NewAsync(db.NewEvents(pool), 10000, log)
	// The writer runs before anything records (startup's Reconcile does) and has its
	// own context, ended only after everything that records has stopped
	// (atelier-0e58af7-F1). Every return from here on, a failed startup included,
	// writes what was recorded first, bounded (atelier-6bc6f16-F1); on a normal
	// shutdown, shutdown.run has already done it and this returns at once.
	auditCtx, auditStop := context.WithCancel(context.Background())
	auditDone := make(chan struct{})
	go func() { events.Run(auditCtx); close(auditDone) }()
	defer func() {
		auditStop()
		select {
		case <-auditDone:
		case <-time.After(10 * time.Second):
			log.Warn("audit events still queued were not written")
		}
	}()

	// Sign-ins survive restarts (the user's Q4); each is checked against the OS again.
	lctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	logins, err := login.NewPersistent(lctx, db.NewLogins(pool), account.Host.Resolve, log)
	cancel()
	if err != nil {
		return err
	}
	policy, err := limits.New(cfg.Limits, cfg.Admin, account.Host.Resolve, log)
	if err != nil {
		log.Error("limits", "err", err)
		os.Exit(1)
	}
	if len(cfg.Limits.Profiles) == 0 {
		log.Warn("no session profiles in limits.profiles: sessions run without CPU or memory limits")
	}
	// The image catalogue (ADR-0014): every image not on the host is pulled now, in the
	// background, and offered once it is there (ADR-0004). It stops, like everything
	// that records events, before the audit writer does.
	entries, builtIn := cfg.Catalogue()
	if builtIn {
		log.Info("no images in the configuration: using the built-in image for each IDE")
	}
	for _, n := range config.IDEsWithoutImage(entries) {
		log.Warn("no image provides this IDE: users can't start it", "ide", n)
	}
	catalogue := launcher.NewCatalogue(be, imageEntries(entries), launcher.CatalogueOptions{
		Store: db.NewPulls(pool), Audit: events, Logger: log, BuiltIn: builtIn,
	})
	catCtx, catStop := context.WithCancel(context.Background())
	defer catStop()
	catDone := make(chan struct{})
	go func() { catalogue.Run(catCtx); close(catDone) }()
	// The proxy records user activity; the launcher's idle timer reads it.
	activity := proxy.NewActivity()
	ictx, icancel := context.WithTimeout(context.Background(), 30*time.Second)
	instance, err := db.InstanceID(ictx, pool)
	icancel()
	if err != nil {
		return err
	}
	l := launcher.New(be, web.Identify(logins), launcher.Options{Logger: log, Store: db.NewSessions(pool), Audit: events, Policy: policy, Images: catalogue, History: db.NewEvents(pool),
		Activity: activity, IdleTimeout: cfg.Limits.Idle(), KeepRunningMax: cfg.Limits.KeepRunning(),
		ShowOutput: cfg.Admin.ShowSessionOutput, Instance: instance})
	// Before serving: sessions from before a restart are listed again, and containers
	// nothing knows about are removed (spine #3).
	rctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	err = l.Reconcile(rctx)
	cancel()
	if err != nil {
		return err
	}
	front := web.New(web.Options{
		MainHost: cfg.Server.MainHost, SessionsHost: cfg.Server.SessionsHost, HTTPS: certs != nil,
		Launcher: l, Logins: logins, Password: auth.password, Accounts: account.Host.Resolve,
		OIDC: auth.oidc, OIDCName: auth.oidcName, AccountCheck: auth.accountCheck,
		DevBanner: cfg.Auth.Dev != nil, Logger: log, Audit: events,
		Activity: activity,
		Settings: web.Settings{Source: cfgSource, Loaded: loaded, Limits: cfg.Limits, Admin: cfg.Admin, RetentionDays: cfg.Database.RetentionDays},
	})

	ln, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           front,
		ReadHeaderTimeout: 10 * time.Second,
		// No WriteTimeout: IDE long-polls and websockets stay open.
	}
	scheme := "http"
	if certs != nil {
		srv.TLSConfig = certs.Config()
		scheme = "https"
	}
	fmt.Printf("Atelier: sign in at %s://%s/ (sessions on %s)\n", scheme, cfg.Server.MainHost, cfg.Server.SessionsHost)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go logins.Run(ctx, time.Minute)
	go l.RunIdle(ctx)
	go l.RunUsage(ctx)
	go pruneHistory(ctx, pool, time.Duration(cfg.Database.RetentionDays)*24*time.Hour, log)
	errc := make(chan error, 1)
	go func() {
		if certs != nil {
			errc <- srv.ServeTLS(ln, "", "") // the certificate comes from TLSConfig
			return
		}
		errc <- srv.Serve(ln)
	}()
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown{
		server: srv.Shutdown,
		drain: func(ctx context.Context) error {
			catStop() // a pull under way stops; the next start pulls again
			err := l.Drain(ctx)
			select {
			case <-catDone:
			case <-ctx.Done():
			}
			return err
		},
		auditStop: auditStop, auditDone: auditDone, auditWait: 10 * time.Second,
		flush: logins.Flush, log: log,
	}.run()
	return nil
}

// openDatabase connects and brings the schema up to date before anything is served:
// Atelier doesn't start on a database it can't use. Logs and errors name the server
// through db.Describe, never the URL (atelier-9f46558-F1).
func openDatabase(dbURL string, log *slog.Logger) (*pgxpool.Pool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	pool, err := db.Open(ctx, dbURL)
	if err != nil {
		return nil, fmt.Errorf("%w (database %s)", err, db.Describe(dbURL))
	}
	n, err := db.Migrate(ctx, pool)
	if err != nil {
		pool.Close()
		return nil, err
	}
	log.Info("database ready", "database", db.Describe(dbURL), "migrations_applied", n)
	return pool, nil
}

// shutdown stops Atelier in order:
//  1. what records events stops: in-flight requests finish (server), quits under
//     way finish (drain); sessions themselves keep running, and the next start
//     adopts them;
//  2. the audit writer writes what they recorded, then stops (bounded by
//     auditWait) (atelier-0e58af7-F1);
//  3. the last attempt at sign-outs not yet in the database, on its own 5 s
//     (atelier-424d1cc-N1), so neither step above can use it up.
type shutdown struct {
	server    func(context.Context) error
	drain     func(context.Context) error
	auditStop func()
	auditDone <-chan struct{}
	auditWait time.Duration
	flush     func(context.Context) int
	log       *slog.Logger
}

func (s shutdown) run() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_ = s.server(ctx)
	if err := s.drain(ctx); err != nil {
		s.log.Warn("shutdown: a quit didn't finish in time; the next start finishes it")
	}
	s.auditStop()
	select {
	case <-s.auditDone:
	case <-time.After(s.auditWait):
		s.log.Warn("shutdown: audit events still queued were not written")
	}
	fctx, fcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer fcancel()
	if n := s.flush(fctx); n > 0 {
		s.log.Error("shutdown: sign-outs not recorded in the database; those sign-ins will work again after the restart until they expire", "count", n)
	}
}

// pruneHistory deletes ended sessions and audit events older than the retention
// period (database.retentionDays, the user's Q3): at startup, then daily.
func pruneHistory(ctx context.Context, pool *pgxpool.Pool, retention time.Duration, log *slog.Logger) {
	for {
		s, e, err := db.Prune(ctx, pool, retention)
		if err != nil && ctx.Err() == nil {
			log.Warn("prune history; tried again tomorrow", "err", err)
		} else if s+e > 0 {
			log.Info("history pruned", "sessions", s, "events", e, "older_than_days", int(retention.Hours()/24))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(24 * time.Hour):
		}
	}
}

// listenRule: beyond loopback only with TLS, so a password never crosses the network
// in plain text.
func listenRule(cfg *config.Config) error {
	if cfg.Server.TLS == nil && !config.LoopbackListen(cfg.Server.Listen) {
		return fmt.Errorf("server.listen %q reaches other machines, so server.tls is required (passwords would cross the network in plain text)", cfg.Server.Listen)
	}
	return nil
}

// signIn is the sign-in the config turns on.
type signIn struct {
	password     web.Checker // nil when only OIDC is on
	oidc         web.OIDC    // nil when OIDC is off
	oidcName     string
	accountCheck func(ctx context.Context, user string) error
}

// signInMethods builds the sign-in the config turns on. With OIDC, PAM's account stage
// still decides whether the account the provider names may sign in (ADR-0005,
// atelier-7e6f55e-N2), through the pam service, or "atelier" when passwords are off.
func signInMethods(cfg *config.Config, me string, https bool, log *slog.Logger) (signIn, error) {
	var s signIn
	switch {
	case cfg.Auth.Dev != nil:
		c := devauth.New(me)
		log.Warn("development sign-in is on; never use auth.dev on a server", "user", me)
		// To the terminal only, never the log (it may be collected).
		fmt.Printf("Development sign-in: user %s, password %s (new each start)\n", me, c.Password)
		s.password = c
		// Like the password, a provider may only sign in the account running Atelier.
		s.accountCheck = func(_ context.Context, user string) error {
			if user != me {
				return pam.ErrAccount
			}
			return nil
		}
	case cfg.Auth.PAM != nil:
		p, err := pam.New(cfg.Auth.PAM.Service, "", pamConcurrency)
		if err != nil {
			return s, err
		}
		s.password, s.accountCheck = p, p.Account
	case cfg.Auth.OIDC != nil:
		p, err := pam.New(config.DefaultPAMService, "", pamConcurrency)
		if err != nil {
			return s, fmt.Errorf("auth.oidc: PAM's account stage decides who may sign in: %w", err)
		}
		s.accountCheck = p.Account
	default:
		return s, errors.New("no sign-in method is on")
	}
	if o := cfg.Auth.OIDC; o != nil {
		redirect := web.OIDCCallback(cfg.Server.MainHost, https)
		s.oidc = oidc.New(oidc.Config{
			Issuer: o.Issuer, ClientID: o.ClientID, ClientSecret: o.ClientSecret,
			RedirectURL: redirect, UsernameClaim: o.UsernameClaim,
		})
		s.oidcName = o.DisplayName
		// Discovery waits for the first sign-in, so Atelier starts while the provider is
		// down; say where it is and what to register.
		log.Info("OIDC sign-in on", "issuer", o.Issuer, "redirectURI", redirect)
	}
	return s, nil
}

// checkConfig is -config-check: load the file strictly, with the environment its
// placeholders need, and say so. It starts nothing.
func checkConfig(path string, out io.Writer) error {
	if path == "" {
		return errors.New("-config-check needs -config <file>")
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "config ok: %s\n", path)
	entries, builtIn := cfg.Catalogue()
	if builtIn {
		fmt.Fprintf(out, "note: no images listed; the built-in image for each IDE is used\n")
	}
	for _, n := range config.IDEsWithoutImage(entries) {
		fmt.Fprintf(out, "warning: no image provides %s; users can't start it\n", n)
	}
	return nil
}

// imageEntries is the catalogue as the launcher takes it.
func imageEntries(images []config.Image) []launcher.ImageEntry {
	out := make([]launcher.ImageEntry, len(images))
	for i, im := range images {
		out[i] = launcher.ImageEntry{Name: im.Name, Title: im.Title, Description: im.Description, Reference: im.Reference, IDEs: append([]string(nil), im.IDEs...)}
	}
	return out
}
