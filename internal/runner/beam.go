package runner

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const beamOrigin = "https://app.beam.cloud"
const beamGateway = "/api/v1/gateway"
const beamChunk = 24 * 1024

//go:embed beam_helper.py
var beamHelper string

var beamIdentifier = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

type beamClient struct {
	http  *http.Client
	token string
	stub  string
}

type beamResponse struct {
	OK     bool   `json:"ok"`
	ID     string `json:"containerId"`
	Stub   string `json:"stubId"`
	PID    int    `json:"pid"`
	Done   bool   `json:"done"`
	Exit   *int   `json:"exitCode"`
	Status string `json:"status"`
	Stdout string `json:"stdout"`
	Data   []byte `json:"data"`
}

var errBeamRequestUnsent = errors.New("request to Beam was not sent")

var errBeamGone = fmt.Errorf("%w: Beam sandbox does not exist", ErrUnavailable)

func (b *beamClient) request(ctx context.Context, method, endpoint string, payload any) (beamResponse, error) {
	var reply beamResponse
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return reply, fmt.Errorf("%w: cannot encode request", errBeamRequestUnsent)
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, beamOrigin+beamGateway+endpoint, body)
	if err != nil {
		return reply, fmt.Errorf("%w: invalid request", errBeamRequestUnsent)
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	if err := ctx.Err(); err != nil {
		return reply, errors.Join(errBeamRequestUnsent, err)
	}
	res, err := b.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return reply, ctx.Err()
		}
		return reply, errors.New("request to Beam failed")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return reply, fmt.Errorf("request to Beam returned HTTP %d", res.StatusCode)
	}
	// Bound the JSON even when the remote service fails to enforce its limits.
	limit := int64(1 << 20)
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit || json.Unmarshal(data, &reply) != nil {
		return reply, errors.New("invalid Beam response")
	}
	if !reply.OK {
		return reply, errors.New("request rejected by Beam")
	}
	return reply, nil
}

// Only a successful container status response can establish that an earlier
// sandbox ended. A gateway or route 404 does not identify the sandbox state.
func (b *beamClient) terminal(ctx context.Context, id string) (bool, error) {
	reply, err := b.request(ctx, http.MethodGet, "/pods/"+id+"/status", nil)
	if err != nil {
		return false, err
	}
	if (reply.Stub != "" && reply.Stub != b.stub) || (reply.ID != "" && reply.ID != id) {
		return false, errors.New("status was for a different Beam sandbox")
	}
	return beamTerminal(reply.Status) || strings.EqualFold(strings.TrimSpace(reply.Status), "expired"), nil
}

func (b *beamClient) checkGone(ctx context.Context, id string, cause error) error {
	if ended, err := b.terminal(ctx, id); err == nil && ended {
		return errBeamGone
	}
	return cause
}

func (b *beamClient) connect(ctx context.Context, id string) error {
	res, err := b.request(ctx, http.MethodPost, "/pods/"+id+"/connect", map[string]any{})
	if err != nil {
		return b.checkGone(ctx, id, err)
	}
	if res.Stub != "" && res.Stub != b.stub {
		return errors.New("sandbox uses a different Beam stub")
	}
	return nil
}

func (b *beamClient) ttl(ctx context.Context, id string, timeout int) error {
	_, err := b.request(ctx, http.MethodPost, "/pods/"+id+"/ttl", map[string]int{"ttl": timeout})
	if err != nil {
		return b.checkGone(ctx, id, err)
	}
	return nil
}

func (b *beamClient) stop(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, stopErr := b.request(ctx, http.MethodPost, "/containers/"+id+"/stop", map[string]any{})
	for {
		ended, err := b.terminal(ctx, id)
		if ended {
			return nil
		}
		if err != nil || stopErr != nil {
			return errors.Join(stopErr, err)
		}
		if err := waitBeamPoll(ctx); err != nil {
			return fmt.Errorf("sandbox stop was not confirmed by Beam: %w", err)
		}
	}
}

func beamTerminal(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "complete", "completed", "exited", "failed", "error", "stopped", "terminated", "timeout":
		return true
	default:
		return false
	}
}

