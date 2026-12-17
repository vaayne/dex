#!/bin/sh
set -eu
case "$1" in
 installation) echo '[{"runtimeId":"demo","installation":{"kind":"available"},"capabilities":{"mcpTransports":["stdio"]}}]'; exit;;
 models) echo '[{"runtimeId":"demo","models":{"kind":"ok","models":[{"id":"default"},{"id":"model-a"}]}}]'; exit;;
 run) shift;;
 *) exit 1;;
esac
phase=new
session="session-$$"
while [ "$1" != -- ]; do
 case "$1" in
 --resume) phase=loaded; session=$2; shift;;
 --mcp-config) config=$2; shift;;
 --append-system-prompt-file) cp "$2" cli-system; shift;;
 esac
 shift
done
text=$3
printf '%s\n' "$text" >> cli-prompts
printf '{"kind":"request","sessionId":"%s","agentPath":[],"direction":"toRuntime","id":"open","body":{"kind":"open"}}\n' "$session"
printf '{"kind":"response","sessionId":"%s","agentPath":[],"requestId":"open","body":{"kind":"opened"}}\n' "$session"
printf '{"kind":"request","sessionId":"%s","agentPath":[],"direction":"toRuntime","id":"prompt","body":{"kind":"prompt","inputId":"input"}}\n' "$session"
# Prompt dispatched
printf '{"kind":"response","sessionId":"%s","agentPath":[],"requestId":"prompt","body":{"kind":"accepted","native":{"turn":{"id":"fixture-turn","status":"inProgress","items":[]}}}}\n' "$session"
if [ -f cli-capture-mcp ]; then
 printf '%s' "$session" > cli-session-id
 cp "$config" cli-mcp
fi
if [ -f cli-capture-mcp ] && [ -p cli-release ]; then read -r release < cli-release; fi
case "$text" in
 *silent*) ;;
 *) reply=$(printf '%s' "$text" | head -1 | tr -d '"\\' | cut -c1-120)
 printf '{"kind":"frame","sessionId":"%s","body":{"events":[{"kind":"text_delta","text":"%s: %s"}]}}\n' "$session" "$phase" "$reply";;
esac
echo '{"outcome":{"kind":"completed"}}'
