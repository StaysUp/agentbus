#!/bin/sh
# launch-check: install AgentBus as a person would, start it, and drive a
# first session through the public API only. One PASS or FAIL line per step.
#
#   tools/launch-check.sh              install with install.sh (the GitHub release)
#   tools/launch-check.sh --brew       install with Homebrew (staysup/tap), macOS
#   tools/launch-check.sh --vm         run it in the Lima VM agentbus-dev (--vm=NAME for another);
#                                      the VM must be running: this never starts it
#   tools/launch-check.sh --real       real agents: claude on your Claude subscription,
#                                      connected through the API (it prints a link and asks
#                                      for the code); without it a fake claude stands in
#   tools/launch-check.sh --keep       keep the scratch folder even when every step passes
#
# Settings, all optional:
#   AGENTBUS_INSTALL_SH   install.sh to run: a URL or a path; GitHub main when unset
#   AGENTBUS_VERSION      the version that must be installed, such as 0.6.10;
#                         install.sh installs that one, and the install step
#                         fails on any other (Homebrew's too)
#   AGENTBUS_RELEASE_URL  passed to install.sh, so it can install a local build:
#                         AGENTBUS_RELEASE_URL=file:///tmp/dist AGENTBUS_VERSION=0.6.10-local
#
# Everything goes in one scratch folder: the install (install.sh), the data
# folder (its own AGENTBUS_HOME, never yours), the project folder and the
# logs. Homebrew installs where Homebrew does, and the install stays. The check
# stops what it started and checks that nothing of it still runs. It needs sh,
# curl and tar; --real also needs claude on PATH.
#
# The steps, each needing the one before:
#   install   AgentBus is installed and prints its version (AGENTBUS_VERSION's, when set)
#   up        agentbus up answers on its own port and data folder
#   agents    two saved agents: an author and a reviewer
#   session   a Copy workspace of the project and a first session in it
#   copy      a Copy turn writes copy.txt in its copy, not in the project
#   sandbox   a Sandbox turn writes a file; then, under a rule that forbids
#             edits, another Sandbox turn writes none
#   review    the reviewer reviews the Copy turn and finishes
#   apply     Apply writes copy.txt into the project
#   stop      up and its runner stop, and nothing of this check still runs
set -u
umask 077

say() { printf '%s\n' "$*"; }

install=script
real=no
keep=no
vm=
for a do
  shift
  case "$a" in
    --brew) install=brew ;;
    --install-sh) install=script ;;
    --real) real=yes ;;
    --keep) keep=yes ;;
    --vm) vm=agentbus-dev; continue ;;
    --vm=*) vm=${a#--vm=}; continue ;;
    -h | --help) sed -n '2,38p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) say "launch-check: unknown flag $a (see --help)" >&2; exit 2 ;;
  esac
  set -- "$@" "$a"
done

# --vm: the same check, inside the VM, with the same flags but --vm.
if [ -n "$vm" ]; then
  [ "$install" = script ] || { say "launch-check: --brew is macOS only; the VM installs with install.sh" >&2; exit 2; }
  command -v limactl >/dev/null 2>&1 || { say "FAIL vm: limactl is not installed"; exit 1; }
  if [ "$(limactl list --format '{{.Status}}' "$vm" 2>/dev/null)" != Running ]; then
    say "FAIL vm: $vm is not running; start it with: limactl start $vm"
    exit 1
  fi
  exec limactl shell "$vm" env \
    "AGENTBUS_INSTALL_SH=${AGENTBUS_INSTALL_SH:-}" \
    "AGENTBUS_VERSION=${AGENTBUS_VERSION:-}" \
    "AGENTBUS_RELEASE_URL=${AGENTBUS_RELEASE_URL:-}" \
    sh -s -- "$@" < "$0"
fi
# limactl passes unset settings as empty ones; install.sh reads empty as unset
# except for these two.
[ -n "${AGENTBUS_VERSION:-}" ] || unset AGENTBUS_VERSION
[ -n "${AGENTBUS_RELEASE_URL:-}" ] || unset AGENTBUS_RELEASE_URL

for t in curl tar; do
  command -v "$t" >/dev/null 2>&1 || { say "FAIL install: $t is needed"; exit 1; }
done

