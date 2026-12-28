package runner

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/env/ssh"

	durableenv "github.com/vaayne/dex/harness/env"
	"github.com/vaayne/dex/internal/runner/outbound"
)

const (
	defaultPiEnvWorkspaceBase = "~/.dex/agents"
	remoteLoginEnvMarker      = "__DEX_LOGIN_ENV__"
)

var validRemoteEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// piEnvConfig holds stored JSON settings for an SSH execution environment.
type piEnvConfig struct {
	Host         string `json:"host,omitempty"`
	User         string `json:"user,omitempty"`
	Port         *int   `json:"port,omitempty"`
	IdentityFile string `json:"identityFile,omitempty"`
	LoginShell   *bool  `json:"loginShell,omitempty"`
	WorkspaceDir string `json:"workspaceDir,omitempty"`
}

func (c piEnvConfig) loginShellEnabled() bool {
	return c.LoginShell == nil || *c.LoginShell
}

func parsePiEnvConfig(raw string) (piEnvConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		trimmed = "{}"
	}
	var cfg piEnvConfig
	if err := json.Unmarshal([]byte(trimmed), &cfg); err != nil {
		return piEnvConfig{}, fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	cfg.Host = strings.TrimSpace(cfg.Host)
	cfg.User = strings.TrimSpace(cfg.User)
	cfg.IdentityFile = strings.TrimSpace(cfg.IdentityFile)
	cfg.WorkspaceDir = strings.TrimSpace(cfg.WorkspaceDir)
	if cfg.Port != nil {
		cfg.Port = new(*cfg.Port)
	}
	if cfg.LoginShell != nil {
		cfg.LoginShell = new(*cfg.LoginShell)
	}
	return cfg, nil
}

func validatePiEnvConfig(dataDir, envID string, cfg piEnvConfig, sshProgram string) error {
	if cfg.Host == "" {
		return fmt.Errorf("%w: host is required", ErrInvalidConfig)
	}
	if cfg.WorkspaceDir != "" {
		if strings.ContainsAny(cfg.WorkspaceDir, "\x00\r\n") {
			return fmt.Errorf("%w: workspaceDir contains invalid characters", ErrInvalidConfig)
		}
		if cfg.WorkspaceDir != "~" && !strings.HasPrefix(cfg.WorkspaceDir, "~/") && !IsAbsPath(cfg.WorkspaceDir) {
			return fmt.Errorf("%w: workspaceDir must be an absolute path or start with ~", ErrInvalidConfig)
		}
	}
	target := sshTarget(dataDir, envID, cfg, sshProgram)
	if err := target.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidConfig, err)
	}
	return nil
}

func forgetPiEnvHostKey(dataDir, envID string) error {
	if dataDir == "" || envID == "" {
		return nil
	}
	return ssh.ForgetHostKey(sshTarget(dataDir, envID, piEnvConfig{Host: "placeholder"}, ""))
}

func samePiEnvEndpoint(a, b piEnvConfig) bool {
	var portA, portB int
	if a.Port != nil {
		portA = *a.Port
	}
	if b.Port != nil {
		portB = *b.Port
	}
	return a.Host == b.Host && portA == portB
}

func sshTarget(dataDir, envID string, cfg piEnvConfig, sshProgram string) ssh.Target {
	return sshTargetWithKnownHosts(
		filepath.Join(dataDir, "ssh_known_hosts"),
		"dex-pi-env-"+envID,
		cfg,
		sshProgram,
	)
}

func sshTargetWithKnownHosts(knownHostsFile, hostKeyAlias string, cfg piEnvConfig, sshProgram string) ssh.Target {
	target := ssh.Target{
		Host:           cfg.Host,
		Port:           cfg.Port,
		KnownHostsFile: knownHostsFile,
		HostKeyAlias:   hostKeyAlias,
	}
	if cfg.User != "" {
		target.User = new(cfg.User)
	}
	if cfg.IdentityFile != "" {
		target.IdentityFile = new(cfg.IdentityFile)
	}
	if sshProgram != "" {
		target.SSH = new(sshProgram)
	}
	return target
}

type piEnvRuntime struct {
	dataDir    string
	sshProgram string
	buildMu    sync.Mutex

	mu     sync.Mutex
	closed bool
	// conns holds one shared connection for each environment ID. The daemon multiplexes the requests
	// of all leases on it. A connection stays open until its environment changes or dex stops;
	// add an idle close if many environments stay idle.
	conns map[string]*piEnvConn
	// epochs counts explicit retirements of each environment's connection, so a forgotten host
	// key makes the stamps of loaded bots stale although the stored spec did not change.
	epochs map[string]uint64
}

