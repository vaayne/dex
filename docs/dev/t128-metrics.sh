#!/usr/bin/env bash
# Usage: docs/dev/t128-metrics.sh COMMIT comparison-tables.md
# The tables must describe this revision. Count only the Status column.
set -euo pipefail
rev=$(git rev-parse --verify "${1:?Specify a commit}^{commit}")
tables=${2:?Specify the Markdown file with the section 6.0 comparison tables}
[[ "$tables" = /* ]] || tables="$PWD/$tables"
[[ -f "$tables" ]] || { echo "Missing comparison tables: $tables" >&2; exit 1; }
cd "$(git rev-parse --show-toplevel)"
metric() { printf '%s\t%s\t%s\n' "$rev" "$1" "$2"; }
web=('apps/web/src/*.ts' 'apps/web/src/*.tsx' ':!apps/web/src/lib/native-host*' ':!*.test.*' ':!*.spec.*')
go=('apps/native/*.go' ':!*_test.go')
lines() {
  # git grep exits with 1 when a metric reaches zero.
  { git grep -hE "$1" "$rev" -- "${@:2}" || [[ $? == 1 ]]; } | awk 'END {print NR}'
}

posts=$(lines 'postNativeHost\(' "${web[@]}")
events=$({ git grep -hF 'dex-native-' "$rev" -- "${web[@]}" || [[ $? == 1 ]]; } |
  awk '{gsub(/--dex-native-/, "")} /dex-native-/ {n++} END {print n+0}')
cases=$(lines 'case "' apps/native/embedded.go apps/native/host.go)
sends=$(lines 'Send\("dex-native-' "${go[@]}")
metric M1 "$((posts + events + cases + sends))"
platform=$(lines 'hostPlatform\(|isNativeMac\(|isNativeMobile\(|platform === "(ios|android|macos)"' "${web[@]}")
native=$(lines 'OSIOS|OSAndroid|OSMacOS|IdiomPhone|IdiomPad' "${go[@]}")
metric M2 "$((platform + native))"

# Inclusive S1 ranges. Update these when a listed function moves or shrinks.
# Exclude row rendering, native search actions and the background notification effect.
ranges() { git show "$rev:apps/native/$1.go" | sed -n "$2"; }
metric M3 "$({
  if ! git cat-file -e "$rev:apps/native/session_activity.go" 2>/dev/null; then
    # S3 retains Bot creation, session commands, local filters and badge formatting.
    # Do not count the notification stream or native controls that display the model.
    ranges bots '81,101p'
    ranges activity '114,143p;206,269p;316,365p'
    ranges shell '412p;429p;444,447p;472,489p;534,537p;574,578p'
  else
    # Bot previews, menu, create, mergeSessions, sessions data, actions and fork history.
    ranges bots '53,77p;103,112p;137,157p;165,213p;216,243p;246,315p;340,343p;376,386p;443,498p'
    # Recent visits, sessionActivity, live model, read state and priority.
    ranges activity '20,102p;118,422p;427,437p;460,490p;716,718p'
    ranges session_activity '14,80p'
    ranges search '19,89p'
    # Header menu order, chat metadata, task badge and artifactsPopover query.
    ranges shell '354,378p;441p;458p;473,476p;501,518p;563,566p;603,607p;787,802p'
    # Product feeds, attentionForBot, bot status and sidebar membership.
    ranges store '74,98p;331,388p;416,432p'
    ranges shell_layout '410,421p;489,490p'
  fi
} | awk 'END {print NR}')"
metric M4 "$(git ls-tree -r --name-only "$rev" apps/native | awk '/\.go$/ && !/_test\.go$/' |
  while read -r path; do git show "$rev:$path"; done | awk 'END {print NR}')"
metric M5 "$(awk -F'|' '$5 ~ /^ *open *$/ {n++} END {print n+0}' "$tables")"
