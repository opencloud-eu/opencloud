#!/bin/bash
# Runs the opencloud server of a CI workflow until the workflow asks it to stop,
# then stops it gracefully, so that
# - its step ends successfully, instead of being killed (and shown as failed)
#   when the workflow is done
# - a server built with -cover writes its coverage counters to $GOCOVERDIR
#
# Usage: run-opencloud-server.sh <control-dir> <name> [--wrapper <url>] <command> [<args>...]
#
# The workflow asks the server to stop by creating <control-dir>/<name>.stop,
# and waits for <control-dir>/<name>.stopped (see stopOpencloudServer() in
# .woodpecker.star). With --wrapper, <command> is the ocwrapper listening on
# <url>, which is asked to stop the server it runs.

set -u

control_dir=$1
name=$2
shift 2

wrapper_url=""
if [ "${1:-}" = "--wrapper" ]; then
	wrapper_url=$2
	shift 2
fi

mkdir -p "$control_dir"
stop_file="$control_dir/$name.stop"
stopped_file="$control_dir/$name.stopped"

"$@" &
pid=$!

while [ ! -f "$stop_file" ]; do
	if ! kill -0 "$pid" 2>/dev/null; then
		# the server ended without being asked to: keep its exit code
		wait "$pid"
		exit $?
	fi
	sleep 1
done

echo "stopping $name"
if [ -n "$wrapper_url" ]; then
	curl -s -X POST "$wrapper_url/stop"
	echo
	kill "$pid"
	wait "$pid"
	status=0
else
	kill -INT "$pid"
	wait "$pid"
	status=$?
fi

echo "$name stopped with exit code $status"
touch "$stopped_file"
exit $status
