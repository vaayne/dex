package remote

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/env"
)

// PI_ENV_TEST_DAEMON points to the upstream pi-env executable.
func TestDaemonTransport(t *testing.T) {
	t.Parallel()
	daemon := os.Getenv("PI_ENV_TEST_DAEMON")
	if daemon == "" {
		t.Skip("PI_ENV_TEST_DAEMON is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c, err := Start(ctx, daemon)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "binary")
	contents := []byte{0, 255, 1, 128, 10}
	if _, err := c.Request(ctx, "write", Object{"path": path}, contents, nil); err != nil {
		t.Fatal(err)
	}
	opened, err := c.Request(ctx, "open", Object{"path": path, "mode": "read"}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	handle := opened.Fields["handle"]
	body, err := c.Request(ctx, "pread", Object{"handle": handle, "offset": 0, "length": 64}, nil, nil)
	if err != nil || !bytes.Equal(body.Payload, contents) {
		t.Fatalf("pread %x, %v", body.Payload, err)
	}
	if _, err := c.Request(ctx, "close", Object{"handle": handle}, nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Request(ctx, "pread", Object{"handle": handle, "length": 64}, nil, nil); err == nil {
		t.Fatal("closed handle still readable")
	}
	run, stop := context.WithCancel(ctx)
	defer stop()
	_, err = c.Request(run, "exec", Object{"cwd": dir, "command": "echo started; exec sleep 60"}, nil, func(r Reply) {
		if bytes.Contains(r.Payload, []byte("started")) {
			stop()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel exec: %v", err)
	}
	if _, err := c.Request(ctx, "lstat", Object{"path": path}, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestEnvironment(t *testing.T) {
	t.Parallel()
	daemon := os.Getenv("PI_ENV_TEST_DAEMON")
	if daemon == "" {
		t.Skip("PI_ENV_TEST_DAEMON is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c, err := Start(ctx, daemon)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fs, err := NewEnvironment(c, "temp", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	input := bytes.Repeat([]byte{0, 255, 1, 10}, 200000)
	if err := fs.WriteFile(ctx, "input", input); err != nil {
		t.Fatal(err)
	}
	if err := fs.AppendFile(ctx, "input", "end"); err != nil {
		t.Fatal(err)
	}
	got, err := fs.ReadBinaryFile(ctx, "input")
	if err != nil || !bytes.Equal(got, append(input, "end"...)) {
		t.Fatalf("size %d, err %v", len(got), err)
	}
	list, err := fs.ListDir(ctx, ".")
	if err != nil || len(list) != 1 || list[0].Name != "input" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if ok, err := fs.Exists(ctx, "missing"); ok || err != nil {
		t.Fatalf("missing: %v, %v", ok, err)
	}
	other, err := NewEnvironment(c, "temp", fs.Cwd())
	if err != nil {
		t.Fatal(err)
	}
	if err := other.Cleanup(ctx); err != nil {
		t.Fatal(err)
	}
	_, err = fs.Exec(ctx, "sleep 5", &env.ShellExecOptions{Timeout: new(0.1)})
	if failure, ok := errors.AsType[*env.ExecutionError](err); !ok || failure.Code != env.ExecutionErrorTimeout {
		t.Fatalf("timeout: %+v", err)
	}
	exit, err := fs.Exec(ctx, []string{"sh", "-c", "test -f input && exit 7"}, nil)
	if err != nil || exit.ExitCode != 7 {
		t.Fatalf("exit: %+v %v", exit, err)
	}
}

func TestDaemonSessions(t *testing.T) {
	t.Parallel()
	daemon := os.Getenv("PI_ENV_TEST_DAEMON")
	if daemon == "" {
		t.Skip("PI_ENV_TEST_DAEMON is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c, err := Start(ctx, daemon)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fs, err := NewEnvironment(c, "temp", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 1)
	w, err := fs.Watch(ctx, []WatchTarget{{Path: ".", Recursive: true}}, func(r Reply) {
		if r.Fields["kind"] == "change" {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := fs.WriteFile(ctx, "needle", "text"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	listing, err := fs.ListFiles(ctx, ".", ListingOptions{})
	if err != nil || len(listing.Entries) != 1 || listing.Entries[0].Path != "needle" {
		t.Fatalf("listing %+v %v", listing, err)
	}
	search, err := fs.OpenFileSearch(ctx, ".", SearchOptions{})
	if !c.supports("search") {
		if f, ok := errors.AsType[*env.FileError](err); !ok || f.Code != env.FileErrorNotSupported {
			t.Fatalf("unsupported search: %v", err)
		}
	} else {
		if err != nil {
			t.Fatal(err)
		}
		defer search.Close()
		for {
			r, err := search.Query(ctx, "ndl", 5)
			if err != nil {
				t.Fatal(err)
			}
			if !r.Complete {
				continue
			}
			if len(r.Matches) != 1 || r.Matches[0].Path != "needle" {
				t.Fatalf("search %+v", r)
			}
			break
		}
	}
	var output bytes.Buffer
	child, err := fs.OpenProcess(ctx, ProcessOptions{Argv: []string{"cat"}, OnOutput: func(r Reply) { output.Write(r.Payload) }})
	if err != nil {
		t.Fatal(err)
	}
	defer child.Close()
	if err := child.Write(ctx, []byte("echo")); err != nil {
		t.Fatal(err)
	}
	if err := child.CloseStdin(ctx); err != nil {
		t.Fatal(err)
	}
	reply, err := child.Wait()
	if err != nil || reply.Fields["exitCode"] != float64(0) || output.String() != "echo" {
		t.Fatalf("output %q, exit %+v, %v", output.String(), reply, err)
	}
	output.Reset()
	terminal, err := fs.OpenTerminal(ctx, ProcessOptions{Argv: []string{"sh", "-c", "read x; stty size"}, OnOutput: func(r Reply) { output.Write(r.Payload) }}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer terminal.Close()
	if err := terminal.Resize(ctx, 100, 30); err != nil {
		t.Fatal(err)
	}
	if err := terminal.Write(ctx, []byte("go\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := terminal.Wait(); err != nil || !bytes.Contains(output.Bytes(), []byte("30 100")) {
		t.Fatalf("pty output %q, %v", output.String(), err)
	}
}

func TestKeptTerminal(t *testing.T) {
	t.Parallel()
	daemon := os.Getenv("PI_ENV_TEST_DAEMON")
	if daemon == "" {
		t.Skip("PI_ENV_TEST_DAEMON is unset")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c, err := Start(ctx, daemon)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fs, err := NewEnvironment(c, "temp", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scope := uuid.NewV4().String()
	term, err := fs.OpenKeptTerminal(ctx, ProcessOptions{Argv: []string{"sh", "-c", "read x; echo resumed"}}, 80, 24, scope, "test")
	if !c.supports("keptPty") {
		if re, ok := errors.AsType[*Error](err); !ok || re.Code != "not_supported" {
			t.Fatal(err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	id, ok := term.Start.Fields["kept"].(string)
	if !ok {
		t.Fatalf("missing kept id: %v", term.Start.Fields)
	}
	defer func() {
		if err := c.CloseTerminal(ctx, scope, id); err != nil {
			t.Error(err)
		}
	}()
	if _, err := term.Foreground(ctx); err != nil {
		t.Fatal(err)
	}
	if err := term.Close(); err != nil {
		t.Fatal(err)
	}
	list, err := c.ListTerminals(ctx, scope)
	if err != nil || len(list) != 1 || list[0]["id"] != id {
		t.Fatalf("kept: %+v, %v", list, err)
	}
	var out bytes.Buffer
	live, err := c.AttachTerminal(ctx, scope, id, 0, func(r Reply) { out.Write(r.Payload) })
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if err := live.Write(ctx, []byte("ok\n")); err != nil {
		t.Fatal(err)
	}
	if _, err := live.Wait(); err != nil || !bytes.Contains(out.Bytes(), []byte("resumed")) {
		t.Fatalf("attach: %v, %s", err, out.String())
	}
}
