package remote

import (
	"context"
	"encoding/json/v2"
	"errors"
	"path"
	"strings"
	"sync"
	"time"
	"uuid"

	"github.com/vaayne/dex/harness/env"
)

type Environment struct {
	running map[*context.CancelFunc]struct{}
	conn    *Connection
	id      string
	mu      sync.RWMutex
	cwd     string
}

var _ env.ExecutionEnv = (*Environment)(nil)

// NewEnvironment uses POSIX paths even when the caller runs on Windows.
func NewEnvironment(c *Connection, id, cwd string) (*Environment, error) {
	if c.info["separator"] != "/" {
		return nil, env.NewFileError(env.FileErrorNotSupported, "remote environment requires POSIX paths", cwd, nil)
	}
	if cwd == "" {
		cwd, _ = c.info["cwd"].(string)
	}
	if id == "" || !path.IsAbs(cwd) {
		return nil, errors.New("expected a namespace ID and absolute remote directory")
	}
	return &Environment{conn: c, id: id, cwd: cwd}, nil
}

func (e *Environment) ID() string      { return e.id }
func (e *Environment) Cwd() string     { e.mu.RLock(); defer e.mu.RUnlock(); return e.cwd }
func (e *Environment) SetCwd(p string) { p = e.resolve(p); e.mu.Lock(); e.cwd = p; e.mu.Unlock() }
func (e *Environment) resolve(p string) string {
	if path.IsAbs(p) {
		return path.Clean(p)
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := e.conn.info["home"].(string)
		return path.Join(home, p[1:])
	}
	return path.Join(e.Cwd(), p)
}
func (e *Environment) AbsolutePath(ctx context.Context, p string) (string, error) {
	return e.resolve(p), ctx.Err()
}
func (e *Environment) JoinPath(ctx context.Context, parts []string) (string, error) {
	return path.Join(parts...), ctx.Err()
}

func fileError(p string, err error) error {
	if err == nil {
		return nil
	}
	code := env.FileErrorUnknown
	if re, ok := errors.AsType[*Error](err); ok {
		switch re.Code {
		case "ENOENT":
			code = env.FileErrorNotFound
		case "EPERM", "EACCES":
			code = env.FileErrorPermissionDenied
		case "EINVAL", "EBADF", "ELOOP", "EEXIST":
			code = env.FileErrorInvalid
		case "ENOTDIR":
			code = env.FileErrorNotDirectory
		case "EISDIR":
			code = env.FileErrorIsDirectory
		case "aborted":
			code = env.FileErrorAborted
		}
	} else if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		code = env.FileErrorAborted
	}
	return env.NewFileError(code, err.Error(), p, err)
}

func (e *Environment) file(ctx context.Context, op, p string, params Object) (Object, error) {
	if params == nil {
		params = Object{}
	}
	params["path"] = e.resolve(p)
	r, err := e.conn.Request(ctx, op, params, nil, nil)
	return r.Fields, fileError(p, err)
}

func (e *Environment) TruncateFile(ctx context.Context, p string, n int64) error {
	_, err := e.file(ctx, "truncate", p, Object{"size": n})
	return err
}
func (e *Environment) FlushFile(ctx context.Context, p string) error {
	_, err := e.file(ctx, "fsync", p, nil)
	return err
}
func (e *Environment) FlushDir(ctx context.Context, p string) error {
	_, err := e.file(ctx, "fsyncdir", p, nil)
	return err
}
func (e *Environment) RenameFile(ctx context.Context, p, dest string) error {
	_, err := e.file(ctx, "rename", p, Object{"to": e.resolve(dest)})
	return err
}
func (e *Environment) CanonicalPath(ctx context.Context, p string) (string, error) {
	f, err := e.file(ctx, "realpath", p, nil)
	s, _ := f["path"].(string)
	return s, err
}
func (e *Environment) Exists(ctx context.Context, p string) (bool, error) {
	_, err := e.FileInfo(ctx, p)
	if failure, ok := errors.AsType[*env.FileError](err); ok && failure.Code == env.FileErrorNotFound {
		return false, nil
	}
	return err == nil, err
}
func (e *Environment) CreateDir(ctx context.Context, p string, o *env.CreateDirOptions) error {
	_, err := e.file(ctx, "mkdir", p, Object{"recursive": o == nil || o.Recursive == nil || *o.Recursive})
	return err
}
func (e *Environment) Remove(ctx context.Context, p string, o *env.RemoveOptions) error {
	_, err := e.file(ctx, "rm", p, Object{"recursive": o != nil && o.Recursive, "force": o != nil && o.Force})
	return err
}
func (e *Environment) CreateTempDir(ctx context.Context, prefix *string) (string, error) {
	dir, _ := e.conn.info["tmpdir"].(string)
	name := "tmp-"
	if prefix != nil {
		name = *prefix
	}
	f, err := e.file(ctx, "mkdtemp", path.Join(dir, name), nil)
	s, _ := f["path"].(string)
	return s, err
}
func (e *Environment) CreateTempFile(ctx context.Context, o *env.CreateTempFileOptions) (string, error) {
	if o == nil {
		o = &env.CreateTempFileOptions{}
	}
	if strings.Contains(o.Prefix+o.Suffix, "/") {
		return "", env.NewFileError(env.FileErrorInvalid, "invalid file name", "", nil)
	}
	dir, err := e.CreateTempDir(ctx, nil)
	if err != nil {
		return "", err
	}
	p := path.Join(dir, o.Prefix+uuid.NewV4().String()+o.Suffix)
	if err := e.WriteFile(ctx, p, ""); err != nil {
		return "", err
	}
	return p, nil
}