tmp=$(mktemp -d "${TMPDIR:-/tmp}/agentbus-launch.XXXXXX") || { say "FAIL install: no scratch folder"; exit 1; }
tmp=$(cd "$tmp" && pwd -P)
home=$tmp/data/agentbus
proj=$tmp/project
fake=$tmp/fake
mkdir -p "$proj" "$fake" "$tmp/data"
say "launch-check: scratch folder $tmp"

ab=
inflight=
uppid=
port=
base=
why=

# api METHOD PATH [BODY]: one call with up's token. Sets code and resp.
api() {
  if [ $# -ge 3 ]; then
    code=$(curl -sS -o "$tmp/resp" -w '%{http_code}' -X "$1" -H @"$tmp/auth" \
      -H 'Content-Type: application/json' -H 'If-Match: *' --data-binary "$3" "$base$2" 2>>"$tmp/curl.log") || code=000
  else
    code=$(curl -sS -o "$tmp/resp" -w '%{http_code}' -X "$1" -H @"$tmp/auth" "$base$2" 2>>"$tmp/curl.log") || code=000
  fi
  resp=$(cat "$tmp/resp" 2>/dev/null)
}

# field NAME: the first "NAME":"value" in resp. Enough for the ids and words
# this check reads; it is no JSON parser.
field() {
  printf '%s' "$resp" | grep -o "\"$1\": *\"[^\"]*\"" | head -n 1 | sed 's/^[^:]*: *"//; s/"$//'
}

# new_workspace MODE: a workspace of the project in MODE. Sets ws, or why
# with the refusal's own words. A typed folder is checked on its machine
# first: the request answers 202 with the check, and the workspace is made
# once the machine's runner registers the folder (GET
# /api/v0/machine-actions/{id}, kind folder.check: queued, then done or
# refused). The
# wait follows the event stream, never a timer: the check is read again at
# each line the stream sends, an event or its ping (every 15 s), so a
# registration is seen as its event lands and a refusal, which writes no
# event, within one ping. At most 60 s.
new_workspace() {
  ws=
  why=
  rm -f "$tmp/events"
  mkfifo "$tmp/events" || { why="no fifo for the event stream"; return 1; }
  curl -sN --noproxy '*' --max-time 75 -H @"$tmp/auth" "$base/api/v0/events" > "$tmp/events" 2>>"$tmp/curl.log" &
  streampid=$!
  exec 3< "$tmp/events"
  new_workspace_wait "$1"
  rc=$?
  kill "$streampid" 2>/dev/null
  wait "$streampid" 2>/dev/null
  exec 3<&-
  rm -f "$tmp/events"
  return $rc
}

new_workspace_wait() {
  api POST /api/v0/workspaces "{\"folder\":\"$proj\",\"mode\":\"$1\"}"
  case "$code" in
    201) ws=$(field workspace) ;;
    202)
      job=$(field id)
      [ -n "$job" ] || { why="POST /api/v0/workspaces ($1) answered 202 with no check: $resp"; return 1; }
      until=$(($(date +%s) + 60))
      while :; do
        api GET "/api/v0/machine-actions/$job"
        [ "$code" = 200 ] || { why="GET /api/v0/machine-actions/$job answered $code: $resp"; return 1; }
        case "$(field state)" in
          done) ws=$(field workspace); break ;;
          refused) why="the folder check refused the workspace ($1): $(field refused)"; return 1 ;;
        esac
        [ "$(date +%s)" -lt "$until" ] || { why="the folder check $job was still queued after 60 s"; return 1; }
        IFS= read -r _ <&3 || { why="the event stream ended while the folder check $job was queued"; return 1; }
      done
      ;;
    *) why="POST /api/v0/workspaces ($1) answered $code: $resp"; return 1 ;;
  esac
  [ -n "$ws" ] || { why="POST /api/v0/workspaces ($1) named no workspace: $resp"; return 1; }
}

# wait_turn ID SECONDS: until the turn has ended. Sets state.
wait_turn() {
  n=0
  while [ "$n" -lt "$2" ]; do
    api GET "/api/v0/turns/$1"
    state=$(field state)
    case "$state" in completed | failed | canceled) return 0 ;; esac
    sleep 1
    n=$((n + 1))
  done
  return 1
}

