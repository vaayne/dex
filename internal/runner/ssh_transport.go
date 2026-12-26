package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vaayne/dex/internal/runner/outbound"
)

type sshHost struct {
	Host, KnownHostsFile, HostKeyAlias string
	User, IdentityFile, SSH            *string
	Port                               *int
}

type sshPlatform struct{ Platform, Arch, Home string }

var (
	sshToken          = regexp.MustCompile(`^[a-zA-Z0-9_.:%\[\]-]+$`)
	sshUser           = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)
	errUnknownSSHHost = errors.New("unknown SSH host key")
	errChangedSSHHost = errors.New("SSH host key changed")
	sshKnownHostsMu   sync.Mutex
)

func sshArguments(target sshHost, strict string) ([]string, error) {
	if !sshToken.MatchString(target.Host) || strings.HasPrefix(target.Host, "-") ||
		!sshUser.MatchString(target.HostKeyAlias) {
		return nil, errors.New("invalid SSH host or host-key alias")
	}
	if strings.ContainsAny(target.KnownHostsFile, "\x00\n\r") {
		return nil, errors.New("invalid SSH known_hosts path")
	}
	known, err := filepath.Abs(target.KnownHostsFile)
	if err != nil {
		return nil, err
	}
	known = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%").Replace(known)
	args := []string{"-T", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=" + strict, "-o", "HostKeyAlias=" + target.HostKeyAlias,
		"-o", `UserKnownHostsFile="` + known + `"`, "-o", "GlobalKnownHostsFile=none",
		"-o", "UpdateHostKeys=no", "-o", "HashKnownHosts=no",
	}
	if target.Port != nil {
		if *target.Port < 1 || *target.Port > 65535 {
			return nil, errors.New("invalid SSH port")
		}
		args = append(args, "-p", strconv.Itoa(*target.Port))
	}
	if target.IdentityFile != nil {
		if strings.ContainsAny(*target.IdentityFile, "\x00\r\n") || strings.HasPrefix(*target.IdentityFile, "-") {
			return nil, errors.New("invalid SSH identity path")
		}
		args = append(args, "-i", *target.IdentityFile)
	}
	destination := target.Host
	if target.User != nil {
		if !sshUser.MatchString(*target.User) || strings.HasPrefix(*target.User, "-") {
			return nil, errors.New("invalid SSH user")
		}
		destination = *target.User + "@" + destination
	}
	return append(args, "--", destination), nil
}

func sshCommand(ctx context.Context, target sshHost, strict, script string) (*exec.Cmd, error) {
	args, err := sshArguments(target, strict)
	if err != nil {
		return nil, err
	}
	binary := "ssh"
	if target.SSH != nil {
		binary = *target.SSH
	}
	cmd := exec.CommandContext(ctx, binary, append(args, script)...) //nolint:gosec // launches configured ssh transport binary
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd, nil
}

func transportFailure(cause error, stderr string) error {
	switch {
	case strings.Contains(stderr, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return fmt.Errorf("%w: %w", errChangedSSHHost, cause)
	case strings.Contains(stderr, "host key is known for") &&
		strings.Contains(stderr, "Host key verification failed"):
		return fmt.Errorf("%w: %w", errUnknownSSHHost, cause)
	default:
		if stderr == "" {
			return cause
		}
		return fmt.Errorf("SSH transport: %w: %s", cause, strings.TrimSpace(stderr))
	}
}

func isHostKeyChanged(err error) bool { return errors.Is(err, errChangedSSHHost) }

func detectSSHPlatform(ctx context.Context, target sshHost, strict string) (sshPlatform, error) {
	cmd, err := sshCommand(ctx, target, strict, `printf 'DEX_SSH_ENV\n'; uname -s; uname -m; printf '%s\n' "$HOME"`)
	if err != nil {
		return sshPlatform{}, err
	}
	var stderr sshStderr
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return sshPlatform{}, transportFailure(err, stderr.String())
	}
	_, report, ok := bytes.Cut(out, []byte("DEX_SSH_ENV\n"))
	fields := strings.SplitN(string(report), "\n", 4)
	if !ok || len(fields) != 4 || !strings.HasPrefix(fields[2], "/") {
		return sshPlatform{}, errors.New("SSH endpoint did not report a POSIX platform and home directory")
	}
	return sshPlatform{Platform: strings.ToLower(fields[0]), Arch: fields[1], Home: fields[2]}, nil
}

