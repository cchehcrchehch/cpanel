package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"cpanel/internal/agent"
	"cpanel/internal/auth"
	"cpanel/internal/config"
	"cpanel/internal/core"
	"cpanel/internal/store"
	"cpanel/internal/version"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "cpanel:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cmd := "serve"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		cmd = args[0]
		args = args[1:]
	}
	switch cmd {
	case "version", "--version", "-v":
		fmt.Printf("%s %s\n", version.Name, version.Version)
		return nil
	case "serve":
		return cmdServe(args)
	case "agent":
		return cmdAgent(args)
	case "user-info":
		return cmdUserInfo(args)
	case "reset-password":
		return cmdResetPassword(args)
	case "hashpw":
		return cmdHashpw(args)
	case "help", "-h", "--help":
		usage()
		return nil
	default:
		usage()
		return fmt.Errorf("unknown command %q", cmd)
	}
}

func usage() {
	fmt.Printf(`%s %s — server management panel (Go stdlib only)

Usage:
  cpanel [serve] [--data DIR] [--addr ADDR] [--home DIR]
  cpanel agent   [--data DIR] [--addr ADDR] [--token TOKEN]
  cpanel version
  cpanel user-info [--data DIR]
  cpanel reset-password [--data DIR] [--name admin] [--password PASS] [--force]
  cpanel hashpw [--password PASS]

Environment:
  CPANEL_HOME        base directory (default /opt/cpanel)
  CPANEL_DATA        data directory (default $CPANEL_HOME/data)
  CPANEL_ADDR        listen address (default 127.0.0.1:9999)
  CPANEL_SOCKET      agent unix socket (default $CPANEL_DATA/agent.sock)
  CPANEL_FILE_ROOTS  colon-separated file manager roots (default /)
`, version.Name, version.Version)
}

type commonFlags struct {
	home string
	data string
	addr string
}

func bindCommon(fs *flag.FlagSet, cf *commonFlags) {
	fs.StringVar(&cf.home, "home", "", "base directory (or CPANEL_HOME)")
	fs.StringVar(&cf.data, "data", "", "data directory (or CPANEL_DATA)")
	fs.StringVar(&cf.addr, "addr", "", "listen address")
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	var cf commonFlags
	bindCommon(fs, &cf)
	externalAgent := fs.Bool("external-agent", false, "do not start the embedded agent")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := config.Load(cf.home, cf.data, cf.addr)
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	coreStore, err := store.Open(filepath.Join(cfg.DataDir, "core.json"))
	if err != nil {
		return fmt.Errorf("open core store: %w", err)
	}
	agentStore, err := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	if err != nil {
		return fmt.Errorf("open agent store: %w", err)
	}
	c, err := core.New(cfg, coreStore)
	if err != nil {
		return err
	}
	ag := agent.New(cfg, agentStore)

	var agentLn net.Listener
	var agentSrv *http.Server
	if !*externalAgent {
		_ = os.MkdirAll(filepath.Dir(cfg.SocketPath), 0700)
		_ = os.Remove(cfg.SocketPath)
		agentLn, err = net.Listen("unix", cfg.SocketPath)
		if err != nil {
			return fmt.Errorf("listen agent socket: %w", err)
		}
		if err := os.Chmod(cfg.SocketPath, 0600); err != nil {
			return fmt.Errorf("chmod agent socket: %w", err)
		}
		agentSrv = &http.Server{Handler: ag.Handler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := agentSrv.Serve(agentLn); err != nil && err != http.ErrServerClosed {
				log.Printf("agent server stopped: %v", err)
			}
		}()
	}

	server := &http.Server{
		Addr:              cfg.Addr,
		Handler:           c.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      0, // WebSocket terminals and streaming downloads
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("%s %s listening on http://%s (data %s)", version.Name, version.Version, cfg.Addr, cfg.DataDir)
		if pass := c.InitialPassword(); pass != "" {
			log.Printf("initial login: user=%s password=%s (see %s/initial-password.txt)", c.AdminName(), pass, cfg.DataDir)
		}
		if entrance := c.InitialEntrance(); entrance != "" {
			log.Printf("security entrance configured; open http://%s/%s", cfg.Addr, entrance)
		}
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case s := <-sig:
		log.Printf("received %s, shutting down", s)
	case err := <-errCh:
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
	if agentSrv != nil {
		_ = agentSrv.Shutdown(ctx)
		_ = os.Remove(cfg.SocketPath)
	}
	ag.Close()
	return nil
}

func cmdAgent(args []string) error {
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	var cf commonFlags
	bindCommon(fs, &cf)
	token := fs.String("token", os.Getenv("CPANEL_AGENT_TOKEN"), "shared token required in X-CPanel-Agent-Token")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := config.Load(cf.home, cf.data, cf.addr)
	if cfg.Addr == "" || cfg.Addr == "127.0.0.1:9999" {
		cfg.Addr = "127.0.0.1:8099"
	}
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "agent.json"))
	if err != nil {
		return err
	}
	ag := agent.New(cfg, st)
	defer ag.Close()
	handler := ag.Handler()
	if *token != "" {
		handler = requireAgentToken(*token, handler)
	}
	server := &http.Server{Addr: cfg.Addr, Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		log.Printf("cPanel agent listening on http://%s", cfg.Addr)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	select {
	case <-sig:
	case err := <-errCh:
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return server.Shutdown(ctx)
}

func requireAgentToken(token string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth.ConstantTimeEqual(r.Header.Get("X-CPanel-Agent-Token"), token) {
			next.ServeHTTP(w, r)
			return
		}
		http.Error(w, "invalid agent token", http.StatusUnauthorized)
	})
}