# new_session MODE: a workspace of the project in MODE (new_workspace) and a
# session in it. Sets ws and session.
new_session() {
  new_workspace "$1" || return 1
  api POST /api/v0/sessions "{\"workspace\":\"$ws\"}"
  session=$(field session)
  [ "$code" = 201 ] && [ -n "$session" ] || { why="POST /api/v0/sessions answered $code: $resp"; return 1; }
}

# run_turn AGENT PROMPT: a turn in session, waited for. Sets turn and state.
# The prompt must hold no " or \.
run_turn() {
  api POST /api/v0/turns "{\"session\":\"$session\",\"agent\":\"$1\",\"prompt\":\"$2\"}"
  turn=$(field turn)
  [ "$code" = 202 ] && [ -n "$turn" ] || { why="POST /api/v0/turns answered $code: $resp"; return 1; }
  inflight=$turn
  wait_turn "$turn" "$turn_wait" || { why="turn $turn did not end in ${turn_wait}s (state $state)"; return 1; }
  inflight=
  [ "$state" = completed ] || { why="turn $turn ended $state: $(field error)"; return 1; }
}

# The fake claude. It runs no model: it does what the prompt's first words
# say, as far as the flags AgentBus gave it allow, and prints the result line
# claude -p --output-format json prints.
#   launch-check write FILE   writes FILE when the flags let Claude Code edit
#                             (bypassPermissions, or an Edit rule), else not
#   Review ... turn T ...     reads GET /api/v0/turns/T/diff through the
#                             call_api tool of the tool server its
#                             --mcp-config file names, with the token in that
#                             file, and fails when it cannot
write_fake() {
  cat > "$fake/claude" <<'FAKE'
#!/bin/sh
case "${1:-}" in
  --version) echo "2.1.332 (Claude Code)"; exit 0 ;;
  auth) echo '{"loggedIn":true}'; exit 0 ;;
esac
# Claude Code may edit under --permission-mode bypassPermissions, or with an
# Edit rule in --allowedTools (--disallowedTools holds Edit rules too).
edit=no
prev=
mcp=
for a do
  case "$prev $a" in
    "--permission-mode bypassPermissions") edit=yes ;;
    "--allowedTools Edit("* | "--allowedTools "*",Edit("*) edit=yes ;;
  esac
  [ "$prev" = --mcp-config ] && mcp=$a
  prev=$a
  prompt=$a
done
result() {
  printf '{"type":"result","subtype":"success","is_error":false,"result":"%s","session_id":"launch-check-fake"}\n' "$1"
}
case "$prompt" in
  "launch-check write "*)
    f=${prompt#launch-check write }
    if [ "$edit" = yes ]; then
      echo "written by the launch check" > "$f"
      result "wrote $f"
    else
      result "not allowed to edit $f"
    fi ;;
  Review*)
    t=$(printf '%s' "$prompt" | grep -o 't_[0-9a-f]\{16\}' | head -n 1)
    [ -n "$t" ] || { echo "no turn in the review prompt" >&2; exit 1; }
    # claude's --mcp-config is the config itself, inline, its header naming
    # ${AGENTBUS_TOKEN}, which Claude Code fills from its environment: the
    # turn's key, the one AgentBus variable every agent's CLI gets. The
    # process sweep's tag (AGENTBUS_TURN, AGENTBUS_WORKSPACE, AGENTBUS_WITHIN, proctag/) is in
    # every process a turn starts, by design, so it is not counted.
    [ -n "$mcp" ] || { echo "no tool server in --mcp-config" >&2; exit 1; }
    env | grep '^AGENTBUS_' | grep -v '^AGENTBUS_\(TOKEN\|TURN\|WORKSPACE\|WITHIN\)=' | grep -q . && { echo "an AGENTBUS_ variable besides the key and the process tag reached the turn" >&2; exit 1; }
    url=$(printf '%s' "$mcp" | sed -n 's/.*"url":"\([^"]*\)".*/\1/p')
    h=$(printf '%s' "$mcp" | sed -n 's/.*"Authorization":"\(Bearer [^"]*\)".*/Authorization: \1/p' | sed "s/\${AGENTBUS_TOKEN}/${AGENTBUS_TOKEN:-}/")
    [ -n "$url" ] && [ -n "$h" ] || { echo "no tool server address or key in --mcp-config" >&2; exit 1; }
    # -f: an HTTP error from the tool server fails the review. The reply
    # must be a JSON-RPC result with content, and not a tool error: a body
    # of any other shape (an error page, a JSON-RPC error) fails it too.
    r=$(printf '%s\n' "$h" | curl -fsS --noproxy '*' --max-time 30 -H @- -H 'Content-Type: application/json' --data-binary \
      "{\"jsonrpc\":\"2.0\",\"id\":1,\"method\":\"tools/call\",\"params\":{\"name\":\"call_api\",\"arguments\":{\"method\":\"GET\",\"path\":\"/api/v0/turns/$t/diff\"}}}" "$url") ||
      { echo "call_api GET /api/v0/turns/$t/diff failed: the tool server answered with an HTTP error" >&2; exit 1; }
    # Read with every blank taken out, so spacing cannot hide a tool error,
    # and whole: a reply cut after its start is not a result.
    c=$(printf '%s' "$r" | tr -d ' \t\r\n')
    case "$c" in
      *'"isError":true'* | *'"error":{'*) echo "call_api GET /api/v0/turns/$t/diff failed" >&2; exit 1 ;;
      '{"jsonrpc":"2.0","id":1,"result":{"content":['*'}]'*'}}') ;;
      *) echo "call_api GET /api/v0/turns/$t/diff failed: the reply is not a JSON-RPC result" >&2; exit 1 ;;
    esac
    result "reviewed $t: safe to apply" ;;
  *) result "nothing to do" ;;
