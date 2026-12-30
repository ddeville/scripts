package notifications

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/godbus/dbus/v5"
)

// A private connection scopes the signal subscription to this alert's lifetime.
func show(ctx context.Context, _, title, body string) bool {
	const (
		service = "org.freedesktop.Notifications"
		path    = "/org/freedesktop/Notifications"
	)

	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()

	send, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	signals := make(chan *dbus.Signal, 8)
	conn.Signal(signals)

	if err := conn.AddMatchSignalContext(send, dbus.WithMatchSender(service), dbus.WithMatchObjectPath(path), dbus.WithMatchInterface(service)); err != nil {
		return false
	}

	var id uint32
	if err := conn.Object(service, path).CallWithContext(send, service+".Notify", 0,
		"tmux-agent-status", uint32(0), "", title, body,
		[]string{"default", "Open agent"}, map[string]dbus.Variant{}, int32(-1)).Store(&id); err != nil {
		return false
	}

	// Notify may start Dunst. Bind the ID to that instance since a restarted
	// server can reuse IDs for unrelated notifications.
	var owner string
	if err := conn.BusObject().CallWithContext(send, "org.freedesktop.DBus.GetNameOwner", 0, service).Store(&owner); err != nil {
		return false
	}

	for {
		select {
		case <-ctx.Done():
			_ = conn.Object(owner, path).Call(service+".CloseNotification", dbus.FlagNoReplyExpected, id)
			return false
		case signal, ok := <-signals:
			if !ok {
				return false
			}

			if signal.Sender != owner || len(signal.Body) != 2 || signal.Body[0] != id {
				continue
			}

			switch signal.Name {
			case service + ".ActionInvoked":
				if signal.Body[1] == "default" {
					return true
				}
			case service + ".NotificationClosed":
				return false
			}
		}
	}
}

func activate(ctx context.Context, pid int) {
	dispatch := fmt.Sprintf(`hl.dsp.focus({ window = "pid:%d" })`, pid)

	// An SSH-started tmux server may predate the desktop session.
	args := []string{"dispatch", dispatch}
	if os.Getenv("HYPRLAND_INSTANCE_SIGNATURE") == "" {
		args = append([]string{"-i", "0"}, args...)
	}

	_ = exec.CommandContext(ctx, "hyprctl", args...).Run() // #nosec G204 -- Only the numeric Ghostty PID enters the dispatcher.
}
