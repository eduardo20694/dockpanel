#!/bin/sh
# Runs the Dockpilot API and nginx side by side. If either one stops, the
# other is stopped too and the container exits, so Docker's restart policy
# brings the whole panel back instead of leaving nginx answering 502.
set -e

/usr/local/bin/dockerpilot &
api=$!
nginx -g 'daemon off;' &
web=$!

stop() {
  kill -TERM "$api" "$web" 2>/dev/null || true
  wait "$api" 2>/dev/null || true
  wait "$web" 2>/dev/null || true
}
trap 'stop; exit 0' TERM INT QUIT

while kill -0 "$api" 2>/dev/null && kill -0 "$web" 2>/dev/null; do
  sleep 2
done

echo "dockpilot: um dos processos parou (api=$api nginx=$web); encerrando o container" >&2
stop
exit 1
