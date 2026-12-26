package runner

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json/v2"
	"errors"
	"fmt"
	"math"
	"time"
	"uuid"

	durableenv "github.com/Pi-in-Go/PiG/durable/env"
)

type beamProcessEnd struct {
	SpawnError  bool  `json:"spawnError"`
	OutputError bool  `json:"outputError"`
	Confirmed   bool  `json:"confirmed"`
	Canceled    bool  `json:"canceled"`
	TimedOut    bool  `json:"timedOut"`
	ExitCode    *int  `json:"exitCode"`
	Size        int64 `json:"size"`
}

type beamProcessPoll struct {
	Status *beamProcessEnd `json:"status"`
	Frame  beamFrame       `json:"frame"`
}

func (e *beamExecEnv) Exec(ctx context.Context, command any, opts *durableenv.ShellExecOptions) (result durableenv.ShellExecResult, err error) {
	if opts == nil {
		opts = &durableenv.ShellExecOptions{}
	}
	cwd := e.Cwd()
	if opts.Cwd != "" {
		cwd = e.resolve(opts.Cwd)
	}
	inherit := opts.InheritEnv == nil || *opts.InheritEnv
	configOptions := *opts
	configOptions.InheritEnv = nil
	config, err := e.buildProcessConfig(command, cwd, &configOptions)
	if err != nil {
		return result, err
	}
	var timeout float64
	if opts.Timeout != nil {
		timeout = *opts.Timeout
		if math.IsNaN(timeout) || timeout <= 0 || timeout >= float64(math.MaxInt64)/float64(time.Second) {
			return result, durableenv.NewExecutionError(durableenv.ExecutionErrorSpawnError, "Invalid timeout", nil)
		}
	}
	commandArgs, _ := config["args"].([]string)
	program, _ := config["cmd"].(string)
	argv := append([]string{program}, commandArgs...)
	env, _ := config["envs"].(map[string]string)
	if !inherit {
		env = opts.Env
	}
	if env == nil {
		env = map[string]string{}
	}
	encoded, err := json.Marshal(env)
	if err != nil {
		return result, durableenv.NewExecutionError(durableenv.ExecutionErrorSpawnError, "invalid Beam command environment", nil)
	}
	dir := "/tmp/dex-beam-" + uuid.NewV7().String()
	args := map[string]any{"dir": dir, "argv": argv, "inherit": inherit, "cwd": cwd, "timeout": timeout}
	requestEnv := map[string]string{"DEX_BEAM_CHILD_ENV": string(encoded)}
	client, id := e.handle.client, e.handle.id
	code := durableenv.ExecutionErrorSpawnError

	err = e.handle.operate(ctx, func(active context.Context) (runErr error) {
		if err := active.Err(); err != nil {
			return err
		}
		reply, err := client.start(active, id, "run", args, false, requestEnv)
		if errors.Is(err, errBeamRequestUnsent) {
			return err
		}
		if err != nil || reply.PID <= 0 {
			return errors.Join(errors.New("command start and cancellation are unconfirmed in Beam"), err, e.handle.quarantine(ctx))
		}
		confirmed := false
		defer func() {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer cancel()
			if !confirmed {
				if err := cancelBeamProcess(cleanup, client, id, dir, reply.PID); err != nil {
					runErr = errors.Join(runErr, fmt.Errorf("command exit in Beam is unconfirmed: %w", err), e.handle.quarantine(ctx))
					return
				}
			}
			if err := client.tool(cleanup, id, "clean", map[string]string{"dir": dir}, nil); err != nil {
				runErr = errors.Join(runErr, fmt.Errorf("clean Beam command files: %w", err))
			}
		}()
		decoders := [2]*durableenv.StreamDecoder{durableenv.NewStreamDecoder(), durableenv.NewStreamDecoder()}
		streams := [2]durableenv.ShellStream{durableenv.ShellStdout, durableenv.ShellStderr}
		var offset, outputBytes, outputLines int64
		var pending []byte
		for {
			page, err := pollBeamProcess(active, client, id, dir, reply.PID, offset)
			if err != nil {
				return err
			}
			chunk, err := page.Frame.decode(offset, beamChunk)
			if err != nil {
				return err
			}
			offset += int64(len(chunk))
			pending = append(pending, chunk...)
			for len(pending) >= 5 {
				stream := pending[0]
				size := binary.BigEndian.Uint32(pending[1:5])
				if stream > 1 || size == 0 || size > beamChunk {
					return errors.New("invalid Beam output record")
				}
				end := 5 + int(size)
				if len(pending) < end {
					break
				}
				data := pending[5:end]
				if opts.Spill != nil {
					outputBytes += int64(len(data))
					outputLines += int64(bytes.Count(data, []byte{'\n'}))
				}
				if text := decoders[stream].Decode(data); text != "" && opts.OnOutput != nil {
					opts.OnOutput(ctx, text, durableenv.ShellOutputInfo{Stream: streams[stream]})
				}
				pending = pending[end:]
			}
			if end := page.Status; end != nil {
				if !end.Confirmed {
					return errors.New("command and child exit were not confirmed by the Beam image tool")
				}
				confirmed = true
				if end.SpawnError || end.ExitCode == nil {
					return errors.New("cannot start command in Beam")
				}
				if end.OutputError {
					return errors.New("command output was lost by the Beam supervisor")
				}
				if offset > end.Size || (offset < end.Size && len(chunk) == 0) {
					return errors.New("incomplete Beam command output")
				}
				if offset == end.Size {
					if len(pending) != 0 {
						return errors.New("incomplete Beam command output record")
					}
					for i, dec := range decoders {
						if tail := dec.End(); tail != "" && opts.OnOutput != nil {
							opts.OnOutput(ctx, tail, durableenv.ShellOutputInfo{Stream: streams[i]})
						}
					}
					if opts.Spill != nil && ((opts.Spill.AfterBytes > 0 && outputBytes > opts.Spill.AfterBytes) ||
						(opts.Spill.AfterLines > 0 && outputLines > opts.Spill.AfterLines)) {
						spill := "/tmp/pi-output-" + uuid.NewV7().String() + ".log"
						if err := client.tool(active, id, "spill", map[string]any{"dir": dir, "path": spill, "size": end.Size}, nil); err != nil {
							return fmt.Errorf("save Beam output: %w", err)
						}
						result.SpillPath = spill
					}
					if end.TimedOut {
						code = durableenv.ExecutionErrorTimeout
						return fmt.Errorf("timeout:%g", timeout)
					}
					if end.Canceled {
						code = durableenv.ExecutionErrorAborted
						return context.Canceled
					}
					result.ExitCode = *end.ExitCode
					if result.ExitCode < 0 {
						result.ExitCode = 128 - result.ExitCode
					}
					return nil
				}
			}
			if len(chunk) < beamChunk {
				if err := waitBeamPoll(active); err != nil {
					return err
				}
			}
		}
	})
	if err != nil {
		if ctx.Err() != nil {
			code = durableenv.ExecutionErrorAborted
		}
		failed := durableenv.NewExecutionError(code, err.Error(), err)
		failed.SpillPath = result.SpillPath
		return durableenv.ShellExecResult{}, failed
	}
	return result, nil
}

