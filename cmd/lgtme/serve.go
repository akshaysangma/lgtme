package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/akshaysangma/lgtme/internal/app"
	"github.com/akshaysangma/lgtme/internal/bridge"
	"github.com/akshaysangma/lgtme/internal/buildinfo"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/httpapi"
	"github.com/akshaysangma/lgtme/internal/paths"
	"github.com/akshaysangma/lgtme/internal/store"
	"github.com/akshaysangma/lgtme/internal/workspace"
	"github.com/akshaysangma/lgtme/web"
)

type serverInfo struct {
	Port    int    `json:"port"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

func secret() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func writePrivate(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

const maxLogSize = 10 << 20

// newLogger logs to lgtme.log (rotated to lgtme.log.1 at start once it's
// over 10 MB), and also to the terminal when there is one.
func newLogger(l paths.Layout, verbose bool) (*slog.Logger, func(), error) {
	path := filepath.Join(l.Logs(), "lgtme.log")
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLogSize {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600) // #nosec G304 -- log file under LGTMe's data folder
	if err != nil {
		return nil, nil, err
	}
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	var w io.Writer = f
	if isTerminal(os.Stderr) {
		w = io.MultiWriter(f, os.Stderr)
	}
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level})), func() { f.Close() }, nil
}

func runServe(ctx context.Context, args []string) int {
	fl := flag.NewFlagSet("serve", flag.ContinueOnError)
	port := fl.Int("port", envInt("LGTME_PORT", 47823), "port on 127.0.0.1 (0 = any free port)")
	verbose := fl.Bool("v", false, "debug logging")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	l, err := paths.Default()
	if err != nil {
		return fail(err)
	}
	if err := l.Ensure(); err != nil {
		return fail(err)
	}
	unlock, err := lockServer(l)
	if err != nil {
		return fail(err)
	}
	defer unlock()
	log, closeLog, err := newLogger(l, *verbose)
	if err != nil {
		return fail(err)
	}
	defer closeLog()

	token, src, err := github.ResolveToken(ctx)
	if err != nil {
		return fail(err)
	}
	log.Info("github token", "source", src)
	st, err := store.Open(l.DB())
	if err != nil {
		return fail(err)
	}
	defer st.Close()

	exe, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	bridgeToken := secret()
	if err := writePrivate(l.BridgeToken(), []byte(bridgeToken)); err != nil {
		return fail(err)
	}
	cliToken := secret()
	if err := writePrivate(l.CLIToken(), []byte(cliToken)); err != nil {
		return fail(err)
	}
	cwd, _ := os.Getwd()
	gh := github.New(token)
	harness, harnesses, fixed, err := newHarnesses(log)
	if err != nil {
		return fail(err)
	}
	log.Info("agent", "name", harness.Name(), "fixed", fixed)
	a, err := app.New(ctx, app.Config{
		Store:      st,
		GitHub:     gh,
		Workspace:  &workspace.Workspace{Layout: l, Token: func() string { return token }, Log: log},
		Harness:    harness,
		Harnesses:  harnesses,
		AgentFixed: fixed,
		Model:      os.Getenv("LGTME_AGENT_MODEL"),
		LaunchDir:  cwd,
		BridgeCommand: func(session string) []string {
			return []string{exe, "mcp-bridge", "--socket", l.BridgeSocket(), "--token-file", l.BridgeToken(), "--session", session}
		},
		Log: log,
	})
	if err != nil {
		return fail(err)
	}
	defer a.Close()

	bctx, bcancel := context.WithCancel(ctx)
	defer bcancel()
	go func() {
		if err := bridge.Serve(bctx, l.BridgeSocket(), bridgeToken, a.Bridge()); err != nil {
			log.Error("bridge", "err", err)
		}
	}()

	static, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return fail(err)
	}
	srv := &httpapi.Server{App: a, Static: static, Log: log, CLIToken: cliToken}
	ln, err := srv.Listen(*port)
	if err != nil && *port != 0 {
		ln, err = srv.Listen(0)
	}
	if err != nil {
		return fail(err)
	}
	info, _ := json.Marshal(serverInfo{Port: srv.Port(), PID: os.Getpid(), Version: buildinfo.Version})
	if err := writePrivate(l.ServerInfo(), info); err != nil {
		return fail(err)
	}
	defer os.Remove(l.ServerInfo())
	log.Info("listening", "url", fmt.Sprintf("http://127.0.0.1:%d", srv.Port()), "version", buildinfo.Version)
	fmt.Fprintf(os.Stderr, "LGTMe is running at http://127.0.0.1:%d (open it with: lgtme open)\n", srv.Port())
	sctx, stop := signalContext(ctx)
	defer stop()
	if err := srv.Serve(sctx, ln); err != nil {
		return fail(err)
	}
	return 0
}

func signalContext(ctx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(ctx)
	ch := make(chan os.Signal, 1)
	signalNotify(ch)
	go func() {
		select {
		case <-ch:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

// lockServer makes sure only one `lgtme serve` runs per data folder.
func lockServer(l paths.Layout) (func(), error) {
	f, err := os.OpenFile(filepath.Join(l.State(), "server.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, errors.New("LGTMe is already running; use `lgtme open` (or `lgtme open owner/repo#N`) to open it")
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(name)); err == nil {
		return v
	}
	return def
}

// ---- lgtme open

