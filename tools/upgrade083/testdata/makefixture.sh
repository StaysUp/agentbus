#!/bin/sh
# How v082.tar.gz was made: by the agentbus of the 0.8.2 release itself, so the
# data is what that release wrote.
#
#   sh makefixture.sh AGENTBUS-0.8.2 OUT.tar.gz
#
# The key is made up, and the databases hold its hash only. The test knows it too.
set -eu
bin=$1 out=$2
d=$(mktemp -d)
mkdir "$d/data" "$d/home"
key=abp_0000000000000000000000000000000000000000000000000000000000000083
(umask 077; echo "$key" > "$d/data/token")
env -i PATH=/usr/bin:/bin HOME="$d/home" AGENTBUS_HOME="$d/data" "$bin" server -listen 127.0.0.1:0 > "$d/log" 2>&1 &
pid=$!
base=
while [ -z "$base" ]; do
  kill -0 $pid || { cat "$d/log" >&2; exit 1; }
  base=$(sed -n 's/.*listening on \(http:[^, ]*\).*/\1/p' "$d/log" | head -1)
  sleep 0.1
done
# agent NAME TOOL MEMORY makes an agent from a package file, and prints its id.
agent() {
  python3 -I -c '
import json, sys
name, tool, memory = sys.argv[1:]
spec = {"name": name, "harness": tool, "access": "subscription", "mode": "direct"}
if memory: spec["memory"] = json.loads(memory)
print(json.dumps({"file": json.dumps({"package": "demo", "kind": "agent", "version": 1, "title": name, "description": "Demo.", "spec": spec})}))' "$@" |
    curl -fsS -H "Authorization: Bearer $key" -d @- "$base/api/v0/agents" | sed 's/.*"id":"\(a_[0-9a-f]*\)","name".*/\1/'
}
agent Builder claude '{"CLAUDE.md": "Run the tests.\n", "memory/notes.md": "Ünicode <notes>.\n"}' > /dev/null
agent Coder codex '{"AGENTS.md": "Run the tests.\n"}' > /dev/null
agent Plain claude '' > /dev/null
gone=$(agent Gone claude '{"CLAUDE.md": "Gone rules.\n"}')
curl -fsS -X DELETE -H "Authorization: Bearer $key" "$base/api/v0/agents/$gone"
kill -TERM $pid
wait $pid || :
tar -C "$d/data" -czf "$out" events.db jobs.db $(cd "$d/data" && ls | grep -E '^(events|jobs)\.db-wal$' || :) settings.db