func newPiEnvRuntime(dataDir, sshProgram string) *piEnvRuntime {
	return &piEnvRuntime{dataDir: dataDir, sshProgram: sshProgram, conns: map[string]*piEnvConn{}, epochs: map[string]uint64{}}
}

var errPiEnvClosed = errors.New("execution environment manager is closed")

// piEnvSession is what one SSH connection learned about its remote host.
type piEnvSession struct {
	conn     *outbound.Client
	home     string
	sep      string
	base     string
	loginEnv map[string]string
}

// piEnvConn is the shared connection of one environment. r.mu guards all fields except ready.
type piEnvConn struct {
	key   string
	ready chan struct{} // closed when the dial ends
	err   error
	piEnvSession
	refs int
	// retired connections are no longer in conns; the last lease closes them.
	retired bool
}

func piEnvKey(spec Spec) string {
	return fmt.Sprintf("%d|%s|%s", spec.UpdatedAt, spec.Config, spec.Secret)
}

func (r *piEnvRuntime) normalize(spec Spec) (string, error) {
	cfg, err := parsePiEnvConfig(spec.Config)
	if err != nil {
		return "", err
	}
	if err := validatePiEnvConfig(r.dataDir, cmp.Or(spec.ID, "probe"), cfg, r.sshProgram); err != nil {
		return "", err
	}
	encoded, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func (r *piEnvRuntime) open(ctx context.Context, botID string, spec Spec) (lease, error) {
	c, err := r.acquire(ctx, spec)
	if err != nil {
		return nil, err
	}
	h := &piEnvHandle{rt: r, c: c, id: botID, workspace: remoteBotWorkspace(c.base, c.sep, botID)}
	if err := createRemoteBotWorkspace(ctx, h); err != nil {
		_ = h.Close(context.WithoutCancel(ctx))
		return nil, err
	}
	return h, nil
}

// acquire returns the shared connection of spec's environment with one more lease. The first
// caller dials; concurrent callers wait for that dial.
func (r *piEnvRuntime) acquire(ctx context.Context, spec Spec) (*piEnvConn, error) {
	key := piEnvKey(spec)
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil, errPiEnvClosed
	}
	c := r.conns[spec.ID]
	var stale *outbound.Client
	if c != nil && c.key != key {
		stale = r.retireLocked(spec.ID)
		c = nil
	}
	dial := c == nil
	if dial {
		c = &piEnvConn{key: key, ready: make(chan struct{})}
		r.conns[spec.ID] = c
	}
	c.refs++
	r.mu.Unlock()
	if stale != nil {
		stale.Close()
	}

	if dial {
		session, err := r.dial(ctx, spec)
		var late *outbound.Client
		r.mu.Lock()
		if err == nil && r.closed {
			// close ran during the dial and found no connection to close: close it here and fail every waiter.
			late, session, err = session.conn, piEnvSession{}, errPiEnvClosed
		}
		c.piEnvSession, c.err = session, err
		if err != nil && r.conns[spec.ID] == c {
			// A failed dial is not kept: the next open tries again.
			delete(r.conns, spec.ID)
		}
		r.mu.Unlock()
		close(c.ready)
		if late != nil {
			late.Close()
		}
	}
	select {
	case <-c.ready:
	case <-ctx.Done():
		r.drop(c)
		return nil, ctx.Err()
	}
	r.mu.Lock()
	err := c.err
	r.mu.Unlock()
	if err != nil {
		r.drop(c)
		return nil, err
	}
	return c, nil
}

