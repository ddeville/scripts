#!/bin/bash

# Run on Linux with Docker, Go, Git, Stow, OpenSSH, tmux and jq:
#   tools/cmd/devbox-bootstrap/testdata/remote.sh
# Only the workstation needs network access. No Codex account is required.

set -Eeu -o pipefail
trap 'printf "Devbox check failed on line %s: %s\n" "$LINENO" "$BASH_COMMAND" >&2' ERR
cd "$(dirname "$0")/../../.."
root=$(mktemp -d /tmp/devbox-test.XXXXXXXX)
container=

cleanup() {
  tmux -S "$root/tmux-$(id -u)/default" kill-server 2>/dev/null || :
  for socket in "$root"/cache/tmux-session/ssh-*; do
    if [[ -S $socket ]]; then
      ssh -S "$socket" -O exit fixture 2>/dev/null || :
    fi
  done
  if [[ -n $container ]]; then
    docker stop -t 1 "$container" >/dev/null
  fi

  # The monitor's final tmux scan can recreate the socket directory.
  local deadline=$((SECONDS + 5))
  for socket in "$root"/cache/tmux-session/agents-*; do
    while [[ -S $socket ]] && ((SECONDS < deadline)); do
      sleep 0.1
    done
  done
  rm -rf -- "$root"
}
trap cleanup EXIT

echo "Building the workstation tools and SSH image"
go build -o "$root/bin/" ./cmd/devbox-bootstrap ./cmd/tmux-session ./cmd/tmux-remote-pane ./cmd/tmux-agent-status
image=$(docker build -q - <cmd/devbox-bootstrap/testdata/Dockerfile)

# Keep the workstation's Go caches for the cross-built helper and let bootstrap
# read existing Neovim checkouts. Give the test its own profile, sockets and tmux.
GOCACHE=$(go env GOCACHE)
GOMODCACHE=$(go env GOMODCACHE)
export GOCACHE GOMODCACHE
export DOCKER_CONFIG="${DOCKER_CONFIG:-$HOME/.docker}" XDG_DATA_HOME="${XDG_DATA_HOME:-$HOME/.local/share}"
unset TMUX TMUX_PANE TMUX_SSH_AUTH_SOCK SSH_AUTH_SOCK SSH_CONNECTION TM_REMOTE_WORKSPACE CODEX_HOME
export HOME="$root/home" TMUX_TMPDIR="$root" SHELL=/bin/sh TERM=xterm-256color
export XDG_CACHE_HOME="$root/cache" XDG_CONFIG_HOME="$HOME/.config"
mkdir -p "$XDG_CONFIG_HOME/tmux-agent-status"
echo 'notifications: {mode: off}' >"$XDG_CONFIG_HOME/tmux-agent-status/config.yaml"
ln -s "$(dirname "$PWD")" "$HOME/scripts"

# Run sshd over a pipe. No exposed ports, host mounts or outbound network.
container=$(docker run --rm -d --init --network none "$image" sleep 1800)
ssh-keygen -q -t ed25519 -N '' -f "$root/key"
docker exec -i -u dev "$container" install -m 600 /dev/stdin /home/dev/.ssh/authorized_keys <"$root/key.pub"
docker exec "$container" cat /etc/ssh/ssh_host_ed25519_key.pub | sed 's/^/fixture /' >"$root/known_hosts"
cat >"$root/ssh_config" <<EOF
Host fixture
  User dev
  UserKnownHostsFile $root/known_hosts
  StrictHostKeyChecking yes
  IdentityAgent none
  IdentitiesOnly yes
  IdentityFile $root/key
  ProxyCommand docker exec -i $container /usr/sbin/sshd -i
EOF
cat >"$root/bin/ssh" <<EOF
#!/bin/sh
exec "$(command -v ssh)" -F "$root/ssh_config" "\$@"
EOF
chmod +x "$root/bin/ssh"
export PATH="$root/bin:$PATH"

# Seed local settings before installation. The dummy key skips onboarding in
# the isolated container so the real Codex TUI can create a thread.
ssh fixture 'sh -e' <<'EOF'
git init -q -b master project
git -C project -c user.name=Test -c user.email=test@example.com commit -q --allow-empty -m initial
mkdir -p .config/fish .codex
echo 'set -gx LOCAL_SETTING preserved' >.config/fish/config.fish
echo '{"OPENAI_API_KEY":"sk-offline-fixture"}' >.codex/auth.json # pragma: allowlist secret
printf '[projects."/home/dev/project"]\ntrust_level = "trusted"\n' >.codex/config.toml
EOF

bootstrap() { devbox-bootstrap "$1" --profile remote --host fixture; }
echo "Provisioning the offline devbox"
bootstrap install
bootstrap check >/dev/null
before=$(ssh fixture 'readlink -f .local/bin/codex .config/nvim .local/bin/worktree')
bootstrap install >/dev/null
[[ $(ssh fixture 'readlink -f .local/bin/codex .config/nvim .local/bin/worktree') == "$before" ]]

echo "Repairing a stale tool and a missing managed link"
ssh fixture 'sh -e' <<'EOF'
unlink .config/ripgrep
# Simulate an older build of the same tag. The binary still passes --version.
cd "$(dirname "$(readlink -f .local/bin/jq)")/.."
sed -i "s/sha256:[a-f0-9]*/sha256:$(printf '%064d' 0)/" release.json
EOF
if bootstrap check >/dev/null 2>"$root/check"; then
  echo "Check missed installation drift" >&2
  exit 1
