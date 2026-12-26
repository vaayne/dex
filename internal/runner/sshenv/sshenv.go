// Package sshenv implements the stdlib-only JSON-RPC 2.0 stdio helper binary
// deployed over SSH by Dex. It is both compiled directly by cmd/dex-ssh-env and
// embedded verbatim for offline cross-platform builds.
package sshenv

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxMessageBytes = 24 << 20
	maxFileBytes    = 16 << 20
	maxInFlight     = 16
	codeExecError   = -32000
	codeMethodNF    = -32601
	codeInvalidPar  = -32602
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcOKResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result"`
}

type rpcErrResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Error   *rpcError       `json:"error"`
}

type rpcNotification struct {
	JSONRPC string `json:"jsonrpc"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

type failure struct {
	Code string `json:"code"`
	Path string `json:"path,omitempty"`
}

type pathError struct {
	code string
	path string
	err  error
}

func (e *pathError) Error() string { return e.err.Error() }

func wrapErr(p string, err error) error {
	if err == nil {
		return nil
	}
	if _, ok := errors.AsType[*pathError](err); ok {
		return err
	}
	code := "unknown"
	switch {
	case errors.Is(err, context.Canceled):
		code = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		code = "aborted"
	case errors.Is(err, os.ErrNotExist):
		code = "not_found"
	case errors.Is(err, os.ErrPermission):
		code = "permission_denied"
	case errors.Is(err, syscall.ENOTDIR):
		code = "not_directory"
	case errors.Is(err, syscall.EISDIR):
		code = "is_directory"
	case errors.Is(err, os.ErrInvalid), errors.Is(err, os.ErrClosed),
		errors.Is(err, syscall.ENAMETOOLONG), errors.Is(err, syscall.EEXIST), errors.Is(err, syscall.ELOOP):
		code = "invalid"
	}
	return &pathError{code: code, path: p, err: err}
}

type fileInfo struct {
	Name    string  `json:"name"`
	Path    string  `json:"path"`
	Kind    string  `json:"kind"`
	Size    int64   `json:"size"`
	MtimeMs float64 `json:"mtimeMs"`
}

type server struct {
	cwd    string
	home   string
	r      *bufio.Reader
	wMu    sync.Mutex
	w      *bufio.Writer
	mu     sync.Mutex
	active map[uint64]context.CancelFunc
	wg     sync.WaitGroup
}

func (s *server) writeFrame(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data) > maxMessageBytes {
		return errors.New("runner message exceeds the session limit")
	}
	var hdr [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(hdr[:], uint64(len(data)))
	s.wMu.Lock()
	defer s.wMu.Unlock()
	if _, err := s.w.Write(hdr[:n]); err != nil {
		return err
	}
	if _, err := s.w.Write(data); err != nil {
		return err
	}
	return s.w.Flush()
}

func (s *server) readFrame() ([]byte, error) {
	n, err := binary.ReadUvarint(s.r)
	if err != nil {
		return nil, err
	}
	if n > maxMessageBytes {
		return nil, errors.New("frame too large")
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(s.r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func (s *server) notify(method string, params any) error {
	return s.writeFrame(rpcNotification{JSONRPC: "2.0", Method: method, Params: params})
}

func (s *server) replyOK(id json.RawMessage, result any) error {
	return s.writeFrame(rpcOKResponse{JSONRPC: "2.0", ID: id, Result: result})
}

func (s *server) replyErr(id json.RawMessage, code int, msg string, data any) error {
	return s.writeFrame(rpcErrResponse{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg, Data: data}})
}

func (s *server) resolve(p string) string {
	switch {
	case p == "~":
		p = s.home
	case strings.HasPrefix(p, "~/"):
		p = filepath.Join(s.home, p[2:])
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(s.cwd, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return filepath.Clean(p)
}

func toInfo(p string, fi os.FileInfo) (fileInfo, error) {
	var kind string
	switch {
	case fi.Mode().IsRegular():
		kind = "file"
	case fi.IsDir():
		kind = "directory"
	case fi.Mode()&os.ModeSymlink != 0:
		kind = "symlink"
	default:
		return fileInfo{}, &pathError{code: "invalid", path: p, err: errors.New("unsupported file kind")}
	}
	return fileInfo{
		Name:    filepath.Base(p),
		Path:    p,
		Kind:    kind,
		Size:    fi.Size(),
		MtimeMs: float64(fi.ModTime().UnixNano()) / 1e6,
	}, nil
}

func findShell() string {
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	if p, err := exec.LookPath("bash"); err == nil {
		return p
	}
	return "sh"
}

func (s *server) execCmd(ctx context.Context, tag uint64, raw json.RawMessage) (any, error) {
	var p struct {
		Shell      string            `json:"shell"`
		Argv       []string          `json:"argv"`
		Cwd        string            `json:"cwd"`
		Env        map[string]string `json:"env"`
		InheritEnv *bool             `json:"inheritEnv"`
		Timeout    *float64          `json:"timeout"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if p.Timeout != nil {
		n := *p.Timeout
		if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 || n*1000 > math.MaxInt32 {
			return nil, errors.New("invalid timeout")
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(n*float64(time.Second)))
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var prog string
	var args []string
	if len(p.Argv) > 0 {
		prog, args = p.Argv[0], p.Argv[1:]
	} else {
		prog = findShell()
		args = []string{"-c", p.Shell}
	}
	cwd := s.resolve(p.Cwd)
	if _, err := os.Stat(cwd); err != nil {
		return nil, fmt.Errorf("working directory does not exist: %s", cwd)
	}
	vars := make(map[string]string)
	if p.InheritEnv == nil || *p.InheritEnv {
		for _, entry := range os.Environ() {
			k, v, _ := strings.Cut(entry, "=")
			vars[k] = v
		}
	}
	maps.Copy(vars, p.Env)
	cmd := exec.CommandContext(ctx, prog, args...) //nolint:gosec // SSH execution helper runs caller-requested commands on the remote host.
	cmd.Dir = cwd
	cmd.Env = make([]string, 0, len(vars))
	for k, v := range vars {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error {
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	var wg sync.WaitGroup
	pump := func(stream string, r io.Reader) {
		buf := make([]byte, 32*1024)
		for {
			n, rerr := r.Read(buf)
			if n > 0 && ctx.Err() == nil {
				_ = s.notify("output", map[string]any{
					"tag":    tag,
					"stream": stream,
					"text":   string(buf[:n]),
				})
			}
			if rerr != nil {
				return
			}
		}
	}
	wg.Go(func() { pump("stdout", stdout) })
	wg.Go(func() { pump("stderr", stderr) })
	wg.Wait()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	exitCode := 0
	if waitErr != nil {
		if ee, ok := errors.AsType[*exec.ExitError](waitErr); ok {
			exitCode = ee.ExitCode()
		} else {
			return nil, waitErr
		}
	}
	return map[string]any{"exitCode": exitCode}, nil
}

func (s *server) execute(ctx context.Context, req rpcRequest, tag uint64) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.notify("started", map[string]any{"tag": tag}); err != nil {
		return nil, err
	}
	switch req.Method {
	case "exec":
		return s.execCmd(ctx, tag, req.Params)
	case "read":
		return s.handleRead(req.Params)
	case "write", "append":
		return nil, s.handleWrite(req.Method, req.Params)
	case "stat":
		return s.handleStat(req.Params)
	case "list":
		return s.handleList(req.Params)
	case "canonical":
		return s.handleCanonical(req.Params)
	case "text":
		return s.handleText(req.Params)
	case "mkdir":
		return nil, s.handleMkdir(req.Params)
	case "remove":
		return nil, s.handleRemove(req.Params)
	case "rename":
		return nil, s.handleRename(req.Params)
	case "truncate":
		return nil, s.handleTruncate(req.Params)
	case "flush":
		return nil, s.handleFlush(req.Params)
	case "flush-dir":
		return nil, s.handleFlushDir(req.Params)
	case "temp-dir":
		return s.handleTempDir(req.Params)
	case "temp-file":
		return s.handleTempFile(req.Params)
	default:
		return nil, errMethodNotFound
	}
}

func (s *server) handleRead(raw json.RawMessage) (any, error) {
	var p struct {
		Path     string `json:"path"`
		NoFollow bool   `json:"noFollow"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	target := s.resolve(p.Path)
	flags := os.O_RDONLY
	if p.NoFollow {
		flags |= syscall.O_NOFOLLOW
	}
	f, err := os.OpenFile(target, flags, 0) //nolint:gosec // SSH execution helper accesses caller-requested paths on the remote host.
	if err != nil {
		return nil, wrapErr(target, err)
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return nil, wrapErr(target, err)
	}
	if fi.IsDir() {
		return nil, wrapErr(target, syscall.EISDIR)
	}
	if fi.Size() > maxFileBytes {
		return nil, errors.New("file exceeds transfer limit")
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, wrapErr(target, err)
	}
	if len(data) > maxFileBytes {
		return nil, errors.New("file exceeds transfer limit")
	}
	return map[string]any{"data": data}, nil
}

func (s *server) handleWrite(method string, raw json.RawMessage) error {
	var p struct {
		Path    string `json:"path"`
		Data    []byte `json:"data"`
		Private bool   `json:"private"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	if len(p.Data) > maxFileBytes {
		return errors.New("file exceeds transfer limit")
	}
	target := s.resolve(p.Path)
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return wrapErr(target, err)
	}
	flag := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if method == "append" {
		flag = os.O_WRONLY | os.O_CREATE | os.O_APPEND
	}
	mode := os.FileMode(0o600)
	if !p.Private {
		mode = 0o644
	}
	f, err := os.OpenFile(target, flag, mode) //nolint:gosec // SSH execution helper writes caller-requested paths on the remote host.
	if err != nil {
		return wrapErr(target, err)
	}
	_, werr := f.Write(p.Data)
	cerr := f.Close()
	if werr != nil {
		return wrapErr(target, werr)
	}
	return wrapErr(target, cerr)
}

func (s *server) handleStat(raw json.RawMessage) (any, error) {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	target := s.resolve(p.Path)
	fi, err := os.Lstat(target)
	if err != nil {
		return nil, wrapErr(target, err)
	}
	return toInfo(target, fi)
}

func (s *server) handleList(raw json.RawMessage) (any, error) {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	target := s.resolve(p.Path)
	entries, err := os.ReadDir(target)
	if err != nil {
		return nil, wrapErr(target, err)
	}
	out := make([]fileInfo, 0, len(entries))
	for _, e := range entries {
		child := filepath.Join(target, e.Name())
		fi, err := e.Info()
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, wrapErr(child, err)
		}
		if info, err := toInfo(child, fi); err == nil {
			out = append(out, info)
		}
	}
	return out, nil
}

func (s *server) handleCanonical(raw json.RawMessage) (any, error) {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	target := s.resolve(p.Path)
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		return nil, wrapErr(target, err)
	}
	return map[string]any{"path": resolved}, nil
}

