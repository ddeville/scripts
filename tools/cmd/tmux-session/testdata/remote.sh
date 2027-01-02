#!/bin/bash

# Exercise the built CLI with real local Git, tmux and zmx. SSH runs over a pipe.
# Run from tools/ in Fish on Linux with tmux, ssh, sshd and zmx on PATH.
#   set build_dir (mktemp -d)
#   go build -o "$build_dir/" ./cmd/tmux-session ./cmd/tmux-remote-pane
#   bash cmd/tmux-session/testdata/remote.sh "$build_dir/tmux-session"

set -Eeu -o pipefail
trap 'printf "Remote workspace check failed on line %s while running %s\n" "$LINENO" "$BASH_COMMAND" >&2' ERR

cli=$(realpath "$1")
bindir=$(dirname "$cli")
ssh=$(command -v ssh)
sshd=$(command -v sshd)
zmx=$(command -v zmx)
root=$(mktemp -d /tmp/tm-test.XXXXXXXX)
go build -o "$root/fork" ./cmd/tmux-session/testdata/fork.go
go build -o "$root/bridge-ping" ./cmd/tmux-session/testdata/bridge.go
go build -o "$root/worktree" ./cmd/worktree
unset TMUX TMUX_PANE TMUX_SSH_AUTH_SOCK SSH_AUTH_SOCK SSH_CONNECTION TM_REMOTE_WORKSPACE TM_BRIDGE_SOCKET ZMX_SESSION ZMX_SESSION_PREFIX
export HOME="$root/client" TMUX_TMPDIR="$root/client" SHELL=/bin/sh TERM=xterm-256color
export XDG_CONFIG_HOME="$HOME/.config" XDG_CACHE_HOME="$HOME/.cache" ZMX_DIR="$root/zmx"
mkdir -p "$HOME" "$root/bin" "$root/server/.local" "$root/server/project" "$root/server/other"
ln -s "$root/bin" "$root/server/.local/bin"
export PATH="$root/bin:$bindir:$PATH"

cleanup() {
  tmux -S "$TMUX_TMPDIR/tmux-$(id -u)/default" kill-server 2>/dev/null || :
  for socket in "$XDG_CACHE_HOME"/tmux-session/ssh-*; do
    if [[ -S $socket ]]; then
      ssh -S "$socket" -O exit fixture 2>/dev/null || :
    fi
  done
  for dir in "$root/zmx" "$root/empty"; do
    ZMX_DIR="$dir" "$zmx" list --short 2>/dev/null | while read -r id; do
      ZMX_DIR="$dir" "$zmx" kill "$id" >/dev/null 2>&1 || :
    done || :
  done
  rm -r -- "$root"
}
trap cleanup EXIT

ssh-keygen -q -t ed25519 -N '' -f "$root/host"
ssh-keygen -q -t ed25519 -N '' -f "$root/other_host"
ssh-keygen -q -t ed25519 -N '' -f "$root/identity"
echo "fixture $(cat "$root/host.pub")" >"$root/known_hosts"
cat >"$root/ssh_config" <<EOF
Host fixture
  UserKnownHostsFile $root/known_hosts
  IdentityAgent none
  IdentitiesOnly yes
  IdentityFile $root/identity
  ProxyCommand $sshd -i -f $root/sshd_config -E $root/log
EOF

# The temporary authorized key lives under /tmp, whose parent is world writable.
configure() {
  cat >"$root/sshd_config" <<EOF
HostKey $root/${1:-host}
AuthorizedKeysFile $root/identity.pub
StrictModes no
PasswordAuthentication no
KbdInteractiveAuthentication no
PermitUserRC no
AllowStreamLocalForwarding ${4:-remote}
MaxSessions ${2:-4}
SetEnv HOME=$root/server XDG_CONFIG_HOME=$root/server/.config PATH=/usr/bin:/bin ZMX_DIR=$root/${3:-zmx} EDITOR=editor
EOF
}
configure
cat >"$root/bin/ssh" <<EOF
#!/bin/sh
if [ "\$1" = -a ]; then echo "\$3" >>"$root/calls"; fi
if [ "\$3" = -fN ] && [ -e "$root/offline" ]; then exit 255; fi
exec "$ssh" -F "$root/ssh_config" "\$@"
EOF
cat >"$root/bin/zmx" <<EOF
#!/bin/sh
if [ "\$1" = attach ] && [ -f "$root/fail" ]; then exit 1; fi
if [ "\$1" = kill ] && [ -f "$root/ignore-kill" ]; then
  echo "\$2" >>"$root/ignored"
  exit 0
