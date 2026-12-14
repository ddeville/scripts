package tui_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/ddeville/scripts/tools/internal/tui"
)

func TestListResizesWithoutHidingRowsInBlankSpace(t *testing.T) {
	t.Parallel()

	list := tui.NewList()
	list.SetItems([]tui.ListItem{
		{ID: "0", Group: "Project", Title: "First", Subtitle: "Description A"},
		{ID: "1", Group: "Project", Title: "Second", Subtitle: "Description B"},
		{ID: "2", Group: "Project", Title: "Third", Subtitle: "Description C"},
		{ID: "3", Group: "Project", Title: "Fourth", Subtitle: "Description D"},
	}, "0")

	// Eight rows fit the group heading, three complete items and one title.
	list.SetSize(80, 8)

	compact := ansi.Strip(list.View())
	if strings.Count(compact, "\n")+1 != list.Height() || !strings.Contains(compact, "Fourth") {
		t.Fatalf("last title did not fit in the compact viewport:\n%s", compact)
	}

	list.SelectID("3")

	selected := ansi.Strip(list.View())
	if !strings.Contains(selected, "Fourth") || !strings.Contains(selected, "Description D") || !strings.Contains(selected, "Project") {
		t.Fatalf("selected item or group heading clipped:\n%s", selected)
	}

	list.SetSize(80, 13)

	roomy := ansi.Strip(list.View())
	if list.SelectedID() != "3" || !strings.Contains(roomy, "First") || !strings.Contains(roomy, "Description D") {
		t.Fatalf("enlarging lost selection or hid content that fits:\n%s", roomy)
	}
}
