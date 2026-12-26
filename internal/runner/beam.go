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

var errBeamGone = fmt.Errorf("%w: Beam sandbox does not exist", ErrUnavailable)

func (b *beamClient) request(ctx context.Context, method, endpoint string, payload any) (beamResponse, error) {
	var reply beamResponse
	var body io.Reader
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return reply, errors.New("cannot encode Beam request")
		}
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, beamOrigin+beamGateway+endpoint, body)
	if err != nil {
		return reply, errors.New("invalid Beam request")
	}
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := b.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return reply, ctx.Err()
		}
		return reply, errors.New("request to Beam failed")
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode == http.StatusNotFound {
		return reply, errBeamGone
	}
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

func (b *beamClient) connect(ctx context.Context, id string) error {
	res, err := b.request(ctx, http.MethodPost, "/pods/"+id+"/connect", map[string]any{})
	if err == nil && res.Stub != "" && res.Stub != b.stub {
		return errors.New("sandbox uses a different Beam stub")
	}
	return err
}

func (b *beamClient) ttl(ctx context.Context, id string, timeout int) error {
	_, err := b.request(ctx, http.MethodPost, "/pods/"+id+"/ttl", map[string]int{"ttl": timeout})
	return err
}

func (b *beamClient) stop(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	_, err := b.request(ctx, http.MethodPost, "/containers/"+id+"/stop", map[string]any{})
	if errors.Is(err, errBeamGone) {
		return nil
	}
	if err != nil {
		return err
	}
	for {
		reply, err := b.request(ctx, http.MethodGet, "/pods/"+id+"/status", nil)
		if errors.Is(err, errBeamGone) {
			return nil
		}
		if err != nil {
			return err
		}
		if beamTerminal(reply.Status) {
			return nil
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

func (b *beamClient) start(ctx context.Context, id, op string, args any, wait bool) (beamResponse, error) {
	jsonArgs, err := json.Marshal(args)
	if err != nil {
		return beamResponse{}, errors.New("cannot encode Beam tool arguments")
	}
	argv := []string{"/usr/bin/python3", "-I", "-c", beamHelper, op, string(jsonArgs)}
	for i, s := range argv {
		argv[i] = "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
	}
	return b.request(ctx, http.MethodPost, "/pods/"+id+"/exec", map[string]any{
		"command": strings.Join(argv, " "), "cwd": "/", "wait": wait,
	})
}

type beamToolResponse struct {
	Errno string `json:"errno"`
}

type beamToolError string

func (e beamToolError) Error() string { return "image tool failed in Beam" }

func (b *beamClient) tool(ctx context.Context, id, op string, args any, value any) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	reply, err := b.start(ctx, id, op, args, true)
	if err != nil {
		return err
	}
	if reply.PID <= 0 || !reply.Done || reply.Exit == nil || *reply.Exit != 0 {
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

func (b *beamClient) upload(ctx context.Context, id, target string, data []byte) error {
	_, err := b.request(ctx, http.MethodPost, "/pods/"+id+"/files/upload", map[string]any{
		"containerPath": target, "data": data, "mode": 0o644,
	})
	return err
}
