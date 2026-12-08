// Package acptest provides scripts for real stdio ACP fixture processes.
package acptest

// Shell adds the wire helpers that session and discovery fixtures share.
func Shell(body string) string {
	return `#!/bin/sh
set -eu
reply() { printf '%s\n' "$1"; }
update() { printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"%s","update":%s}}\n' "$session" "$1"; }
response() { printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$request_id" "$1"; }
` + body
}

const V2 = `"result":{"protocolVersion":2,"capabilities":{"session":{}}}`

// Probe replies to discovery only. An empty newSession reply simulates EOF.
func Probe(initialize, newSession string) string {
	script := Shell(`[ "$*" = acp ]
IFS= read -r request
case "$request" in *'"method":"initialize"'*'"protocolVersion":2'*) ;; *) exit 1 ;; esac
request_id=1
response '` + initialize + `'
`)
	if newSession != "" {
		script += `IFS= read -r request
case "$request" in *'"method":"session/new"'*'dex-acp-probe-'*'"mcpServers":[]'*) ;; *) exit 1 ;; esac
request_id=2
response '` + newSession + `'
`
	}
	return script
}