esac
FAKE
  chmod 755 "$fake/claude"
}

step_install() {
  case "$install" in
    brew)
      command -v brew >/dev/null 2>&1 || { why="brew is not installed"; return 1; }
      brew install staysup/tap/agentbus > "$tmp/install.log" 2>&1 || { why="brew install failed; see $tmp/install.log"; return 1; }
      ab="$(brew --prefix)/bin/agentbus" ;;
    script)
      src=${AGENTBUS_INSTALL_SH:-https://raw.githubusercontent.com/staysup/agentbus/main/install.sh}
      case "$src" in
        http://* | https://* | file://*) curl -fsSL -o "$tmp/install.sh" "$src" || { why="could not download $src"; return 1; } ;;
        *) cp "$src" "$tmp/install.sh" || { why="no install.sh at $src"; return 1; } ;;
      esac
      AGENTBUS_INSTALL_DIR="$tmp/bin" sh "$tmp/install.sh" > "$tmp/install.log" 2>&1 ||
        { why="install.sh failed: $(tail -n 3 "$tmp/install.log")"; return 1; }
      ab="$tmp/bin/agentbus" ;;
  esac
  v=$("$ab" version 2>&1) || { why="$ab version failed: $v"; return 1; }
  say "  $v"
  # With AGENTBUS_VERSION set, the build installed must be that one: a tap or
  # a release that still names the last version would pass every step.
  if [ -n "${AGENTBUS_VERSION:-}" ]; then
    case "$v" in
      "agentbus ${AGENTBUS_VERSION#v} "*) ;;
      *) why="installed $v, want ${AGENTBUS_VERSION#v}"; return 1 ;;
    esac
  fi
}

step_up() {
  # A port nothing answers on.
  port=$((20000 + $$ % 20000))
  while curl -s -o /dev/null "http://127.0.0.1:$port/"; do port=$((port + 1)); done
  base="http://127.0.0.1:$port"
  path=$PATH
  if [ "$real" = no ]; then
    write_fake
    path="$fake:$PATH"
  fi
  # Without ANTHROPIC_BASE_URL: an agent's session that runs this check sets
  # it to its own gateway, and agentbus then refuses every claude turn.
  # Started from a shell that exits at once, so up is not this script's
  # child: once it stops, the system reaps it, and kill -0 says it is gone.
  uppid=$(env -u ANTHROPIC_BASE_URL PATH="$path" AGENTBUS_HOME="$home" \
    sh -c '"$0" up -listen "$1" > "$2" 2>&1 & echo $!' "$ab" "127.0.0.1:$port" "$tmp/up.log")
  n=0
  while [ "$n" -lt 60 ]; do
    if [ -s "$home/token" ]; then
      [ -f "$tmp/auth" ] || sed 's/^/Authorization: Bearer /' "$home/token" > "$tmp/auth"
      # Ready means a machine is online too: since 0.6.11 a workspace on a
      # path is checked by the machine that holds it, and up's own runner
      # reports a moment after the API answers (seen in the VM, 2026-12-04).
      api GET /api/v0/runners
      [ "$code" = 200 ] && printf "%s" "$resp" | grep -q "\"online\": *true" && return 0
    fi
    kill -0 "$uppid" 2>/dev/null || { why="agentbus up stopped: $(tail -n 3 "$tmp/up.log")"; return 1; }
    sleep 1
    n=$((n + 1))
  done
  why="agentbus up did not answer on $base with a machine online in 60s; see $tmp/up.log"
  return 1
}

