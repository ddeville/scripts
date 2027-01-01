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
  rm -rf -- "$root"
  if [[ -n $container ]]; then
    docker stop -t 1 "$container" >/dev/null
  fi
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
mkdir -p project .config/fish .codex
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

echo "Repairing a missing managed link"
ssh fixture 'unlink .config/ripgrep'
if bootstrap check >/dev/null 2>"$root/check"; then
  echo "Check missed the deleted ripgrep config link" >&2
  exit 1
fi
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
      tmux capture-pane -p -t "$pane" >&2
      tmux-agent-status status >&2
      exit 1
    fi
    sleep 0.2
  done
}

echo "Discovering a real Codex thread"
tmux -f /dev/null new-session -ds control
tmux-session --no-switch --host fixture project
pane=$(tmux list-panes -a -F '#{pane_id} #{@tm_terminal}' | awk '/\.codex-/ {print $1}')
[[ -n $pane ]]
ready() { [[ $(tmux display-message -p -t "$pane" '#{pane_title}') == *project* ]]; }
wait_for ready
prompt="Offline devbox test"
tmux send-keys -t "$pane" -l "$prompt"
tmux send-keys -t "$pane" Enter
thread_for_pane() {
  tmux-agent-status status | jq -er --arg pane "$pane" '
    .agents[] | select(.host == "fixture" and .tmux_panes == [$pane]) | .id'
}
thread=$(wait_for thread_for_pane)

echo "Reconnecting to $thread after losing SSH"
pid=$(tmux display-message -p -t "$pane" '#{pane_pid}')
sockets=("$XDG_CACHE_HOME"/tmux-session/ssh-*)
master=$(ssh -S "${sockets[0]}" -O check fixture 2>&1)
ssh -S "${sockets[0]}" -O exit fixture

# Require the same wrapper, a live remote attachment and a fresh read of
# the original conversation through the reconnected app-server proxy.
reconnected() {
  local state current
  current=$(ssh -S "${sockets[0]}" -O check fixture 2>&1) && [[ $current != "$master" ]] || return 1
  state=$(tmux display-message -p -t "$pane" '#{pane_dead}/#{pane_pid}/#{@tm_reconnecting}')
  [[ $state == "0/$pid/" && $(thread_for_pane) == "$thread" ]] &&
    tmux-agent-status status --detail "$thread" 2>"$root/detail.err" |
    jq -e --arg id "$thread" --arg prompt "$prompt" '.id == $id and .initial_prompt == $prompt' >/dev/null
}
wait_for reconnected
trap - EXIT
cleanup
echo "Devbox integration passed"