// drop releases one lease and closes a retired connection after its last lease.
func (r *piEnvRuntime) drop(c *piEnvConn) {
	r.mu.Lock()
	c.refs--
	var conn *outbound.Client
	if c.refs == 0 && c.retired {
		conn = c.conn
	}
	r.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

// retireLocked removes the connection of envID from conns. It returns the connection to close
// now, or nil when leases still use it or its dial has not ended. r.mu must be held.
func (r *piEnvRuntime) retireLocked(envID string) *outbound.Client {
	c := r.conns[envID]
	if c == nil {
		return nil
	}
	delete(r.conns, envID)
	c.retired = true
	if c.refs > 0 {
		return nil
	}
	return c.conn
}

// retire drops the shared connection of envID and advances its epoch, so loaded bots reload.
func (r *piEnvRuntime) retire(envID string) {
	r.mu.Lock()
	conn := r.retireLocked(envID)
	r.epochs[envID]++
	r.mu.Unlock()
	if conn != nil {
		conn.Close()
	}
}

func (r *piEnvRuntime) close() {
	r.mu.Lock()
	r.closed = true
	var conns []*outbound.Client
	for _, c := range r.conns {
		c.retired = true
		if c.conn != nil {
			conns = append(conns, c.conn)
		}
	}
	clear(r.conns)
	r.mu.Unlock()
	for _, conn := range conns {
		conn.Close()
	}
}

// dial connects to spec's host, starts the daemon, and reads the workspace base and the login environment.
func (r *piEnvRuntime) dial(ctx context.Context, spec Spec) (piEnvSession, error) {
	cfg, err := parsePiEnvConfig(spec.Config)
	if err != nil {
		return piEnvSession{}, err
	}
	if err := validatePiEnvConfig(r.dataDir, spec.ID, cfg, r.sshProgram); err != nil {
		return piEnvSession{}, err
	}
	target := sshTarget(r.dataDir, spec.ID, cfg, r.sshProgram)
	remote, err := ssh.Detect(ctx, target, true)
	if err != nil {
		return piEnvSession{}, err
	}
	binary, err := r.resolveDaemon(ctx, remote)
	if err != nil {
		return piEnvSession{}, err
	}
	conn, err := launchSSHEnv(ctx, target, binary)
	if err != nil {
		return piEnvSession{}, err
	}
	detected := conn.Info()
	sep := "/"
	base, err := resolveRemoteWorkspaceBase(detected.Home, sep, cfg.WorkspaceDir)
	if err != nil {
		conn.Close()
		return piEnvSession{}, err
	}
	var loginEnv map[string]string
	if cfg.loginShellEnabled() {
		loginEnv = captureRemoteLoginEnv(ctx, conn, detected.Home)
	}
	return piEnvSession{conn: conn, home: detected.Home, sep: sep, base: base, loginEnv: loginEnv}, nil
}

func (r *piEnvRuntime) probe(ctx context.Context, saved *Spec, spec Spec) (TestResult, error) {
	cfg, err := parsePiEnvConfig(spec.Config)
	if err != nil {
		return TestResult{}, err
	}
	ephemeralKnownHosts := true
	envID := ""
	if saved != nil && saved.Kind == KindSSH && saved.ID != "" {
		if oldCfg, parseErr := parsePiEnvConfig(saved.Config); parseErr == nil && samePiEnvEndpoint(oldCfg, cfg) {
			ephemeralKnownHosts = false
			envID = saved.ID
		}
	}
	probeAlias := cmp.Or(envID, "probe")
	if err := validatePiEnvConfig(r.dataDir, probeAlias, cfg, r.sshProgram); err != nil {
		return TestResult{}, err
	}

	var target ssh.Target
	if ephemeralKnownHosts || envID == "" {
		tmpDir, err := os.MkdirTemp("", "dex-ssh-probe-*")
		if err != nil {
			return TestResult{}, err
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()
		target = sshTargetWithKnownHosts(filepath.Join(tmpDir, "known_hosts"), "dex-pi-env-probe", cfg, r.sshProgram)
	} else {
		if err := os.MkdirAll(r.dataDir, 0o700); err != nil {
			return TestResult{}, err
		}
		target = sshTarget(r.dataDir, envID, cfg, r.sshProgram)
	}

	remote, err := ssh.Detect(ctx, target, true)
	if err != nil {
		return TestResult{OK: false, HostKeyChanged: ssh.IsHostKeyChanged(err), Error: err.Error()}, nil
	}
	binary, err := r.resolveDaemon(ctx, remote)
	if err != nil {
		return TestResult{OK: false, Platform: remote.Platform, Arch: remote.Arch, Home: remote.Home, Error: err.Error()}, nil
	}
	conn, err := launchSSHEnv(ctx, target, binary)
	if err != nil {
		return TestResult{
			OK:             false,
			Platform:       remote.Platform,
			Arch:           remote.Arch,
			Home:           remote.Home,
			HostKeyChanged: ssh.IsHostKeyChanged(err),
			Error:          err.Error(),
		}, nil
	}
	defer conn.Close()
	detected := conn.Info()
	sep := "/"
	baseWS, err := resolveRemoteWorkspaceBase(detected.Home, sep, cfg.WorkspaceDir)
	if err != nil {
		return TestResult{OK: false, Platform: detected.OS, Arch: detected.Arch, Home: detected.Home, Error: err.Error()}, nil
	}
	if err := createMachineBotWorkspace(ctx, conn, baseWS); err != nil {
		return TestResult{OK: false, Platform: detected.OS, Arch: detected.Arch, Home: detected.Home, Error: err.Error()}, nil
	}
	return TestResult{
		OK:       true,
		Platform: detected.OS,
		Arch:     detected.Arch,
		Home:     detected.Home,
	}, nil
}

// changed forgets the saved host key when the endpoint changed or the row was deleted, and
// retires the shared connection, so the next open uses the new configuration.
func (r *piEnvRuntime) changed(_ context.Context, old Spec, cur *Spec) error {
	r.retire(old.ID)
	if r.dataDir == "" || old.ID == "" {
		return nil
	}
	if cur == nil {
		return forgetPiEnvHostKey(r.dataDir, old.ID)
	}
	oldCfg, err := parsePiEnvConfig(old.Config)
	if err != nil {
		return nil //nolint:nilerr // malformed prior config should still clear host key on endpoint update.
	}
	newCfg, err := parsePiEnvConfig(cur.Config)
	if err != nil || !samePiEnvEndpoint(oldCfg, newCfg) {
		return forgetPiEnvHostKey(r.dataDir, old.ID)
	}
	return nil
}

// release keeps the remote workspace: the SSH host belongs to the user.
func (*piEnvRuntime) release(context.Context, string, Spec, string) error { return nil }
func (*piEnvRuntime) disposable() bool                                    { return false }

// identity is the retirement epoch of the shared connection of envID.
func (r *piEnvRuntime) identity(_ context.Context, envID string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strconv.FormatUint(r.epochs[envID], 10), nil
}

// forgetHostKey removes the saved trust and retires the shared connection, so the next open
// makes a new SSH handshake and loaded bots reload.
func (r *piEnvRuntime) forgetHostKey(spec Spec) error {
	if r.dataDir == "" || strings.TrimSpace(spec.ID) == "" {
		return nil
	}
	if err := forgetPiEnvHostKey(r.dataDir, spec.ID); err != nil {
		return err
	}
	r.retire(spec.ID)
	return nil
}

func captureRemoteLoginEnv(ctx context.Context, conn *outbound.Client, home string) map[string]string {
	probeCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	var stdout bytes.Buffer
	code, err := conn.Exec(probeCtx, []string{
		"sh", "-c", `exec "${SHELL:-/bin/sh}" -l -i -c 'printf "%s" ` + remoteLoginEnvMarker + `; env -0'`,
	}, outbound.ExecParams{Cwd: cmp.Or(home, "/"), Timeout: new(5.0), InheritEnv: new(true)}, func(text string, stream durableenv.ShellStream) {
		if stream == durableenv.ShellStdout {
			stdout.WriteString(text)
		}
	})
	if err != nil || code != 0 {
		return nil
	}
	rawOut := stdout.Bytes()
	_, data, ok := bytes.Cut(rawOut, []byte(remoteLoginEnvMarker))
	if !ok {
		return nil
	}
	parsed := map[string]string{}
	for item := range bytes.SplitSeq(data, []byte{0}) {
		key, value, hasEq := strings.Cut(string(item), "=")
		if !hasEq || !validRemoteEnvName.MatchString(key) {
			continue
		}
		switch key {
		case "_", "PWD", "OLDPWD", "SHLVL":
			continue
		}
		parsed[key] = value
	}
	if len(parsed) == 0 {
		return nil
	}
	return parsed
}

func (r *piEnvRuntime) resolveDaemon(ctx context.Context, remote ssh.Platform) (string, error) {
	goos, goarch, binName, err := daemonBuildTarget(remote)
	if err != nil {
		return "", err
	}
	executable, err := os.Executable()
	if err != nil {
		return "", err
	}
	packaged := filepath.Join(filepath.Dir(executable), binName+"-"+goos+"-"+goarch)
	if info, err := os.Stat(packaged); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return packaged, nil
	}
	cachePath := filepath.Join(r.dataDir, "cache", "dex-ssh-env", sshEnvSourceVersion(), goos+"-"+goarch, binName)

	r.buildMu.Lock()
	defer r.buildMu.Unlock()
	if info, err := os.Stat(cachePath); err == nil && !info.IsDir() && info.Size() > 0 {
		return cachePath, nil
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		return "", fmt.Errorf("pi-env daemon missing at %s and go not found on PATH: %w", packaged, err)
	}
	if err := os.MkdirAll(filepath.Dir(cachePath), 0o700); err != nil {
		return "", err
	}
	tmpPath := cachePath + ".tmp." + uuid.NewV7().String()
	defer func() { _ = os.Remove(tmpPath) }()
	if err := buildPiEnvDaemon(ctx, goBin, goos, goarch, tmpPath); err != nil {
		return "", err
	}
	if err := os.Chmod(tmpPath, 0o700); err != nil { //nolint:gosec // G302: cached daemon binary under user data directory must be owner-executable.
		return "", err
	}
	if err := os.Rename(tmpPath, cachePath); err != nil {
		return "", err
	}
	return cachePath, nil
}

func daemonBuildTarget(remote ssh.Platform) (goos, goarch, binName string, err error) {
	switch remote.Platform {
	case "linux", "android", "darwin":
		binName, goos = "dex-ssh-env", remote.Platform
	default:
		return "", "", "", fmt.Errorf("unsupported pi-env remote platform %q", remote.Platform)
	}
	switch remote.Arch {
	case "x64", "amd64", "x86_64":
		goarch = "amd64"
	case "arm64", "aarch64":
		goarch = "arm64"
	default:
		return "", "", "", fmt.Errorf("unsupported pi-env remote architecture %q", remote.Arch)
	}
	return goos, goarch, binName, nil
}

func resolveRemoteWorkspaceBase(home, sep, configured string) (string, error) {
	raw := cmp.Or(strings.TrimSpace(configured), defaultPiEnvWorkspaceBase)
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home == "" {
			return "", errors.New("remote home directory is empty")
		}
		if raw == "~" {
			return cleanRemoteAbsPath(home, sep), nil
		}
		return joinRemoteSegments(home, sep, strings.TrimPrefix(raw, "~/")), nil
	}
	if !IsAbsPath(raw) {
		return "", fmt.Errorf("%w: workspaceDir must be absolute or start with ~", ErrInvalidConfig)
	}
	return cleanRemoteAbsPath(raw, sep), nil
}

