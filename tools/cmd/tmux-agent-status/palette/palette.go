// Package palette defines the agent colors shared by the picker and tmux.
package palette

import (
	"slices"

	"github.com/charmbracelet/x/ansi"
)

// Muted marks idle or unknown agents and the status bar's empty count.
const Muted = ansi.BrightBlack

// Active groups states that share a color, in status bar order.
var Active = []struct {
	Color  ansi.BasicColor
	States []string
}{
	{ansi.Yellow, []string{"approval", "input", "question"}},
	{ansi.Red, []string{"error"}},
	{ansi.Green, []string{"ready"}},
	{ansi.Cyan, []string{"working"}},
}

// ForState returns the terminal color for one agent.
func ForState(state string) ansi.BasicColor {
	for _, group := range Active {
		if slices.Contains(group.States, state) {
			return group.Color
		}
	}

	return Muted
}
