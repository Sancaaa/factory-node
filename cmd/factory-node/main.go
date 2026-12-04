// Copied from infra-node cmd/infra-manager/main.go on 2026-12-03, trimmed for factory-node.

package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"factory-node/internal/store"
	"factory-node/internal/web"
	webassets "factory-node/web"
)

// Version is shown in the sidebar, under the tool's name (OD-33). It is set
// here and changed by hand when a release is cut, like headnode's server.Version;
// no build passes -ldflags for it. -X main.Version=... would still override it.
var Version = "0.1.0"

const (
	// Where the tool keeps everything, and where it listens. They are the values
	// the systemd unit uses, so `serve` with no flags is the installed one.
	defaultData   = "/var/lib/factory-node"
	defaultListen = "127.0.0.1:8100"
)

const usage = `factory-node: run and watch GitHub Actions for your apps from a web page.

Usage:
  factory-node serve [-data DIR] [-listen ADDR]   run the tool
  factory-node service install [-listen ADDR]     install and start the systemd service (Linux, root)
  factory-node service uninstall                  stop and remove the service
  factory-node user create --admin [-data DIR] NAME   create the first admin (asks for the password)
  factory-node user totp-reset [-data DIR] NAME       reset a user's authenticator and end their sessions
  factory-node version

Defaults: -data ` + defaultData + `  -listen ` + defaultListen + `
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "serve":
		err = serve(os.Args[2:])
	case "service":
		err = service(os.Args[2:])
	case "user":
		err = userCommand(os.Args[2:])
	case "version", "-version", "--version":
		fmt.Println(Version)
	case "help", "-h", "-help", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", os.Args[1], usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "factory-node: %v\n", err)
		os.Exit(1)
	}
}

func serve(args []string) error {
	flags := flag.NewFlagSet("serve", flag.ExitOnError)
	dataDir := flags.String("data", defaultData, "the folder for the database and the GitHub token files")
	listen := flags.String("listen", defaultListen, "address to listen on, as ip:port")
	flags.Parse(args) // ExitOnError: a bad flag prints the usage and stops

	loopback, err := checkListen(*listen)
	if err != nil {
		return err
	}

	warning, err := store.PrepareDir(*dataDir)
	if err != nil {
		return err
	}
	if warning != "" {
		slog.Warn(warning)
	}
	// A data folder the service user cannot write, or a database from a newer
	// version, stops the start here. The migrations run at every start.
	db, err := store.OpenDB(filepath.Join(*dataDir, store.DBFile))
	if err != nil {
		return err
	}
	defer db.Close()

	static, err := webassets.Static()
	if err != nil {
		return fmt.Errorf("load the web files: %w", err)
	}
	mux := http.NewServeMux()
	// No method in the pattern: "GET /" would clash with the "/api/" catch-all
	// (webassets.Static refuses other methods itself).
	mux.Handle("/", static)
	// Every /api route except the login checks the session and the role
	// (internal/web/server.go).
	app := web.NewServer(db, *dataDir)
	app.Version = Version
	app.Routes(mux)

	if n, err := store.CountUsers(db); err == nil && n == 0 {
		slog.Warn("there are no users yet, so nobody can log in. Create the first admin with: sudo sh start.sh admin  (or: factory-node user create --admin NAME)")
	}

	// Listen before saying so, so "address already in use" is the error, not a
	// log line that claims success.
	ln, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           web.Secure(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}

	slog.Info("factory-node started", "version", Version, "listen", *listen, "data", *dataDir)
	if !loopback {
		slog.Warn("listening on an address other than this machine's own: the connection is not encrypted, so passwords and sessions would cross the network in clear text, " +
			"and the session cookie is marked Secure, so a browser will not keep it over plain HTTP. " +
			"Keep 127.0.0.1 and put Caddy in front (docs/deploy.md)")
	}

	failed := make(chan error, 1)
	go func() { failed <- srv.Serve(ln) }()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	select {
	case err := <-failed:
		return fmt.Errorf("server stopped: %w", err)
	case <-stop:
	}

	slog.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return srv.Shutdown(ctx)
}
