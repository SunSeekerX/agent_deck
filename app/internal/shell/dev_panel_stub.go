//go:build mygo_noinspector

package shell

type devNetworkPanelState struct{}

func (a *App) initDevNetworkSubscription()   {}
func (a *App) stopDevNetworkSubscription()   {}
func (a *App) ToggleDevNetworkPanel()        {}
func (a *App) registerDevNetworkShortcuts()  {}
func (a *App) closeDevNetworkOnEscape() bool { return false }
func (a *App) renderTopBarDevNetworkPill()   {}
func (a *App) renderMainContentWithDevNetwork() {
	a.renderActiveModuleSlot()
}
