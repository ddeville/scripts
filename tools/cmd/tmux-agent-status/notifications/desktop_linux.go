package notifications

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/godbus/dbus/v5"
)

const desktopFilter = "#{?#{I/e:WAYLAND_DISPLAY},1,#{?#{I/e:DISPLAY},1,0}}"

func selectClient(_ context.Context, lines string) client {
	// A local display is sufficient for delivery, regardless of compositor.
	return chooseClient(lines, func(pid int) int { return pid })
}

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

func hyprctl(ctx context.Context, args ...string) *exec.Cmd {
	// An SSH-started tmux server may predate the desktop session.
	if os.Getenv("HYPRLAND_INSTANCE_SIGNATURE") == "" {
		args = append([]string{"-i", "0"}, args...)
	}

	return exec.CommandContext(ctx, "hyprctl", args...) // #nosec G204 -- Only fixed arguments and a numeric PID enter the dispatcher.
}

func activate(ctx context.Context, clientPID int) {
	windows, err := hyprctl(ctx, "-j", "clients").Output()
	if err != nil {
		return
	}

	// Several terminal windows can share one PID. Keep the tmux switch but
	// skip the focus request when Hyprland could raise the wrong window.
	apps := desktopApps(windows)

	pid := apps.owner(clientPID)
	if apps.count[pid] != 1 {
		return
	}

	dispatch := fmt.Sprintf(`hl.dsp.focus({ window = "pid:%d" })`, pid)
	_ = hyprctl(ctx, "dispatch", dispatch).Run()
}