func runOpen(ctx context.Context, args []string) int {
	fl := flag.NewFlagSet("open", flag.ContinueOnError)
	noBrowser := fl.Bool("no-browser", os.Getenv("LGTME_NO_BROWSER") == "1", "print the URL instead of opening a browser")
	fl.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: lgtme open [owner/repo#N | https://github.com/owner/repo/pull/N]")
		fmt.Fprintln(os.Stderr, "Without a PR, opens LGTMe's home page: PRs waiting for your review, yours, and recent ones.")
		fl.PrintDefaults()
	}
	if err := fl.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fl.NArg() > 1 {
		fl.Usage()
		return 2
	}
	var ref *github.PRRef
	if fl.NArg() == 1 {
		r, err := github.ParsePRInput(fl.Arg(0))
		if err != nil {
			return fail(err)
		}
		ref = &r
	}
	l, err := paths.Default()
	if err != nil {
		return fail(err)
	}
	if err := l.Ensure(); err != nil {
		return fail(err)
	}
	info, err := ensureServer(ctx, l)
	if err != nil {
		return fail(err)
	}
	cwd, _ := os.Getwd()
	pr, what := "", "LGTMe"
	if ref != nil {
		pr, what = ref.String(), ref.String()
	}
	key, err := browserKey(ctx, l, info.Port, cwd, pr)
	if err != nil {
		return fail(err)
	}
	url := openURL(info.Port, key, ref)
	if *noBrowser {
		fmt.Println(url)
		return 0
	}
	if err := openBrowser(url); err != nil {
		fmt.Fprintf(os.Stderr, "Couldn't open a browser (%v). Open this link:\n%s\n", err, url)
		return 0
	}
	fmt.Fprintf(os.Stderr, "Opened %s in your browser.\n", what)
	return 0
}

// openURL is the one-time link `lgtme open` opens: the home page, or a PR.
func openURL(port int, key string, ref *github.PRRef) string {
	url := fmt.Sprintf("http://127.0.0.1:%d/#k=%s", port, key)
	if ref != nil {
		url += fmt.Sprintf("&pr=%s/%s/%d", strings.ToLower(ref.Owner), strings.ToLower(ref.Repo), ref.Number)
	}
	return url
}

func healthy(ctx context.Context, port int) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/api/health", port), nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func readServerInfo(l paths.Layout) (*serverInfo, error) {
	b, err := os.ReadFile(l.ServerInfo())
	if err != nil {
		return nil, err
	}
	var si serverInfo
	if err := json.Unmarshal(b, &si); err != nil {
		return nil, err
	}
	return &si, nil
}

// ensureServer returns the running server, starting `lgtme serve` in the background if needed.
func ensureServer(ctx context.Context, l paths.Layout) (*serverInfo, error) {
	if si, err := readServerInfo(l); err == nil && healthy(ctx, si.Port) {
		return si, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	logf, err := os.OpenFile(filepath.Join(l.Logs(), "serve.out"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	defer logf.Close()
	cmd := exec.Command(exe, "serve") // #nosec G204 -- our own executable
	cmd.Stdout, cmd.Stderr = logf, logf
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	_ = cmd.Process.Release()
	fmt.Fprintln(os.Stderr, "Starting LGTMe…")
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
		if si, err := readServerInfo(l); err == nil && healthy(ctx, si.Port) {
			return si, nil
		}
	}
	return nil, fmt.Errorf("LGTMe didn't start; see %s", filepath.Join(l.Logs(), "serve.out"))
}

func browserKey(ctx context.Context, l paths.Layout, port int, launchDir, pr string) (string, error) {
	tok, err := os.ReadFile(l.CLIToken())
	if err != nil {
		return "", err
	}
	body, _ := json.Marshal(map[string]string{"launchDir": launchDir, "pr": pr})
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/cli/key", port), bytes.NewReader(body))
	req.Header.Set("X-LGTMe-CLI-Token", strings.TrimSpace(string(tok)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var out struct {
		Key   string `json:"key"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil {
		return "", err
	}
	if out.Key == "" {
		return "", fmt.Errorf("couldn't get a browser key: %s", out.Error)
	}
	return out.Key, nil
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch {
	case runtime.GOOS == "darwin":
		cmd = exec.Command("open", url) // #nosec G204 -- fixed binary; url is ours
	case isWSL():
		if p, err := exec.LookPath("wslview"); err == nil {
			cmd = exec.Command(p, url) // #nosec G204 -- wslview from PATH; url is ours
		} else {
			cmd = exec.Command("cmd.exe", "/c", "start", "", strings.ReplaceAll(url, "&", "^&")) // #nosec G204 -- fixed binary; url is ours
		}
	default:
		cmd = exec.Command("xdg-open", url) // #nosec G204 -- fixed binary; url is ours
	}
	return cmd.Start()
}

func isWSL() bool {
	b, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}

// ---- lgtme mcp-bridge (started by the agent, not by users)

func runBridge(ctx context.Context, args []string) int {
	fl := flag.NewFlagSet("mcp-bridge", flag.ContinueOnError)
	socket := fl.String("socket", "", "LGTMe bridge socket")
	tokenFile := fl.String("token-file", "", "file containing the bridge token")
	session := fl.String("session", "", "PR session key")
	approve := fl.Bool("approve", false, "serve the approve tool (Claude Code's permission prompt tool)")
	if err := fl.Parse(args); err != nil {
		return 2
	}
	if *socket == "" || *tokenFile == "" || *session == "" {
		fmt.Fprintln(os.Stderr, "mcp-bridge is started by the agent; it needs --socket, --token-file and --session")
		return 2
	}
	if err := bridge.RunMCP(ctx, *socket, *tokenFile, *session, *approve); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "lgtme mcp-bridge:", err)
		return 1
	}
	return 0
}