func waitBeamPoll(ctx context.Context) error {
	timer := time.NewTimer(50 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func pollBeamProcess(ctx context.Context, client *beamClient, id, dir string, pid int, offset int64) (beamProcessPoll, error) {
	for {
		var page beamProcessPoll
		err := client.tool(ctx, id, "poll", map[string]any{"dir": dir, "offset": offset}, &page)
		if err != nil && !errors.Is(err, beamToolError("ENOENT")) {
			return page, err
		}
		if err == nil && (page.Status != nil || page.Frame.Length == nil || *page.Frame.Length > 0) {
			return page, nil
		}
		status, err := client.execStatus(ctx, id, pid)
		if err != nil {
			return page, err
		}
		if beamProcessDone(status) {
			// The supervisor may have written the final frame while status was read.
			err := client.tool(ctx, id, "poll", map[string]any{"dir": dir, "offset": offset}, &page)
			if err != nil || page.Status == nil {
				return page, errors.New("missing completion record after Beam supervisor exit")
			}
			return page, nil
		}
		if page.Frame.Length != nil {
			return page, nil
		}
		if err := waitBeamPoll(ctx); err != nil {
			return page, err
		}
	}
}

func cancelBeamProcess(ctx context.Context, client *beamClient, id, dir string, pid int) error {
	// The command supervisor owns the child group. A provider PID may be reused.
	for {
		err := client.tool(ctx, id, "cancel", map[string]string{"dir": dir}, nil)
		if err == nil {
			break
		}
		if !errors.Is(err, beamToolError("ENOENT")) {
			return err
		}
		if err := waitBeamPoll(ctx); err != nil {
			return err
		}
	}
	page, err := pollBeamProcess(ctx, client, id, dir, pid, 0)
	for err == nil && page.Status == nil {
		if err = waitBeamPoll(ctx); err == nil {
			page, err = pollBeamProcess(ctx, client, id, dir, pid, 0)
		}
	}
	if err != nil {
		return err
	}
	if !page.Status.Confirmed {
		return errors.New("the supervisor still has live descendants")
	}
	return nil
}