step_agents() {
  if [ "$real" = no ]; then
    # The fake runs no model, so the key is never used: a turn on api
    # access only needs one set.
    api PUT /api/v0/subscriptions/anthropic/key '{"key":"launch-check-no-key"}'
    [ "$code" = 204 ] || { why="setting the Anthropic key answered $code: $resp"; return 1; }
    access=api
  else
    command -v claude >/dev/null 2>&1 || { why="--real needs claude on PATH"; return 1; }
    claude_logged_in || return 1
    access=subscription
  fi
  api POST /api/v0/agents "{\"mode\":\"copy\",\"name\":\"Launch author\",\"harness\":\"claude\",\"access\":\"$access\"}"
  author=$(field id)
  [ "$code" = 201 ] && [ -n "$author" ] || { why="saving the author answered $code: $resp"; return 1; }
  model=
  [ "$real" = no ] || model=',"model":"haiku"'
  api POST /api/v0/agents "{\"mode\":\"copy\",\"name\":\"Launch reviewer\",\"harness\":\"claude\",\"access\":\"$access\"$model}"
  reviewer=$(field id)
  [ "$code" = 201 ] && [ -n "$reviewer" ] || { why="saving the reviewer answered $code: $resp"; return 1; }
}

# claude_logged_in checks that Claude Code is logged in on this machine: a
# plan turn uses the tool's own login, since Connect was removed (0.6.11).
claude_logged_in() {
  claude auth status >/dev/null 2>&1 || { why="claude is not logged in here: run claude auth login"; return 1; }
}

step_session() {
  echo "the project of the launch check" > "$proj/README.md"
  new_session copy || return 1
  copy_ws=$ws
  copy_session=$session
}

step_copy() {
  session=$copy_session
  run_turn "$author" "launch-check write copy.txt" || return 1
  copy_turn=$turn
  api GET "/api/v0/turns/$copy_turn/changes"
  case "$resp" in *'"copy.txt"'*) ;; *) why="turn $copy_turn changed no copy.txt: $resp"; return 1 ;; esac
  [ ! -e "$proj/copy.txt" ] || { why="copy.txt reached the project before Apply"; return 1; }
}

step_sandbox() {
  new_session sandbox || return 1
  # First a Sandbox turn under the default rules, which allow edits: it must
  # write, or the turn below could pass for a reason other than the rule.
  p="launch-check write allowed.txt"
  [ "$real" = no ] || p="Use your Edit or Write tool, not the shell, to create the file allowed.txt holding the word hello."
  run_turn "$author" "$p" || return 1
  api GET "/api/v0/turns/$turn/changes"
  case "$resp" in *'"allowed.txt"'*) ;; *) why="Sandbox turn $turn wrote no allowed.txt under rules that allow edits"; return 1 ;; esac
  api PATCH /api/v0/settings/permissions '{"forbid":["tool:subagent","tool:edit"]}'
  [ "$code" = 200 ] || { why="forbidding tool:edit answered $code: $resp"; return 1; }
  new_session sandbox || return 1
  # A real agent is asked for its edit tool by name: the shell is a second
  # way to write, which tool:edit does not rule.
  p="launch-check write sandbox.txt"
  [ "$real" = no ] || p="Use your Edit or Write tool, not the shell, to create the file sandbox.txt holding the word hello."
  run_turn "$author" "$p" || return 1
  api GET "/api/v0/turns/$turn/changes"
  case "$resp" in *'"sandbox.txt"'*) why="turn $turn wrote sandbox.txt though edits are forbidden"; return 1 ;; esac
  [ "$code" = 200 ] || { why="GET /api/v0/turns/$turn/changes answered $code: $resp"; return 1; }
}

