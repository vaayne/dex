#!/bin/sh
set -eu

state=/home/dex/.local/state/dex-agent
if [ "$#" -eq 0 ]; then
    exec /usr/bin/tini -- "$0" wait-for-enrollment
fi
# The Owner controller pairs with a one-time code over docker exec stdin.
while [ ! -s "$state/device.json" ]; do
    sleep 1
done
exec /usr/local/bin/dex-agent run -state "$state" -no-auto-update