func cmdUserInfo(args []string) error {
	fs := flag.NewFlagSet("user-info", flag.ContinueOnError)
	var cf commonFlags
	bindCommon(fs, &cf)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := config.Load(cf.home, cf.data, cf.addr)
	fmt.Printf("Panel:      %s %s\n", version.Name, version.Version)
	fmt.Printf("Address:    http://%s\n", cfg.Addr)
	fmt.Printf("Data dir:   %s\n", cfg.DataDir)
	fmt.Printf("Agent sock: %s\n", cfg.SocketPath)
	fmt.Printf("Admin user: admin\n")
	if b, err := os.ReadFile(filepath.Join(cfg.DataDir, "initial-password.txt")); err == nil {
		parts := strings.SplitN(strings.TrimSpace(string(b)), " ", 2)
		if len(parts) == 2 {
			fmt.Printf("Initial password (not yet changed): %s\n", parts[1])
			return nil
		}
	}
	fmt.Printf("Initial password: (already changed; use `cpanel reset-password` to set a new one)\n")
	return nil
}

func cmdResetPassword(args []string) error {
	fs := flag.NewFlagSet("reset-password", flag.ContinueOnError)
	var cf commonFlags
	bindCommon(fs, &cf)
	name := fs.String("name", "admin", "user name")
	password := fs.String("password", "", "new password (random if empty)")
	force := fs.Bool("force", false, "allow weak password (bypass policy)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := config.Load(cf.home, cf.data, cf.addr)
	if err := cfg.EnsureDirs(); err != nil {
		return err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "core.json"))
	if err != nil {
		return err
	}
	c, err := core.New(cfg, st)
	if err != nil {
		return err
	}
	pw := *password
	if pw == "" {
		pw = auth.RandomPassword()
	}
	if *force {
		if err := c.ResetPasswordForce(*name, pw); err != nil {
			return err
		}
	} else if err := c.ResetPassword(*name, pw); err != nil {
		return err
	}
	fmt.Printf("Password for %s updated.\nNew password: %s\n", *name, pw)
	return nil
}

func cmdHashpw(args []string) error {
	fs := flag.NewFlagSet("hashpw", flag.ContinueOnError)
	password := fs.String("password", "", "password to hash (reads stdin if empty)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	pw := *password
	if pw == "" {
		fmt.Fprint(os.Stderr, "Password: ")
		if fi, _ := os.Stdin.Stat(); fi != nil && fi.Mode()&os.ModeCharDevice != 0 {
			// Best-effort hidden input without external dependencies.
			if raw, err := readLine(); err == nil {
				pw = raw
			}
		} else {
			if raw, err := readLine(); err == nil {
				pw = raw
			}
		}
		fmt.Fprintln(os.Stderr)
	}
	if err := auth.CheckPasswordPolicy(pw); err != nil {
		return err
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		return err
	}
	fmt.Println(hash)
	return nil
}

func readLine() (string, error) {
	r := bufio.NewReader(os.Stdin)
	line, err := r.ReadString('\n')
	return strings.TrimRight(line, "\r\n"), err
}
