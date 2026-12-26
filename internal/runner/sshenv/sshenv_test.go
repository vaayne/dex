package sshenv_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	durableenv "github.com/vaayne/dex/internal/durable/env"
	"github.com/vaayne/dex/internal/runner/outbound"
	"github.com/vaayne/dex/internal/runner/sshenv"
)

type pipeStream struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p pipeStream) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p pipeStream) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p pipeStream) Close() error {
	_ = p.r.Close()
	return p.w.Close()
}

func startTestClient(t *testing.T) (*outbound.Client, string) {
	t.Helper()
	home := t.TempDir()
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- sshenv.RunWithHome(ctx, home, c2sR, s2cW)
		_ = c2sR.Close()
		_ = s2cW.Close()
	}()

	client, err := outbound.ConnectStdio(t.Context(), pipeStream{r: s2cR, w: c2sW}, "test-ssh")
	if err != nil {
		cancel()
		t.Fatalf("ConnectStdio: %v", err)
	}
	t.Cleanup(func() {
		client.Close()
		cancel()
		_ = c2sW.Close()
		_ = s2cR.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("sshenv server error: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Errorf("sshenv server did not exit after client close")
		}
	})
	return client, home
}

func TestSSHEnvProtocolExecCancelAndFileOps(t *testing.T) {
	t.Parallel()
	client, home := startTestClient(t)

	info := client.Info()
	if info.Home != home || info.Workspace != home || info.OS == "" || info.Arch == "" {
		t.Fatalf("unexpected ready info: %+v", info)
	}

	// 1. Real exec: stdout, stderr, env, non-zero exit code.
	var stdout, stderr strings.Builder
	exitCode, err := client.Exec(t.Context(), `printf "out:%s" "$TEST_KEY"; printf "err:1" >&2; exit 7`, outbound.ExecParams{
		Cwd:        home,
		Env:        map[string]string{"TEST_KEY": "val"},
		InheritEnv: new(true),
	}, func(text string, stream durableenv.ShellStream) {
		if stream == durableenv.ShellStderr {
			stderr.WriteString(text)
		} else {
			stdout.WriteString(text)
		}
	})
	if err != nil {
		t.Fatalf("exec failed: %v", err)
	}
	if exitCode != 7 || stdout.String() != "out:val" || stderr.String() != "err:1" {
		t.Fatalf("exec exitCode=%d stdout=%q stderr=%q", exitCode, stdout.String(), stderr.String())
	}

	// 2. Real cancellation of a long-running subprocess and subsequent exec.
	cancelCtx, cancel := context.WithCancel(t.Context())
	go func() {
		time.Sleep(100 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, err = client.Exec(cancelCtx, "sleep 30", outbound.ExecParams{
		Cwd: home,
	}, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancel took too long: %v", elapsed)
	}
	afterCode, err := client.Exec(t.Context(), []string{"/bin/sh", "-c", "printf ok"}, outbound.ExecParams{
		Cwd: home,
	}, nil)
	if err != nil || afterCode != 0 {
		t.Fatalf("exec after cancel failed: exitCode=%d err=%v", afterCode, err)
	}

	// 3. File operations and structured FileError compatibility.
	subDir := filepath.Join(home, "sub", "dir")
	if err := client.Call(t.Context(), outbound.MethodMakeDir, &outbound.MakeDirParams{Path: subDir, Recursive: new(true)}, nil); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	filePath := filepath.Join(subDir, "note.txt")
	bomText := append([]byte{0xEF, 0xBB, 0xBF}, []byte("hello")...)
	if err := client.Call(t.Context(), outbound.MethodWrite, &outbound.WriteParams{Path: filePath, Data: bomText, Private: true}, nil); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := client.Call(t.Context(), outbound.MethodAppend, &outbound.WriteParams{Path: filePath, Data: []byte(" world")}, nil); err != nil {
		t.Fatalf("append: %v", err)
	}
	var readRes outbound.DataResult
	if err := client.Call(t.Context(), outbound.MethodRead, &outbound.PathParams{Path: filePath, NoFollow: true}, &readRes); err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(readRes.Data) != string(bomText)+" world" {
		t.Fatalf("read data mismatch: %q", string(readRes.Data))
	}
	var textRes outbound.TextResult
	if err := client.Call(t.Context(), outbound.MethodText, &outbound.PathParams{Path: filePath}, &textRes); err != nil {
		t.Fatalf("text: %v", err)
	}
	if textRes.Text != "hello world" {
		t.Fatalf("text=%q want %q", textRes.Text, "hello world")
	}
	var statRes durableenv.FileInfo
	if err := client.Call(t.Context(), outbound.MethodStat, &outbound.PathParams{Path: filePath}, &statRes); err != nil {
		t.Fatalf("stat: %v", err)
	}
	if statRes.Kind != durableenv.FileKindFile || statRes.Name != "note.txt" {
		t.Fatalf("stat=%+v", statRes)
	}
	var entries []durableenv.FileInfo
	if err := client.Call(t.Context(), outbound.MethodList, &outbound.PathParams{Path: subDir}, &entries); err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "note.txt" {
		t.Fatalf("list=%+v", entries)
	}

	linkPath := filepath.Join(subDir, "link.txt")
	if err := os.Symlink(filePath, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	var canonRes outbound.PathResult
	if err := client.Call(t.Context(), outbound.MethodCanonical, &outbound.PathParams{Path: linkPath}, &canonRes); err != nil {
		t.Fatalf("canonical: %v", err)
	}
	wantCanon, err := filepath.EvalSymlinks(filePath)
	if err != nil {
		t.Fatalf("evalsymlinks: %v", err)
	}
	if canonRes.Path != wantCanon {
		t.Fatalf("canonical=%q want %q", canonRes.Path, wantCanon)
	}

	renamed := filepath.Join(subDir, "renamed.txt")
	if err := client.Call(t.Context(), outbound.MethodRename, &outbound.RenameParams{Path: filePath, Dest: renamed}, nil); err != nil {
		t.Fatalf("rename: %v", err)
	}
	if err := client.Call(t.Context(), outbound.MethodTruncate, &outbound.TruncateParams{Path: renamed, Size: 5}, nil); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if err := client.Call(t.Context(), outbound.MethodFlush, &outbound.PathParams{Path: renamed}, nil); err != nil {
		t.Fatalf("flush: %v", err)
	}
	if err := client.Call(t.Context(), outbound.MethodFlushDir, &outbound.PathParams{Path: subDir}, nil); err != nil {
		t.Fatalf("flush-dir: %v", err)
	}

	var tmpDir outbound.PathResult
	if err := client.Call(t.Context(), outbound.MethodTempDir, &outbound.TempDirParams{Prefix: new("dex-test-")}, &tmpDir); err != nil {
		t.Fatalf("temp-dir: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir.Path) })
	var tmpFile outbound.PathResult
	if err := client.Call(t.Context(), outbound.MethodTempFile, &outbound.TempFileParams{Prefix: new("dex-"), Suffix: new(".tmp")}, &tmpFile); err != nil {
		t.Fatalf("temp-file: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(tmpFile.Path)) })

	// Missing file returns structured FileErrorNotFound.
	err = client.Call(t.Context(), outbound.MethodRead, &outbound.PathParams{Path: filepath.Join(home, "missing.txt")}, &readRes)
	var fe *durableenv.FileError
	if !errors.As(err, &fe) || fe.Code != durableenv.FileErrorNotFound {
		t.Fatalf("expected FileErrorNotFound, got %T %v", err, err)
	}

	// Remove directory without recursive returns FileErrorIsDirectory; recursive succeeds.
	err = client.Call(t.Context(), outbound.MethodRemove, &outbound.RemoveParams{Path: subDir}, nil)
	if !errors.As(err, &fe) || fe.Code != durableenv.FileErrorIsDirectory {
		t.Fatalf("expected FileErrorIsDirectory, got %T %v", err, err)
	}
	if err := client.Call(t.Context(), outbound.MethodRemove, &outbound.RemoveParams{Path: subDir, Recursive: true}, nil); err != nil {
		t.Fatalf("remove recursive: %v", err)
	}
	if err := client.Call(t.Context(), outbound.MethodRemove, &outbound.RemoveParams{Path: subDir, Force: true}, nil); err != nil {
		t.Fatalf("remove force missing: %v", err)
	}
}