func joinRemoteSegments(base, sep string, parts ...string) string {
	if sep == `\` {
		var out strings.Builder
		out.WriteString(strings.TrimRight(strings.ReplaceAll(base, "/", `\`), `\`))
		for _, p := range parts {
			if seg := strings.Trim(strings.ReplaceAll(p, "/", `\`), `\`); seg != "" {
				out.WriteString(`\` + seg)
			}
		}
		return out.String()
	}
	return path.Join(append([]string{base}, parts...)...)
}

func cleanRemoteAbsPath(p, sep string) string {
	if sep == `\` {
		return strings.TrimRight(strings.ReplaceAll(p, "/", `\`), `\`)
	}
	return path.Clean(p)
}

type piEnvHandle struct {
	rt        *piEnvRuntime
	c         *piEnvConn
	id        string
	workspace string
	closeOnce sync.Once
}

func (h *piEnvHandle) Kind() Kind        { return KindSSH }
func (h *piEnvHandle) Workspace() string { return h.workspace }
func (h *piEnvHandle) Home() string      { return h.c.home }

func (h *piEnvHandle) Env(ctx context.Context, cwd string, extraEnv map[string]string) (durableenv.ExecutionEnv, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	merged := maps.Clone(h.c.loginEnv)
	if len(extraEnv) > 0 {
		if merged == nil {
			merged = make(map[string]string, len(extraEnv))
		}
		maps.Copy(merged, extraEnv)
	}
	e := &runnerEnv{
		id: "ssh:" + h.id, home: h.Home(), workspace: h.Workspace(), extra: merged,
		do: func(ctx context.Context, _ string, call func(context.Context, *outbound.Client) error) error {
			return call(ctx, h.c.conn)
		},
	}
	e.SetCwd(cmp.Or(cwd, h.workspace))
	return e, nil
}

// Close releases the lease. The runtime closes the connection after the last lease of a retired connection.
func (h *piEnvHandle) Close(context.Context) error {
	h.closeOnce.Do(func() { h.rt.drop(h.c) })
	return nil
}

func launchSSHEnv(ctx context.Context, target ssh.Target, binary string) (*outbound.Client, error) {
	return ssh.Launch(ctx, target, binary, func(ctx context.Context, stream io.ReadWriteCloser) (*outbound.Client, error) {
		return outbound.ConnectStdio(ctx, stream, target.HostKeyAlias)
	})
}