func (s *server) handleText(raw json.RawMessage) (any, error) {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	target := s.resolve(p.Path)
	data, err := os.ReadFile(target) //nolint:gosec // SSH execution helper reads caller-requested paths on the remote host.
	if err != nil {
		return nil, wrapErr(target, err)
	}
	return map[string]any{"text": string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF}))}, nil
}

func (s *server) handleMkdir(raw json.RawMessage) error {
	var p struct {
		Path      string `json:"path"`
		Recursive *bool  `json:"recursive"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	target := s.resolve(p.Path)
	if p.Recursive != nil && !*p.Recursive {
		return wrapErr(target, os.Mkdir(target, 0o750))
	}
	return wrapErr(target, os.MkdirAll(target, 0o750))
}

func (s *server) handleRemove(raw json.RawMessage) error {
	var p struct {
		Path      string `json:"path"`
		Recursive bool   `json:"recursive"`
		Force     bool   `json:"force"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	target := s.resolve(p.Path)
	fi, err := os.Lstat(target)
	if errors.Is(err, os.ErrNotExist) && p.Force {
		return nil
	}
	if err != nil {
		return wrapErr(target, err)
	}
	if p.Recursive {
		return wrapErr(target, os.RemoveAll(target))
	}
	if fi.IsDir() {
		return wrapErr(target, syscall.EISDIR)
	}
	err = os.Remove(target)
	if errors.Is(err, os.ErrNotExist) && p.Force {
		return nil
	}
	return wrapErr(target, err)
}

func (s *server) handleRename(raw json.RawMessage) error {
	var p struct {
		Path string `json:"path"`
		Dest string `json:"dest"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	from, to := s.resolve(p.Path), s.resolve(p.Dest)
	return wrapErr(to, os.Rename(from, to))
}

func (s *server) handleTruncate(raw json.RawMessage) error {
	var p struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	target := s.resolve(p.Path)
	return wrapErr(target, os.Truncate(target, p.Size))
}

func (s *server) handleFlush(raw json.RawMessage) error {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	target := s.resolve(p.Path)
	f, err := os.OpenFile(target, os.O_RDWR, 0) //nolint:gosec // SSH execution helper flushes caller-requested paths on the remote host.
	if err != nil {
		return wrapErr(target, err)
	}
	defer func() { _ = f.Close() }()
	return wrapErr(target, f.Sync())
}

func (s *server) handleFlushDir(raw json.RawMessage) error {
	var p struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return err
	}
	target := s.resolve(p.Path)
	f, err := os.OpenFile(target, os.O_RDONLY|syscall.O_DIRECTORY, 0) //nolint:gosec // SSH execution helper flushes caller-requested directories on the remote host.
	if err != nil {
		return wrapErr(target, err)
	}
	defer func() { _ = f.Close() }()
	return wrapErr(target, f.Sync())
}

func (s *server) handleTempDir(raw json.RawMessage) (any, error) {
	var p struct {
		Prefix *string `json:"prefix"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	prefix := "tmp-"
	if p.Prefix != nil {
		prefix = *p.Prefix
	}
	dir, err := os.MkdirTemp("", prefix+"*")
	if err != nil {
		return nil, wrapErr("", err)
	}
	return map[string]any{"path": dir}, nil
}

func (s *server) handleTempFile(raw json.RawMessage) (any, error) {
	var p struct {
		Prefix *string `json:"prefix"`
		Suffix *string `json:"suffix"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "tmp-*")
	if err != nil {
		return nil, wrapErr("", err)
	}
	var pre, suf string
	if p.Prefix != nil {
		pre = *p.Prefix
	}
	if p.Suffix != nil {
		suf = *p.Suffix
	}
	f, err := os.CreateTemp(dir, pre+"*"+suf)
	if err != nil {
		return nil, wrapErr(dir, err)
	}
	name := f.Name()
	_ = f.Close()
	return map[string]any{"path": name}, nil
}

var errMethodNotFound = errors.New("method not found")

// Run serves the Dex Runner JSON-RPC protocol over r and w until r closes or ctx ends.
func Run(ctx context.Context, r io.Reader, w io.Writer) error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	return RunWithHome(ctx, home, r, w)
}

// RunWithHome serves the Dex Runner JSON-RPC protocol using home as the initial home and cwd.
func RunWithHome(ctx context.Context, home string, r io.Reader, w io.Writer) error {
	ctx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()

	s := &server{
		cwd:    home,
		home:   home,
		r:      bufio.NewReader(r),
		w:      bufio.NewWriter(w),
		active: make(map[uint64]context.CancelFunc),
	}
	if err := s.notify("ready", map[string]any{
		"os":        runtime.GOOS,
		"arch":      runtime.GOARCH,
		"home":      home,
		"workspace": home,
	}); err != nil {
		return err
	}
	for {
		frame, err := s.readFrame()
		if err != nil {
			break
		}
		var req rpcRequest
		if err := json.Unmarshal(frame, &req); err != nil {
			continue
		}
		var ident struct {
			Tag uint64 `json:"tag"`
		}
		if err := json.Unmarshal(req.Params, &ident); err != nil || ident.Tag == 0 {
			if len(req.ID) > 0 {
				_ = s.replyErr(req.ID, codeInvalidPar, "invalid call tag", nil)
			}
			continue
		}
		if len(req.ID) == 0 {
			if req.Method == "cancel" {
				s.mu.Lock()
				if cancel := s.active[ident.Tag]; cancel != nil {
					cancel()
				}
				s.mu.Unlock()
			}
			continue
		}
		s.mu.Lock()
		if len(s.active) >= maxInFlight || s.active[ident.Tag] != nil {
			s.mu.Unlock()
			_ = s.replyErr(req.ID, codeExecError, "the machine is busy or the call tag is already active", failure{Code: "unknown"})
			continue
		}
		callCtx, cancel := context.WithCancel(ctx)
		s.active[ident.Tag] = cancel
		reqCopy := req
		tagCopy := ident.Tag
		s.wg.Go(func() {
			defer cancel()
			val, execErr := s.execute(callCtx, reqCopy, tagCopy)
			s.mu.Lock()
			delete(s.active, tagCopy)
			s.mu.Unlock()
			if execErr != nil {
				if errors.Is(execErr, errMethodNotFound) {
					_ = s.replyErr(reqCopy.ID, codeMethodNF, execErr.Error(), nil)
					return
				}
				det := failure{Code: "unknown"}
				if errors.Is(callCtx.Err(), context.Canceled) {
					det = failure{Code: "canceled"}
				} else if pe, ok := errors.AsType[*pathError](execErr); ok {
					det = failure{Code: pe.code, Path: pe.path}
				}
				_ = s.replyErr(reqCopy.ID, codeExecError, execErr.Error(), det)
				return
			}
			_ = s.replyOK(reqCopy.ID, val)
		})
		s.mu.Unlock()
	}
	cancelAll()
	s.wg.Wait()
	return nil
}

// RunMain runs the helper on stdio until interrupted or EOF.
func RunMain() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, os.Stdin, os.Stdout)
}
