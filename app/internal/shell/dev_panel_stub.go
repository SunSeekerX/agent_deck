//go:build mygo_noinspector

package shell

import (
	"agent_deck/internal/core/uikit"
	"github.com/egoist/mygo/ui"
)

type devNetworkPanelState struct{}

func (a *App) initDevNetworkSubscription()                           {}
func (a *App) stopDevNetworkSubscription()                           {}
func (a *App) ToggleDevNetworkPanel()                                {}
func (a *App) handleDevNetworkShortcut(*ui.Context)                  {}
func (a *App) closeDevNetworkOnEscape() bool                         { return false }
func (a *App) renderTopBarDevNetworkPill(*ui.Context, uikit.Palette) {}
func (a *App) renderMainContentWithDevNetwork(c *ui.Context, p uikit.Palette) {
	a.renderActiveModule(c, p)
}
