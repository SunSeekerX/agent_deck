package shell

import (
	"time"

	appcfg "agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
)

func (a *App) initConfigSaveQueue() {
	makeQ := func() *uistore.SerialSaveQueue[appcfg.Config] {
		var q *uistore.SerialSaveQueue[appcfg.Config]
		q = uistore.NewSerialSaveQueue(
			func(snap appcfg.Config) error {
				return pick(a.cfgSaveFn != nil, a.cfgSaveFn, appcfg.SaveAtomic)(a.layout.ConfigFile, snap)
			},
			func(seq uint64, latest bool, err error) {
				if err != nil && latest && a.win != nil {
					a.UpdateUI(func() {
						if q.IsLatestError(seq) && !a.quitting && !a.quitModal.Open {
							a.handlePossibleFileLockError(err, a.layout.ConfigFile, i18n.T("t_common_op_save_app_config"), a.FlushConfigSave)
						}
					})
				}
			},
		)
		return q
	}
	a.cfgSavePart = host.NewSerialSaveParticipant(makeQ(), makeQ)
	a.saveCoord.Register("app_config", a.cfgSavePart)
}
func (a *App) SaveConfigAsync() { a.saveAppConfigDebounced(0) }
func (a *App) saveAppConfigDebounced(delay time.Duration) {
	if a.writable && !a.opts.Demo && a.cfgSavePart != nil {
		if q := a.cfgSavePart.Queue(); q != nil {
			q.Enqueue(a.cfg.Clone(), delay)
		}
	}
}
func (a *App) FlushConfigSave() error { return a.cfgSavePart.Flush() }