fi
exec "$zmx" "\$@"
EOF
printf '#!/bin/sh\nexec sleep 120\n' >"$root/bin/editor"
cat >"$root/bin/codex" <<'EOF'
#!/bin/sh
if [ "$1" = fork ]; then
  printf '%s\n' "$PWD" "$@" >>"$HOME/forks"
fi
exec cat >>"$HOME/codex-input"
EOF
chmod +x "$root/bin/"*

panes() {
  tmux list-panes -a -F '#{pane_id} #{@tm_terminal} #{?pane_dead,#{remain-on-exit-format},#{?@tm_sign_in,sign-in,#{?@tm_reconnecting,waiting,live}}}' | sort
}

wait_for() {
  for _ in {1..100}; do
    if "$@"; then return; fi
    sleep 0.1
  done
  echo "Timed out waiting for $*" >&2
  panes >&2
  tail "$root/log" >&2
  exit 1
}

expect_failure() {
  local reason=$1
  shift
  if "$@" 2>"$root/err"; then
    echo "Unexpected success running $*" >&2
    exit 1
  fi
  if ! grep -Fq -- "$reason" "$root/err"; then
    echo "Expected '$reason' in the output from $*" >&2
    cat "$root/err" >&2
    exit 1
  fi
}

open() { "$cli" --no-switch --host fixture "$@"; }
same_panes() { [[ $(panes) == "$original" ]]; }
signed_out() { grep -q "^$repo .* sign-in$" <<<"$(panes)"; }
ended() { [[ $(panes | grep -c 'Remote terminal ended$') == 3 ]]; }
disconnect() { ssh -S "$socket" -O exit fixture; }
ping_bridge() {
  tmux send-keys -t "$1" "$root/bridge-ping > $root/$2" Enter
  wait_for test -s "$root/$2"
}
bridge_sockets() {
  find "$root/server/.cache/tm-bridge" -type s | sort
}
request_close() {
  local pid
  pid=$(tmux display-message -p -t "$1" '#{pane_pid}')
  [[ $(tmux display-message -p -t "$1" '#{pane_dead}/#{@tm_wrapper}') == "0/$pid" ]]
  kill -USR1 "$pid"
}

thread=12345678-1234-1234-1234-123456789012
socket=$("$root/fork" fixture project "$thread")
[[ -S $socket && $(tail -1 "$root/calls") == "$socket" ]]
[[ $(tmux display-message -p -t r/project '#{window_name}') == codex ]]
[[ $(tmux display-message -p -t %0 '#{session_name} #{@tm_host}') == 'r/project fixture' ]]
original=$(panes)
wrappers() { tmux list-panes -a -F '#{pane_id} #{pane_pid}' | sort; }
original_wrappers=$(wrappers)
[[ $(wc -l <<<"$original") == 3 ]]
repo=$(panes | awk '/\.repo-/ {print $1}')
ping_bridge "$repo" initial
initial_sockets=$(bridge_sockets)
[[ $(wc -l <<<"$initial_sockets") == 3 ]]

# A path with a different spelling must resolve to this same workspace.
ln -s project "$root/server/project's alias"
open "project's alias"
same_panes

# A fourth pane would leave no management slot.
tmux split-window -d -t %0
wait_for same_panes
touch "$root/offline"
disconnect
offline() { [[ $(panes | grep -c ' waiting$') == 3 ]]; }
wait_for offline
codex=$(panes | awk '/\.codex-/ {print $1}')
tmux send-keys -t "$codex" offline Enter
mv "$root/offline" "$root/online"
reconnected() { same_panes && [[ $("$zmx" list | grep -c 'clients=1') == 3 ]]; }
wait_for reconnected
[[ $(wrappers) == "$original_wrappers" ]]
ping_bridge "$repo" reattached
cmp "$root/initial" "$root/reattached"
# Neither the refused split nor the lost master should leak a socket.
[[ $(bridge_sockets) == "$initial_sockets" ]]
tmux send-keys -t "$codex" online Enter
wait_for grep -q '^online$' "$root/server/codex-input"
[[ $(cat "$root/server/codex-input") == online ]]