fi
grep -q '^jq ' "$root/check"
grep -q 'ripgrep-config' "$root/check"
bootstrap install >/dev/null
bootstrap check >/dev/null

echo "Checking Fish and offline Neovim startup"
ssh fixture 'sh -e' <<'EOF'
test -L .config/ripgrep
.local/bin/fish -c '
    test "$LOCAL_SETTING" = preserved
    and test "$EDITOR" = nvim
    and test -r "$INPUTRC"
    and test (command -s g) = "$HOME/.local/bin/g"
    and wt list --json >/dev/null
    and not command -q tmux-session
    and not command -q tmux-remote-pane
'
.local/bin/nvim --headless \
  +'lua if vim.v.errmsg == "" and vim.g.nvim_offline and require("lazy").stats().loaded > 1 then vim.cmd("qa!") end' \
  +cquit
EOF

wait_for() {
  local deadline=$((SECONDS + 45))
  until "$@"; do
    if ((SECONDS >= deadline)); then
      echo "Timed out waiting for $*" >&2
      if [[ -s $root/detail.err ]]; then cat "$root/detail.err" >&2; fi
      for target in r/project:codex r/project:repo r/side:codex r/side:repo; do
        tmux capture-pane -p -t "$target" >&2 || :
      done
      tmux-agent-status status >&2
      exit 1
    fi
    sleep 0.2
  done
}

thread_for_pane() {
  local id
  id=$(tmux list-panes -t "$1" -F '#{pane_id}' 2>/dev/null) || return 1
  tmux-agent-status status | jq -er --arg pane "$id" '
    .agents[] | select(.host == "fixture" and .tmux_panes == [$pane]) | .id'
}
has_prompt() {
  tmux-agent-status status --detail "$1" 2>"$root/detail.err" |
    jq -e --arg id "$1" --arg cwd "$2" --arg prompt "$prompt" '
      .id == $id and .cwd == $cwd and .initial_prompt == $prompt' >/dev/null
}

echo "Discovering a real Codex thread"
tmux -f /dev/null new-session -ds control
tmux-session --no-switch --host fixture project
pane=$(tmux display-message -p -t r/project:codex '#{pane_id}')
repo=$(tmux display-message -p -t r/project:repo '#{pane_id}')
ready() { [[ $(tmux display-message -p -t "$pane" '#{pane_title}') == *project* ]]; }
wait_for ready
prompt="Offline devbox test"
tmux send-keys -t "$pane" -l "$prompt"
tmux send-keys -t "$pane" Enter
thread=$(wait_for thread_for_pane "$pane")
wait_for has_prompt "$thread" /home/dev/project

echo "Forking $thread into a worktree from the devbox shell"
tmux send-keys -t "$repo" "wt create --no-switch --base master --fork=${thread#fixture#} side" Enter
fork=$(wait_for thread_for_pane r/side:codex)
[[ $fork != "$thread" ]]
wait_for has_prompt "$fork" /home/dev/src/worktrees/project/side
side=$(tmux display-message -p -t r/side '#{session_id}')

echo "Reconnecting both workspaces after losing SSH"
wrappers() { tmux list-panes -a -F '#{pane_id} #{pane_pid} #{pane_dead} #{@tm_reconnecting}' | sort; }
original=$(wrappers)
declare -A masters
for socket in "$XDG_CACHE_HOME"/tmux-session/ssh-*; do
  [[ -S $socket ]] || continue
  masters[$socket]=$(ssh -S "$socket" -O check fixture 2>&1)
  ssh -S "$socket" -O exit fixture
done
[[ ${#masters[@]} == 2 ]]

# Wait for both shells to reattach before sending input. Either master
# can serve a fresh read of the conversation through the app-server proxy.
reconnected() {
  local socket current
  for socket in "${!masters[@]}"; do
    current=$(ssh -S "$socket" -O check fixture 2>&1) && [[ $current != "${masters[$socket]}" ]] || return 1
  done
  [[ $(wrappers) == "$original" ]] &&
    [[ $(thread_for_pane "$pane") == "$thread" ]] &&
    [[ $(thread_for_pane r/side:codex) == "$fork" ]] &&
    has_prompt "$thread" /home/dev/project
}
wait_for reconnected

echo "Opening the same worktree through the reconnected shell"
mkfifo "$root/input"
exec 7<>"$root/input"
tmux -C attach-session -t "$repo" <&7 >"$root/client.log" &
viewing() { [[ $(tmux list-clients -F '#{pane_id}') == "$repo" ]]; }
wait_for viewing
tmux send-keys -t "$repo" 'wt open side' Enter
switched() { [[ $(tmux list-clients -F '#{session_id}') == "$side" ]]; }
wait_for switched

echo "Removing the worktree from its own shell"
tmux send-keys -t r/side:repo 'wt remove --yes' Enter
closed() { ! tmux has-session -t "$side" 2>/dev/null; }
wait_for closed
[[ $(ssh fixture 'test ! -e src/worktrees/project/side && git -C project branch --format="%(refname:short)"') == master ]]
wait_for has_prompt "$thread" /home/dev/project
trap - EXIT
cleanup
echo "Devbox integration passed"
