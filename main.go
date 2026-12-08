// CrashDash — a private, self-hosted crash dashboard for Android apps.
//
//	crashdash [--env FILE] serve                 run the web server (default)
//	crashdash [--env FILE] create-admin          create the single owner account
//	crashdash [--env FILE] create-admin --reset-password | --reset-2fa | --unlock
//	crashdash [--env FILE] backup                write a database backup now
//	crashdash [--env FILE] send-test --app ID --key KEY [--url URL] [--package P] [--count N] [--gzip]
//	crashdash version
package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/nourddinak/crashdash/internal/crashdash"
)

// version is set at build time: go build -ldflags "-X main.version=v1.2.3"
var version = "dev"

//go:embed public
var publicFiles embed.FS

func main() {
	args := os.Args[1:]
	envFile := os.Getenv("CRASHDASH_ENV_FILE")
	if envFile == "" {
		envFile = ".env"
	}
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		switch {
		case args[0] == "--env" && len(args) > 1:
			envFile, args = args[1], args[2:]
		case strings.HasPrefix(args[0], "--env="):
			envFile, args = strings.TrimPrefix(args[0], "--env="), args[1:]
		case args[0] == "-v" || args[0] == "--version":
			args = []string{"version"}
		case args[0] == "-h" || args[0] == "--help":
			args = []string{"help"}
		default:
			fail(fmt.Errorf("unknown option %s (see: crashdash help)", args[0]))
		}
	}
	cmd := "serve"
	if len(args) > 0 {
		cmd, args = args[0], args[1:]
	}
	if cmd == "version" {
		fmt.Println(version)
		return
	}
	if cmd == "help" {
		fmt.Println(strings.TrimSpace(usage))
		return
	}
	if err := crashdash.LoadEnvFile(envFile); err != nil {
		fail(err)
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "create-admin":
		err = createAdmin(args)
	case "backup":
		err = backup()
	case "send-test":
		err = sendTest(args)
	case "owner-exists": // for scripts: exit 0 if the owner account exists, 1 if not
		err = ownerExists()
	default:
		err = fmt.Errorf("unknown command %q (see: crashdash help)", cmd)
	}
	if err != nil {
		fail(err)
	}
}

const usage = `
CrashDash ` + "— private crash dashboard for Android apps" + `

Usage: crashdash [--env FILE] <command>

  serve                     run the web server (default)
  create-admin              create the owner account
    --reset-password        set a new password (logs out all sessions)
    --reset-2fa             remove 2FA; set it up again at next login
    --unlock                clear a login lockout
  backup                    write a database backup now
  send-test --app ID --key KEY [--url URL] [--package P] [--count N] [--gzip] [--variant 0..3]
                            send fake crash reports
  version                   print the version

Settings come from environment variables, or the env file (default ./.env).`

func fail(err error) {
	fmt.Fprintln(os.Stderr, "Error:", err)
	os.Exit(1)
}

func logger(level string) *slog.Logger {
	var l slog.Level
	switch strings.ToLower(level) {
	case "debug":
		l = slog.LevelDebug
	case "warn":
		l = slog.LevelWarn
	case "error":
		l = slog.LevelError
	default:
		l = slog.LevelInfo
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: l}))
}

func serve() error {
	cfg, err := crashdash.LoadConfig()
	if err != nil {
		return err
	}
	log := logger(cfg.LogLevel)
	db, err := crashdash.OpenDB(cfg.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()

	static, _ := fs.Sub(publicFiles, "public")
	srv := crashdash.NewServer(cfg, db, log, static, version)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	crashdash.StartJobs(ctx, db, cfg, srv.SessionLimits(), log)
	srv.Updates.Start(ctx)

	httpSrv := &http.Server{
		Addr:              net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Handler:           srv,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       5 * time.Minute, // mapping uploads can be large
		IdleTimeout:       2 * time.Minute,
		// No WriteTimeout: the live dashboard keeps a long-lived event stream open.
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	errCh := make(chan error, 1)
	go func() { errCh <- httpSrv.ListenAndServe() }()
	log.Info("CrashDash started", "version", version, "listen", httpSrv.Addr, "url", cfg.PublicURL)

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		httpSrv.Shutdown(shutdownCtx)
	}
	return nil
}

func ownerExists() error {
	cfg, err := crashdash.LoadConfig()
	if err != nil {
		return err
	}
	db, err := crashdash.OpenDB(cfg.DBPath)
	if err != nil {
		return err
	}
	owner, err := crashdash.GetOwner(db)
	db.Close()
	if err != nil {
		return err
	}
	if owner == nil {
		os.Exit(1)
	}
	fmt.Println(owner.Username)
	return nil
}

func backup() error {
	cfg, err := crashdash.LoadConfig()
	if err != nil {
		return err
	}
	db, err := crashdash.OpenDB(cfg.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()
	file, err := crashdash.RunBackup(db, cfg.BackupDir, cfg.BackupKeep)
	if err != nil {
		return err
	}
	fmt.Println("Backup written:", file)
	return nil
}
