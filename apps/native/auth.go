//go:build !js

package main

import (
	"context"
	"errors"
	"net/http"

	"github.com/nsgo-dev/nsgo/core"
)

func tokenAccount(origin string) string { return "token:" + origin }

var (
	errTokenRejected = errors.New("the server rejected the access token")
	errTokenRead     = errors.New("could not read the stored access token")
)

// Authenticate the origin before sending a stored or entered token.
func authorizeWorkspace(ctx context.Context, client *workspaceClient, mac bool, secrets core.Secrets, entered string) probeResult {
	probe := probeDex(ctx, client.origin, mac, client.transport)
	if probe.err != nil || !probe.authRequired {
		return probe
	}
	token := entered
	if token == "" {
		saved, _, err := secrets.Get(tokenAccount(client.origin))
		if err != nil {
			return probeResult{authRequired: true, err: errors.Join(errTokenRead, err)}
		}
		token = saved
	}
	if token == "" {
		return probe
	}
	client.token = token
	status, err := healthStatus(ctx, client)
	if err != nil {
		return probeResult{authRequired: true, err: err}
	}
	switch status {
	case http.StatusOK:
		return probeResult{}
	case http.StatusUnauthorized:
		return probeResult{authRequired: true, err: errTokenRejected}
	default:
		return probeResult{authRequired: true, err: healthStatusError(status)}
	}
}