// Cleanup stops commands owned by this environment. The caller owns the connection.
func (e *Environment) Cleanup(context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for stop := range e.running {
		(*stop)()
	}
	clear(e.running)
	return nil
}
func (e *Environment) Exec(ctx context.Context, command any, o *env.ShellExecOptions) (env.ShellExecResult, error) {
	if o == nil {
		o = &env.ShellExecOptions{}
	}
	args := Object{"cwd": e.resolve(o.Cwd), "env": o.Env, "inheritEnv": o.InheritEnv == nil || *o.InheritEnv}
	switch v := command.(type) {
	case string:
		args["command"] = v
	case []string:
		args["argv"] = v
	default:
		return env.ShellExecResult{}, env.NewExecutionError(env.ExecutionErrorSpawnError, "expected a command or argv", nil)
	}
	if o.Timeout != nil {
		if !(*o.Timeout > 0 && *o.Timeout <= 2147483.647) {
			return env.ShellExecResult{}, env.NewExecutionError(env.ExecutionErrorTimeout, "invalid timeout", nil)
		}
		args["timeoutMs"] = *o.Timeout * 1000
		var stop context.CancelFunc
		ctx, stop = context.WithTimeout(ctx, time.Duration(*o.Timeout*float64(time.Second))+time.Second)
		defer stop()
	}
	if o.Spill != nil {
		args["spill"] = Object{"afterBytes": o.Spill.AfterBytes, "afterLines": o.Spill.AfterLines}
	}
	if o.Window != nil {
		args["window"] = Object{"maxBytes": o.Window.MaxBytes, "maxLines": o.Window.MaxLines, "minIntervalMs": o.Window.MinIntervalMs, "bytesPerSecond": o.Window.BytesPerSecond}
	}
	ctx, cancelRun := context.WithCancel(ctx)
	e.mu.Lock()
	if e.running == nil {
		e.running = make(map[*context.CancelFunc]struct{})
	}
	e.running[&cancelRun] = struct{}{}
	e.mu.Unlock()
	defer func() { cancelRun(); e.mu.Lock(); delete(e.running, &cancelRun); e.mu.Unlock() }()
	r, err := e.conn.Request(ctx, "exec", args, nil, func(r Reply) {
		if o.OnOutput == nil || r.Fields["kind"] != "output" {
			return
		}
		stream, _ := r.Fields["stream"].(string)
		info := env.ShellOutputInfo{Stream: env.ShellStream(stream)}
		if skipped := r.Fields["skipped"]; skipped != nil {
			raw, _ := json.Marshal(skipped)
			_ = json.Unmarshal(raw, &info.Skipped, json.MatchCaseInsensitiveNames(true))
		}
		o.OnOutput(ctx, string(r.Payload), info)
	})
	if err != nil {
		kind := env.ExecutionErrorUnknown
		if re, ok := errors.AsType[*Error](err); ok {
			switch re.Code {
			case "aborted", "timeout", "spawn_error", "shell_unavailable":
				kind = env.ExecutionErrorCode(re.Code)
			}
		}
		if errors.Is(err, context.Canceled) {
			kind = env.ExecutionErrorAborted
		}
		if errors.Is(err, context.DeadlineExceeded) {
			kind = env.ExecutionErrorTimeout
		}
		failure := env.NewExecutionError(kind, err.Error(), err)
		failure.SpillPath, _ = r.Fields["spillPath"].(string)
		code, hasCode := r.Fields["exitCode"].(float64)
		ms, hasTime := r.Fields["exitedAfterMs"].(float64)
		if kind == env.ExecutionErrorTimeout && hasCode && hasTime {
			failure.Exited = &env.ProcessExit{ExitCode: int(code), AfterMs: ms}
		}
		return env.ShellExecResult{}, failure
	}
	code, ok := r.Fields["exitCode"].(float64)
	if !ok {
		return env.ShellExecResult{}, errors.New("missing exitCode for remote exec")
	}
	spill, _ := r.Fields["spillPath"].(string)
	return env.ShellExecResult{ExitCode: int(code), SpillPath: spill}, nil
}
