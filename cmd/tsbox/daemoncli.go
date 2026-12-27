package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/rif223/tsbox"
	"github.com/rif223/tsbox/client"
	"github.com/rif223/tsbox/internal/daemon"
)

// defaultIdle is the idle time after which an autostarted daemon exits.
const defaultIdle = 5 * time.Minute

// daemonCmd: tsbox daemon [--system] [--socket] [--idle] (tsboxd), tsbox daemon stop [-f].
func daemonCmd(args []string) int {
	if len(args) > 0 && args[0] == "stop" {
		return daemonStop(args[1:])
	}
	if len(args) > 0 && args[0] == "start" {
		return daemonStart(args[1:])
	}
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	system := fs.Bool("system", false, "system daemon (Linux; as the user tsbox of \"tsbox setup\" or root): socket "+client.SystemSocket+" for the group --group, state "+tsbox.SystemStateDir)
	socket := fs.String("socket", "", "path of the socket (default: system or user socket)")
	group := fs.String("group", "tsbox", "group with access to the system socket (corresponds to the docker group)")
	allowDev := fs.Bool("allow-dev-driver", false, "system daemon: allow the dev driver (its boxes run as root WITHOUT isolation)")
	allowRT := fs.String("allow-runtime", os.Getenv("TSBOX_ALLOW_RUNTIME"), "JavaScript runtimes boxes may choose with --runtime, e.g. v8,quickjs or v8,quickjs,deno (deno only on images with Deno) (default: TSBOX_ALLOW_RUNTIME; empty = only the image's default runtime, no choice). The platform is only as strong as the weakest allowed runtime")
	defaultRT := fs.String("default-runtime", os.Getenv("TSBOX_DEFAULT_RUNTIME"), "runtime of boxes without --runtime (default: TSBOX_DEFAULT_RUNTIME, else the first of --allow-runtime)")
	var tenantRT multi
	fs.Var(&tenantRT, "tenant-runtime", "runtimes of a tenant (label --tenant-label): tenant=rt[+rt...], * = tenants without an own rule (repeatable), e.g. --tenant-runtime a=quickjs --tenant-runtime '*=quickjs+v8'")
	idle := fs.Duration("idle", 0, "exit after this much idle time (0 = never)")
	auto := fs.Bool("autostarted", false, "started by the CLI (internal)")
	fcJailer := fs.String("fc-jailer", "", "firecracker: the jailer every VMM runs under (path, 1 = jailer from PATH, 0 = without jailer; default: TSBOX_FC_JAILER, else jailer from PATH if present)")
	fcKernel := fs.String("fc-kernel", "", "guest kernel of the firecracker driver (default: TSBOX_FC_KERNEL or "+tsbox.DefaultFirecrackerKernel+")")
	rootfs := fs.String("rootfs", "", "rootfs for gVisor (profile default; default: TSBOX_ROOTFS)")
	profiles := fs.String("profiles", "", "directory of named profiles (default: TSBOX_PROFILES or /var/lib/tsbox/profiles)")
	platform := fs.String("platform", "", "gVisor platform: systrap | kvm (default: TSBOX_PLATFORM, else systrap, or kvm where systrap cannot start a sandbox)")
	oomAdj := fs.Int("oom-score-adj", tsbox.DefaultOOMScoreAdj, "oom_score_adj of the box processes (Linux; 0 = unchanged)")
	tenantLabel := fs.String("tenant-label", os.Getenv("TSBOX_TENANT_LABEL"), "label that groups boxes into tenants for --tenant-quota (default: TSBOX_TENANT_LABEL)")
	tenantQuota := fs.String("tenant-quota", os.Getenv("TSBOX_TENANT_QUOTA"), "quota per tenant, e.g. boxes=10,memory=2Gi,cpu=4,pids=1024 (default: TSBOX_TENANT_QUOTA)")
	metricsAddr := fs.String("metrics-addr", os.Getenv("TSBOX_METRICS_ADDR"), "also serve GET /metrics (Prometheus, read-only) on this TCP address, e.g. 127.0.0.1:9464 (default: TSBOX_METRICS_ADDR)")
	httpListen := fs.String("http-listen", "", "same as --gateway: the HTTP address for exposed boxes and tsbox.json \"http\" routes (hosts, path prefixes)")
	httpTenantRate := fs.String("http-tenant-rate", "", "gateway requests per tenant (label --tenant-label), e.g. 100/s (burst: 2 s worth)")
	var tenantHosts multi
	fs.Var(&tenantHosts, "tenant-http-host", "hosts a tenant's boxes may claim: tenant=pattern[+pattern...], * = default rule, e.g. a=*.a.example+a.example (repeatable)")
	httpMaxConns := fs.Int("http-max-conns", 1024, "open connections of the gateway at most")
	httpMaxConnsIP := fs.Int("http-max-conns-per-ip", 64, "open connections of the gateway per client address at most")
	httpHeaderTimeout := fs.Duration("http-header-timeout", 5*time.Second, "time a client has for the request headers (Slowloris)")
	snapStart := fs.String("snapshot-start", os.Getenv("TSBOX_SNAPSHOT_START"), "start boxes of these drivers from a snapshot of a prewarmed, empty box: firecracker (needs the jailer; docs/snapshots.md; default: TSBOX_SNAPSHOT_START, off)")
	wsPerIP := fs.Int("ws-max-conns-per-ip", 32, "open WebSockets per client address at most (0 = no limit)")
	var wsTenant multi
	fs.Var(&wsTenant, "ws-tenant-conns", "open WebSockets of a tenant at most (its plan): tenant=N, * = default, e.g. *=200 (repeatable)")
	httpMaxHeader := fs.Int("http-max-header", 16<<10, "bytes of request line and headers at most")
	gateway := fs.String("gateway", os.Getenv("TSBOX_GATEWAY"), "the one address for incoming HTTP: exposed boxes answer at /<box>/, e.g. 0.0.0.0:8080 (default: TSBOX_GATEWAY; off without it)")
	usageFor(fs, "daemon [flags] | daemon stop [-f]   (tsboxd: local API for ps, logs, stats, ...)")
	if _, ok := parsePos(fs, args, 0, 0); !ok {
		return 2
	}
	if runtime.GOOS == "windows" && *socket != "" && !strings.HasPrefix(*socket, `\\.\pipe\`) {
		fmt.Fprintf(os.Stderr, "tsbox daemon: --socket %s: on Windows a named pipe is expected, e.g. \\\\.\\pipe\\tsboxd-test\n", *socket)
		return 2
	}
	switch *platform {
	case "", "systrap", "kvm":
	default:
		fmt.Fprintf(os.Stderr, "tsbox daemon: --platform %q: allowed are systrap and kvm\n", *platform)
		return 2
	}
	if *system && runtime.GOOS != "linux" {
		fmt.Fprintln(os.Stderr, "tsbox daemon: --system exists only on Linux")
		return 2
	}
	state := tsbox.DefaultStateDir()
	if *system && os.Getenv("TSBOX_STATE") == "" {
		// Also without root (the systemd unit runs tsboxd as the user tsbox): never the user's state.
		state = tsbox.SystemStateDir
	}
	cfg := daemon.Config{StateDir: state, Socket: *socket, System: *system, AllowDevDriver: *allowDev, Group: *group,
		Idle: *idle, Autostarted: *auto,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))}
	if cfg.Socket == "" {
		if *system {
			cfg.Socket = client.SystemSocket
		} else {
			cfg.Socket = client.UserSocket(cfg.StateDir)
		}
	}
	if v := os.Getenv("TSBOX_DRIVER"); v != "" {
		cfg.Logger.Warn("TSBOX_DRIVER is ignored: there is no default driver, every box names its own", "value", v)
	}
	if *rootfs != "" {
		cfg.Engine = append(cfg.Engine, tsbox.WithRootFS(*rootfs))
	}
	if *profiles != "" {
		cfg.Engine = append(cfg.Engine, tsbox.WithProfilesDir(*profiles))
	}
	cfg.Engine = append(cfg.Engine, tsbox.WithOOMScoreAdj(*oomAdj))
	if *platform != "" {
		cfg.Engine = append(cfg.Engine, tsbox.WithGVisorPlatform(*platform))
	}
	if *fcKernel != "" {
		cfg.Engine = append(cfg.Engine, tsbox.WithFirecrackerKernel(*fcKernel))
	}
	if *fcJailer != "" {
		if *fcJailer == "1" {
			*fcJailer = "jailer"
		}
		cfg.Engine = append(cfg.Engine, tsbox.WithFirecrackerJailer(*fcJailer))
	}
	if (*tenantLabel == "") != (*tenantQuota == "") {
		fmt.Fprintln(os.Stderr, "tsbox daemon: --tenant-label and --tenant-quota only work together")
		return 2
	}
	if *tenantQuota != "" {
		q, err := tsbox.ParseQuota(*tenantQuota)
		if err != nil {
			fmt.Fprintln(os.Stderr, "tsbox daemon: --tenant-quota:", err)
			return 2
		}
		cfg.Engine = append(cfg.Engine, tsbox.WithTenantQuotas(*tenantLabel, func(string) tsbox.Quota { return q }))
	}
	if opts, err := runtimeOptions(*allowRT, *defaultRT, *tenantLabel, tenantRT); err != nil {
		fmt.Fprintln(os.Stderr, "tsbox daemon:", err)
		return 2
	} else {
		cfg.Engine = append(cfg.Engine, opts...)
	}
	cfg.MetricsAddr = *metricsAddr
	if *httpListen != "" {
		*gateway = *httpListen
	}
	cfg.GatewayMaxConns, cfg.GatewayMaxConnsPerIP, cfg.GatewayHeaderTimeout, cfg.GatewayMaxHeader = *httpMaxConns, *httpMaxConnsIP, *httpHeaderTimeout, *httpMaxHeader
	if *snapStart != "" {
		for _, d := range strings.Split(*snapStart, ",") {
			if d != "firecracker" {
				// gVisor restores were measured barely faster than cold starts (docs/snapshots.md)
				fmt.Fprintf(os.Stderr, "tsbox daemon: --snapshot-start %q: only firecracker supports snapshot starts\n", d)
				return 2
			}
		}
		cfg.Engine = append(cfg.Engine, tsbox.WithSnapshotStart(strings.Split(*snapStart, ",")...))
	}
	if opts, err := wsOptions(*wsPerIP, *tenantLabel, wsTenant); err != nil {
		fmt.Fprintln(os.Stderr, "tsbox daemon:", err)
		return 2
	} else {
		cfg.Engine = append(cfg.Engine, opts...)
	}
	if opts, err := triggerOptions(*httpTenantRate, *tenantLabel, tenantHosts); err != nil {
		fmt.Fprintln(os.Stderr, "tsbox daemon:", err)
		return 2
	} else {
		cfg.Engine = append(cfg.Engine, opts...)
	}
	if *gateway != "" {
		if _, _, err := net.SplitHostPort(*gateway); err != nil {
			fmt.Fprintf(os.Stderr, "tsbox daemon: --gateway %q: an address such as 0.0.0.0:8080\n", *gateway)
			return 2
		}
		cfg.Gateway = *gateway
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := daemon.Run(ctx, cfg); err != nil {
		fmt.Fprintln(os.Stderr, "tsboxd:", err)
		return 1
	}
	return 0
}

// connect connects to the daemon and starts a user daemon if needed (except with TSBOX_NO_AUTOSTART=1 or
// TSBOX_HOST).
func connect(ctx context.Context) (*client.Client, client.Info, error) {
	hosts := client.Hosts()
	var hint string
	for _, h := range hosts {
		c, err := client.New(h)
		if err != nil {
			return nil, client.Info{}, err
		}
		info, err := ping(ctx, c)
		if err == nil {
			if info.Autostarted && info.Build != daemon.BuildID() && info.Running == 0 && autostartAllowed() {
				// Older or newer binary without running boxes: replace it.
				_ = c.Shutdown(ctx)
				c.Close()
				waitGone(ctx, c)
				break
			}
			if info.API != client.APIVersion {
				c.Close()
				return nil, info, fmt.Errorf("tsboxd speaks API v%d, this CLI v%d (restart tsboxd)", info.API, client.APIVersion)
			}
			return c, info, nil
		}
		c.Close()
		if errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.EACCES) {
			hint = fmt.Sprintf(" (%s: permission denied - member of the group tsbox?)", h)
		}
	}
	if !autostartAllowed() {
		start := `"tsbox daemon"`
		if runtime.GOOS == "linux" {
			start += ` or "systemctl start tsboxd"`
		}
		return nil, client.Info{}, fmt.Errorf("tsboxd not reachable%s. Start it with %s (autostart is off)", hint, start)
	}
	// A daemon set up with "tsbox setup" is the daemon of this state: starting a second one here would put boxes
	// where nobody looks for them.
	// On Windows the logon entry only runs "tsbox daemon start" for the same state, so the CLI does exactly
	// that (a permanent daemon); systemd and launchd own their daemon, the CLI must not start another.
	if s := detectService(); serviceBlocksAutostart(s) {
		if serviceManagesProcess {
			return nil, client.Info{}, notRunningError(s, hint)
		}
		return startDaemon(ctx, hosts[len(hosts)-1], true)
	}
	return startDaemon(ctx, hosts[len(hosts)-1], false)
}

// startDaemon starts a user daemon in the background and waits until it answers. service: permanent (no idle
// exit, not replaced by another CLI version), as "tsbox daemon start" and the logon entry start it.
func startDaemon(ctx context.Context, host string, service bool) (*client.Client, client.Info, error) {
	sock, _ := client.SocketPath(host)
	logPath := filepath.Join(tsbox.DefaultStateDir(), "tsboxd.log")
	var logStart int64
	if st, err := os.Stat(logPath); err == nil {
		logStart = st.Size()
	}
	exited, err := spawnDaemon(sock, service)
	if err != nil {
		return nil, client.Info{}, fmt.Errorf("starting tsboxd: %w", err)
	}
	c, _ := client.New(host)
	deadline := time.Now().Add(60 * time.Second) // an ending predecessor holds the state for up to 40 s
	for {
		info, err := ping(ctx, c)
		if err == nil {
			return c, info, nil
		}
		select {
		case <-exited: // the daemon ended without answering: show why
			if msg := lastLogLine(logPath, logStart); msg != "" {
				return nil, client.Info{}, errors.New(msg)
			}
			return nil, client.Info{}, fmt.Errorf("tsboxd ended right after the start; see %s", logPath)
		default:
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return nil, client.Info{}, fmt.Errorf("tsboxd does not answer (%v); see %s", err, logPath)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// lastLogLine returns the last non-empty line written to the log after offset (the error of a daemon that
// could not start, e.g. "tsboxd: gvisor: runsc not found ...").
func lastLogLine(path string, offset int64) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	if int64(len(b)) < offset { // truncated at the start (log above 10 MiB)
		offset = 0
	}
	lines := strings.Split(strings.TrimSpace(string(b[offset:])), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// daemonStart: tsbox daemon start starts the user daemon in the background without idle exit (Windows starts
// it like this at logon after "tsbox setup"). On Linux the system daemon belongs to systemd.
func daemonStart(args []string) int {
	fs := flag.NewFlagSet("daemon start", flag.ContinueOnError)
	usageFor(fs, "daemon start")
	if _, ok := parsePos(fs, args, 0, 0); !ok {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	hosts := client.Hosts()
	for _, h := range hosts {
		c, err := client.New(h)
		if err != nil {
			continue
		}
		info, err := ping(ctx, c)
		if err != nil {
			c.Close()
			continue
		}
		if !info.Autostarted || info.Running > 0 {
			c.Close()
			fmt.Printf("tsboxd is running (PID %d, %s daemon)\n", info.PID, info.Mode)
			return 0
		}
		// An autostarted daemon would end when idle: replace it with a permanent one.
		_ = c.Shutdown(ctx)
		waitGone(ctx, c)
		c.Close()
	}
	if s := detectService(); serviceManagesProcess && serviceBlocksAutostart(s) {
		fmt.Fprintf(os.Stderr, "tsbox: tsboxd is managed by the %s: %s\n", s.What, s.Start)
		return 1
	}
	c, info, err := startDaemon(ctx, hosts[len(hosts)-1], true)
	if err != nil {
		fmt.Fprintln(os.Stderr, "tsbox:", err)
		return 1
	}
	c.Close()
	fmt.Printf("tsboxd started (PID %d)\n", info.PID)
	return 0
}

// daemonStop: tsbox daemon stop [-f] ends the user daemon (the system daemon belongs to systemd).
func daemonStop(args []string) int {
	fs := flag.NewFlagSet("daemon stop", flag.ContinueOnError)
	force := fs.Bool("f", false, "also with running boxes (they are stopped)")
	usageFor(fs, "daemon stop [-f]")
	if _, ok := parsePos(fs, args, 0, 0); !ok {
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, h := range client.Hosts() {
		c, err := client.New(h)
		if err != nil {
			continue
		}
		info, err := ping(ctx, c)
		if err != nil {
			c.Close()
			continue
		}
		defer c.Close()
		if info.Mode == "system" {
			fmt.Fprintln(os.Stderr, "tsbox: the system daemon is managed by systemd: systemctl stop tsboxd")
			return 1
		}
		if info.Running > 0 && !*force {
			fmt.Fprintf(os.Stderr, "tsbox: %d box(es) running; stop them first or use \"tsbox daemon stop -f\"\n", info.Running)
			return 1
		}
		if err := c.Shutdown(ctx); err != nil {
			fmt.Fprintln(os.Stderr, "tsbox:", err)
			return 1
		}
		waitGone(ctx, c)
		fmt.Printf("tsboxd stopped (PID %d)\n", info.PID)
		return 0
	}
	fmt.Println("tsboxd is not running")
	return 0
}

func autostartAllowed() bool {
	return os.Getenv("TSBOX_NO_AUTOSTART") != "1" && os.Getenv("TSBOX_HOST") == ""
}

func ping(ctx context.Context, c *client.Client) (client.Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.Info(ctx)
}

func waitGone(ctx context.Context, c *client.Client) {
	for i := 0; i < 100; i++ {
		if _, err := ping(ctx, c); err != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// spawnDaemon starts "tsbox daemon --autostarted" detached; output to <state>/tsboxd.log. The channel is
// closed when the daemon process ends (only relevant while the CLI waits for it).
func spawnDaemon(sock string, service bool) (<-chan struct{}, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	state := tsbox.DefaultStateDir()
	if err := os.MkdirAll(state, 0o755); err != nil {
		return nil, err
	}
	logPath := filepath.Join(state, "tsboxd.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if st, err := os.Stat(logPath); err == nil && st.Size() > 10<<20 {
		flags |= os.O_TRUNC
	}
	lf, err := os.OpenFile(logPath, flags, 0o600)
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	idle := defaultIdle
	if v := os.Getenv("TSBOX_IDLE"); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			idle = d
		}
	}
	args := []string{"daemon", "--autostarted", "--idle", idle.String(), "--socket", sock}
	if service {
		args = []string{"daemon", "--idle", "0", "--socket", sock}
	}
	cmd, err := startDetached(func() *exec.Cmd {
		cmd := exec.Command(exe, args...)
		cmd.Stdout, cmd.Stderr = lf, lf
		cmd.Dir = state
		return cmd
	})
	if err != nil {
		return nil, err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()
	return exited, nil
}

// releaseSDK asks every reachable tsboxd (without starting one) to end the provider processes of an installed
// SDK, so that sdk add/rm can replace or remove its files. A running box that uses the SDK stops the command.
func releaseSDK(name string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	for _, h := range client.Hosts() {
		c, err := client.New(h)
		if err != nil {
			continue
		}
		if _, err := ping(ctx, c); err == nil {
			var ae *client.Error
			if err := c.ReleaseSDK(ctx, name); errors.As(err, &ae) && ae.Code == "in_use" {
				c.Close()
				return fmt.Errorf("%s (stop them first)", ae.Message)
			}
		}
		c.Close()
	}
	return nil
}