func (b *beamClient) start(ctx context.Context, id, op string, args any, wait bool, env map[string]string) (beamResponse, error) {
	jsonArgs, err := json.Marshal(args)
	if err != nil {
		return beamResponse{}, fmt.Errorf("%w: cannot encode tool arguments", errBeamRequestUnsent)
	}
	argv := []string{"/usr/bin/python3", "-I", "-c", beamHelper, op, string(jsonArgs)}
	for i, s := range argv {
		argv[i] = "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
	}
	payload := map[string]any{"command": strings.Join(argv, " "), "cwd": "/", "wait": wait}
	if len(env) != 0 {
		payload["env"] = env
	}
	return b.request(ctx, http.MethodPost, "/pods/"+id+"/exec", payload)
}

type beamToolResponse struct {
	Errno string `json:"errno"`
}

type beamToolError string

func (e beamToolError) Error() string { return "image tool failed in Beam" }

func (b *beamClient) tool(ctx context.Context, id, op string, args any, value any) error {
	return b.toolWithEnv(ctx, id, op, args, nil, value)
}

func (b *beamClient) toolWithEnv(ctx context.Context, id, op string, args any, env map[string]string, value any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	reply, err := b.start(ctx, id, op, args, true, env)
	if err != nil {
		return err
	}
	if reply.PID <= 0 {
		return errors.New("image tool did not start in Beam")
	}
	if !reply.Done {
		pid := reply.PID
		for {
			status, err := b.execStatus(ctx, id, pid)
			if err != nil {
				return err
			}
			if beamProcessDone(status) {
				if !beamToolSucceeded(status) {
					return errors.New("image tool did not complete in Beam")
				}
				break
			}
			if err := waitBeamPoll(ctx); err != nil {
				return err
			}
		}
		// The image tool prints exactly one bounded JSON result.
		reply, err = b.request(ctx, http.MethodGet, fmt.Sprintf("/pods/%s/stdout?pid=%d", id, pid), nil)
		if err != nil {
			return err
		}
	}
	if !beamToolSucceeded(reply) {
		return errors.New("image tool did not complete in Beam")
	}
	var result beamToolResponse
	if json.Unmarshal([]byte(reply.Stdout), &result) != nil {
		return errors.New("invalid Beam image tool response")
	}
	if result.Errno != "" {
		return beamToolError(result.Errno)
	}
	if value != nil && json.Unmarshal([]byte(reply.Stdout), value) != nil {
		return errors.New("invalid Beam image tool result")
	}
	return nil
}

func beamProcessDone(reply beamResponse) bool {
	return reply.Done || (reply.Exit != nil && *reply.Exit >= 0) ||
		strings.EqualFold(strings.TrimSpace(reply.Status), "done") || beamTerminal(reply.Status)
}

func beamToolSucceeded(reply beamResponse) bool {
	if reply.Exit != nil && *reply.Exit != 0 {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(reply.Status)) {
	case "failed", "error", "terminated", "timeout":
		return false
	default:
		return true
	}
}

type beamFrame struct {
	Offset *int64 `json:"offset"`
	Length *int64 `json:"length"`
	SHA256 string `json:"sha256"`
	Data   string `json:"data"`
}

func (f beamFrame) decode(offset, limit int64) ([]byte, error) {
	if f.Offset == nil || *f.Offset != offset || f.Length == nil || *f.Length < 0 || *f.Length > limit || len(f.Data) != base64.StdEncoding.EncodedLen(int(*f.Length)) {
		return nil, errors.New("invalid Beam frame range")
	}
	raw, err := base64.StdEncoding.DecodeString(f.Data)
	hash := sha256.Sum256(raw)
	if err != nil || int64(len(raw)) != *f.Length || hex.EncodeToString(hash[:]) != f.SHA256 {
		return nil, errors.New("invalid Beam frame data")
	}
	return raw, nil
}

func (b *beamClient) execStatus(ctx context.Context, id string, pid int) (beamResponse, error) {
	return b.request(ctx, http.MethodGet, fmt.Sprintf("/pods/%s/status?pid=%d", id, pid), nil)
}