# Reopening and reconnecting must preserve the original fork and its launch policy.
expected=$(printf '%s\n' "$root/server/project" fork --approve-for-me --cd "$root/server/project" -- "$thread")
[[ $(cat "$root/server/forks") == "$expected" ]]

# Fewer slots after reconnect must leave remaining panes waiting. If one
# disappears during the outage it must not block recovery of the survivor.
configure host 2
disconnect
waiting() { [[ $(panes | grep -c ' waiting$') == 2 && $("$zmx" list | grep -c 'clients=1') == 1 ]]; }
wait_for waiting
gone=$(panes | awk '$3=="waiting" {print $2;exit}')
"$zmx" kill "$gone"
configure
disconnect
partial() { [[ $(panes | grep -c ' live$') == 2 && $(panes | grep -c 'Remote terminal ended$') == 1 ]]; }
wait_for partial

# Reopening explicitly after the server loses all zmx state creates a layout.
configure host 4 empty
disconnect
wait_for ended
unused=$("$root/fork" fixture project "")
[[ ! -S $unused && -S $socket ]]
[[ $(panes | grep -c ' live$') == 3 ]]
[[ $(tmux display-message -p -t r/project '#{window_name}') == codex ]]
picker_started() { grep -q '^--all$' "$root/server/forks"; }
wait_for picker_started
expected=$(printf '%s\n' "$expected" "$root/server/project" fork --approve-for-me --all --cd "$root/server/project")
[[ $(cat "$root/server/forks") == "$expected" ]]

# Two wrappers in a mixed window verify their own closes. A successful
# exit status from zmx kill is insufficient while the terminal still exists.
repo=$(panes | awk '/\.repo-/ {print $1}')
editor=$(panes | awk '/\.editor-/ {print $1}')
codex=$(panes | awk '/\.codex-/ {print $1}')
tmux join-pane -d -s "$codex" -t "$editor"
local_pane=$(tmux split-window -dP -F '#{pane_id}' -t "$editor" sleep 100)
touch "$root/ignore-kill"
before=$(panes)
request_close "$editor"
wait_for test -s "$root/ignored"
[[ $(panes) == "$before" ]]
mv "$root/ignore-kill" "$root/allow-kill"
request_close "$editor"
request_close "$codex"
closed() { [[ $(panes | wc -l) == 2 && $(ZMX_DIR="$root/empty" "$zmx" list --short | wc -l) == 1 ]]; }
wait_for closed
tmux kill-pane -t "$local_pane"
only_repo() { [[ $(panes | wc -l) == 1 && $(panes) == "$repo "* ]]; }
wait_for only_repo

# Move the last pane away, lose the original session, and require a new
# login after the original master has failed a host key check.
tmux new-session -d -s local sleep 120
tmux join-pane -d -s "$repo" -t local:
configure other_host 4 empty
disconnect
wait_for signed_out
configure host 4 empty
SSH_AUTH_SOCK="$root/a new agent" open project
[[ $(tmux display-message -p -t "$repo" '#{pane_dead}/#{@tm_sign_in}/#{@tm_agent}') == "0//\"$root/a new agent\"" ]]
[[ $(ZMX_DIR="$root/empty" "$zmx" list | grep -c 'clients=1') == 2 ]]

# A fresh SSH channel without a working zmx client must fail.
touch "$root/fail"
expect_failure 'zmx did not attach' open other
mv "$root/fail" "$root/disabled"

# An idle master may expire while only failed panes remain. A split must
# restore it. Dead panes no longer have a wrapper and can be dismissed.
socket=$(tail -1 "$root/calls")
failed_pane() { tmux list-panes -s -t r/other -F '#{pane_id}' | head -1; }
disconnect
tmux kill-pane -t "$(failed_pane)"
dead=$(failed_pane)
split=$(tmux split-window -dP -F '#{pane_id}' -t "$dead")
split_ready() { [[ $(ZMX_DIR="$root/empty" "$zmx" list | grep -c 'clients=1') == 3 ]]; }
wait_for split_ready
request_close "$split"
split_closed() { [[ $(ZMX_DIR="$root/empty" "$zmx" list --short | wc -l) == 2 ]]; }
wait_for split_closed
tmux kill-pane -t "$dead"

open other
[[ $(ZMX_DIR="$root/empty" "$zmx" list | grep -c 'clients=1') == 5 ]]