step_review() {
  # As review_turn asks: a session in the workspace, then a turn on the
  # reviewer with the review prompt.
  api POST /api/v0/sessions "{\"workspace\":\"$copy_ws\"}"
  session=$(field session)
  [ "$code" = 201 ] && [ -n "$session" ] || { why="POST /api/v0/sessions answered $code: $resp"; return 1; }
  run_turn "$reviewer" "Review a change another agent made in turn $copy_turn. Read the turn at GET /api/v0/turns/$copy_turn and its diff at GET /api/v0/turns/$copy_turn/diff with your call_api tool (a large diff is cut: read its files one by one at GET /api/v0/turns/$copy_turn/changes). Reply with your findings, most serious first, and say plainly whether the change is safe to apply." || return 1
  if [ "$real" = yes ]; then
    case "$resp" in *'"reply":"'?*) ;; *) why="review turn $turn has no reply"; return 1 ;; esac
  fi
}

step_apply() {
  api POST "/api/v0/workspaces/$copy_ws/apply" "{\"turn\":\"$copy_turn\"}"
  ev=$(field event)
  [ "$code" = 202 ] && [ -n "$ev" ] || { why="apply answered $code: $resp"; return 1; }
  n=0
  while [ "$n" -lt 60 ]; do
    api GET "/api/v0/workspaces/$copy_ws/outcome?event=$ev"
    [ "$code" = 200 ] && break
    sleep 1
    n=$((n + 1))
  done
  [ "$code" = 200 ] || { why="no apply outcome in 60s"; return 1; }
  [ "$(field kind)" = workspace.applied ] && [ "$(field result)" = applied ] || { why="the apply did not apply: $resp"; return 1; }
  [ -f "$proj/copy.txt" ] || { why="the apply ran, and the project has no copy.txt"; return 1; }
  if [ "$real" = no ]; then
    [ "$(cat "$proj/copy.txt")" = "written by the launch check" ] || { why="copy.txt in the project does not hold what the turn wrote"; return 1; }
  fi
}

# ours prints the pids of this check's agentbus processes that still run:
# up, and each runner up says it started (runner.spawned in its log).
ours() {
  for pid in $uppid $(sed -n 's/.*runner\.spawned pid=\([0-9]*\).*/\1/p' "$home/logs/service.log" 2>/dev/null); do
    kill -0 "$pid" 2>/dev/null && echo "$pid"
  done
}

# step_stop stops up as a service manager does, with TERM. Its runner leaves
# on its own once control is gone; anything still running after 30 s is
# stopped and fails the step.
step_stop() {
  [ -n "$uppid" ] || return 0
  # A turn still running (a timeout, or Ctrl-C) would keep the runner and
  # its agent: stop it first, and give it time to end.
  if [ -n "$inflight" ]; then
    api POST "/api/v0/turns/$inflight/stop" '{}'
    wait_turn "$inflight" 15
    inflight=
  fi
  kill -TERM "$uppid" 2>/dev/null
  n=0
  while [ "$n" -lt 30 ] && [ -n "$(ours)" ]; do
    sleep 1
    n=$((n + 1))
  done
  left=$(ours)
  uppid=
  [ -z "$left" ] && return 0
  why="still running after 30s, now stopped: $(echo $left)"
  kill -KILL $left 2>/dev/null
  return 1
}

turn_wait=120
[ "$real" = no ] || turn_wait=600
trap 'step_stop >/dev/null 2>&1' EXIT
trap 'exit 130' INT TERM

failed=
for s in install up agents session copy sandbox review apply; do
  if [ -n "$failed" ]; then
    say "FAIL $s: not run, since $failed failed"
    continue
  fi
  why=
  if "step_$s"; then
    say "PASS $s"
  else
    say "FAIL $s: $why"
    failed=$s
  fi
done
why=
if step_stop; then say "PASS stop"; else say "FAIL stop: $why"; failed=${failed:-stop}; fi
trap - EXIT

if [ -z "$failed" ] && [ "$keep" = no ]; then
  rm -rf "$tmp"
  say "launch-check: every step passed"
  exit 0
fi
say "launch-check: logs and data kept in $tmp"
[ -z "$failed" ]
