package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const domain = "egreatlakes.com"

func required(key string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		log.Fatalf("Set %s before starting GLAG-HUB", key)
	}
	return value
}

func validateOrigin(origin string) error {
	invalid := errors.New("APP_ORIGIN must be an HTTPS origin or local HTTP origin without a trailing slash")
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || u.User != nil || origin != u.Scheme+"://"+u.Host {
		return invalid
	}
	var defaultPort string
	switch {
	case u.Scheme == "https":
		defaultPort = "443"
	case u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1"):
		defaultPort = "80"
	default:
		return invalid
	}
	if port := u.Port(); strings.TrimLeft(port, "0") == defaultPort {
		return fmt.Errorf("omit the default port and set APP_ORIGIN=%s", strings.TrimSuffix(origin, ":"+port))
	}
	return nil
}

func main() {
	origin := required("APP_ORIGIN")
	if err := validateOrigin(origin); err != nil {
		log.Fatal(err)
	}
	bootstrapRootEmail := strings.TrimSpace(os.Getenv("BOOTSTRAP_ROOT_EMAIL"))
	clientID := required("GOOGLE_CLIENT_ID")
	secret := required("GOOGLE_CLIENT_SECRET")

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	pool, err := pgxpool.New(ctx, required("DATABASE_URL"))
	if err != nil {
		log.Fatal("Invalid database configuration")
	}
	if _, err := pool.Exec(ctx, schema); err != nil {
		log.Fatal("Cannot initialize GLAG-HUB tables. Check database connectivity and permissions.")
	}
	google, err := newGoogleLogin(ctx, origin, clientID, secret)
	cancel()
	if err != nil {
		log.Fatal("Google OpenID discovery failed. Check outbound HTTPS connectivity.")
	}

	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = "127.0.0.1:8080"
	}
	mode, sources := configuredDirectory()
	store := postgres{pool: pool, bootstrapRootEmail: bootstrapRootEmail, syncMode: mode, sources: sources}
	app := hub{origin: origin, login: google, store: store}
	srv := http.Server{
		Addr:              addr,
		Handler:           app.serve(os.DirFS("public")),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      25 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("GLAG-HUB listening at %s", addr)
	lifetime, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		store.directoryWorker(lifetime)
	}()
	server := make(chan error, 1)
	go func() { server <- srv.ListenAndServe() }()
	select {
	case err := <-server:
		log.Fatal(err)
	case <-lifetime.Done():
		stop()
	}
	if !shutdownHub(&srv, done, pool.Close) {
		log.Print("Hub shutdown deadline reached")
	}
}

func shutdownHub(srv *http.Server, worker <-chan struct{}, closePool func()) bool {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		srv.Shutdown(ctx)
		<-worker
		closePool()
	}()
	select {
	case <-ctx.Done():
		return false
	case <-stopped:
		return true
	}
}