# Rebuild from the remote inventory alone, retaining each terminal's ID.
terminals() { tmux list-panes -s -t r/other -F '#{@tm_terminal}' | sort; }
before=$(terminals)
tmux kill-session -t r/other
detached() { [[ $(ZMX_DIR="$root/empty" "$zmx" list | grep -c 'clients=0') == 3 ]]; }
wait_for detached
open other
[[ $(terminals) == "$before" ]]

# Ctrl-C should stop the foreground program (cat in this fixture). If it
# only interrupted local SSH, the remote terminal would still be listed.
codex=$(panes | awk '/\.codex-/ {print $1}')
tmux send-keys -t "$codex" C-c
program_exited() {
  [[ $(terminals | wc -l) == 2 && $(ZMX_DIR="$root/empty" "$zmx" list --short | grep -c '\.codex-') == 0 ]]
}
wait_for program_exited

# A local workspace with the same display name stays local on reopen.
local_open() { EDITOR=editor "$cli" --no-switch --name r/other "$HOME"; }
local_open
local_open >"$root/result"
grep -q '^Reusing tmux session: r/other-2$' "$root/result"
[[ -z $(tmux display-message -p -t r/other-2 '#{TM_REMOTE_WORKSPACE}') ]]

# A shell moved to a local session still opens worktrees on its original host.
# Create in the background, then switch the attached client to the same session.
git init -q -b master "$root/server/project"
GIT_CONFIG_GLOBAL=/dev/null git -C "$root/server/project" -c user.name=test -c user.email=test@example.com commit -q --allow-empty -m initial
wt="$root/worktree --root $root/trees"
before_side=$(ZMX_DIR="$root/empty" "$zmx" list --short | sort)
tmux send-keys -t "$repo" "env CODEX_THREAD_ID=$thread $wt create --json --fork=current side >$root/created" Enter
wait_for test -s "$root/created"
side=$(tmux display-message -p -t r/side '#{session_id}')
grep -Fq "\"id\":\"$side\"" "$root/created"
wait_for grep -Fxq "$root/trees/project/side" "$root/server/forks"
[[ $(tmux display-message -p -t r/side '#{@tm_host} #{@tm_agent}') == "fixture \"$root/a new agent\"" ]]

mkfifo "$root/input"
exec 7<>"$root/input"
tmux -C attach-session -t "$repo" <&7 >"$root/client.log" &
viewing() { [[ $(tmux list-clients -F '#{pane_id}') == "$1" ]]; }
wait_for viewing "$repo"
tmux send-keys -t "$repo" "$wt open side" Enter
switched() { [[ $(tmux list-clients -F '#{session_id}') == "$side" ]]; }
wait_for switched

# Removing the current checkout must close its other terminals first, even
# after a pane moves into an unrelated session or loses its tmux client.
tmux join-pane -d -s r/side:editor -t "$repo"
tmux kill-pane -t r/side:codex
tmux send-keys -t r/side:repo "$wt remove --yes" Enter
side_closed() {
  ! tmux has-session -t "$side" 2>/dev/null &&
    [[ $(ZMX_DIR="$root/empty" "$zmx" list --short | sort) == "$before_side" ]]
}
wait_for side_closed
[[ ! -e $root/trees/project/side ]]
[[ -z $(git -C "$root/server/project" branch --list damien/cw/side) ]]
ping_bridge "$repo" after_removal

# The new workspace must keep its management channel open during pane startup.
configure host 1 empty
expect_failure 'MaxSessions' open --bare -n scratch project

# With two slots a shell fits, and reopening reuses that terminal.
configure host 2 empty no
open --bare -n scratch project
scratch() { tmux list-panes -s -t r/scratch -F '#{@tm_terminal}'; }
terminal=$(scratch)
[[ $terminal == *.shell-* ]]
tmux send-keys -t r/scratch "env > $root/scratch-env" Enter
wait_for test -s "$root/scratch-env"
if grep -q '^TM_BRIDGE_SOCKET=' "$root/scratch-env"; then exit 1; fi
open -n scratch project
[[ $(scratch) == "$terminal" && $(tmux list-windows -t r/scratch -F '#{window_name}') == shell ]]

# A local shell needs neither EDITOR nor a Codex executable.
mkdir "$root/minimal"
ln -s "$(command -v tmux)" "$root/minimal/tmux"
EDITOR='' PATH="$root/minimal" "$cli" -b --no-switch -n scratch "$HOME"
[[ $(tmux list-windows -t '=scratch' -F '#{window_name}') == shell ]]
echo 'Remote workspace checks passed'
