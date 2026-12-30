package notifications

import (
	"context"
	"time"

	"github.com/godbus/dbus/v5"
)

const desktopFilter = "#{?#{I/e:WAYLAND_DISPLAY},1,#{?#{I/e:DISPLAY},1,0}}"

func show(ctx context.Context, title, body string) {
	const (
		service = "org.freedesktop.Notifications"
		path    = "/org/freedesktop/Notifications"
	)

	conn, err := dbus.SessionBus()
	if err != nil {
		return
	}

	send, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	var id uint32
	if err := conn.Object(service, path).CallWithContext(send, service+".Notify", 0,
		"tmux-agent-status", uint32(0), "", title, body,
		[]string{}, map[string]dbus.Variant{}, int32(-1)).Store(&id); err != nil {
		return
	}

	// Notify can start the service. Only withdraw from that instance, since
	// a restarted server can reuse the ID for an unrelated notification.
	var owner string
	if err := conn.BusObject().CallWithContext(send, "org.freedesktop.DBus.GetNameOwner", 0, service).Store(&owner); err != nil {
		return
	}

	<-ctx.Done()

	_ = conn.Object(owner, path).Call(service+".CloseNotification", dbus.FlagNoReplyExpected, id)
}