func forgetSSHHostKey(target sshHost) error {
	sshKnownHostsMu.Lock()
	defer sshKnownHostsMu.Unlock()
	data, err := os.ReadFile(target.KnownHostsFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var kept bytes.Buffer
	for line := range bytes.SplitAfterSeq(data, []byte("\n")) {
		fields := bytes.Fields(line)
		if len(fields) != 0 && string(fields[0]) == target.HostKeyAlias {
			continue
		}
		kept.Write(line)
	}
	if bytes.Equal(data, kept.Bytes()) {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(target.KnownHostsFile), ".known-hosts-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(kept.Bytes())
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target.KnownHostsFile)
}

type sshStderr struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (s *sshStderr) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _ = s.text.Write(p[:min(len(p), max(0, 8192-s.text.Len()))])
	return len(p), nil
}

func (s *sshStderr) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

type sshStream struct {
	in   io.WriteCloser
	out  *os.File
	stop context.CancelFunc
}

func (s *sshStream) Read(p []byte) (int, error)  { return s.out.Read(p) }
func (s *sshStream) Write(p []byte) (int, error) { return s.in.Write(p) }
func (s *sshStream) Close() error {
	_ = s.in.Close()
	_ = s.out.Close()
	// Let SSH deliver EOF so the daemon can cancel calls and remove its file.
	s.stop()
	return nil
}

func launchSSHEnv(ctx context.Context, target sshHost, binary string) (*outbound.Client, error) {
	file, err := os.Open(binary) //nolint:gosec // opens locally built dex-ssh-env binary
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	prefix := `umask 077; f=$(mktemp "${TMPDIR:-/tmp}/dex-ssh-env.XXXXXXXX") || exit; trap 'rm -f -- "$f"' EXIT; `
	script := prefix + "head -c " + strconv.FormatInt(info.Size(), 10) + ` > "$f" && chmod 700 "$f" && "$f"`
	cmd, err := sshCommand(lifetime, target, "yes", script)
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, childOut, err := os.Pipe()
	if err != nil {
		cancel()
		return nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		_ = stdout.Close()
		_ = childOut.Close()
		return nil, err
	}
	var stderr sshStderr
	cmd.Stderr, cmd.Stdout = &stderr, childOut
	if err := cmd.Start(); err != nil {
		cancel()
		_ = in.Close()
		_ = stdout.Close()
		_ = childOut.Close()
		return nil, err
	}
	_ = childOut.Close()
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	stop := sync.OnceFunc(func() {
		// If EOF cannot be delivered, bound the lifetime of the local SSH process.
		go func() {
			defer cancel()
			select {
			case err := <-done:
				_ = err
			case <-time.After(2 * time.Second):
			}
		}()
	})
	stream := &sshStream{in: in, out: stdout, stop: stop}
	stopUpload := context.AfterFunc(ctx, func() {
		_ = stream.Close()
		cancel()
	})
	defer stopUpload()
	written, err := io.Copy(stream, io.LimitReader(file, info.Size()))
	if err != nil || written != info.Size() {
		_ = stream.Close()
		return nil, transportFailure(errors.Join(err, io.ErrUnexpectedEOF), stderr.String())
	}
	client, err := outbound.ConnectStdio(ctx, stream, target.HostKeyAlias)
	if err != nil {
		_ = stream.Close()
		return nil, transportFailure(err, stderr.String())
	}
	if !stopUpload() && ctx.Err() != nil {
		client.Close()
		return nil, ctx.Err()
	}
	return client, nil
}
