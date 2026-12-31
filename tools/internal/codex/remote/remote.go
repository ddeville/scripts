// Package remote defines how codex-remote clients are discovered by the local monitor.
package remote

// ConnectionID identifies the SSH master shared by standalone clients on one host.
const ConnectionID = "codex-remote"

// HostOption advertises the SSH destination while codex-remote owns a tmux pane.
const HostOption = "@codex_remote_host"
