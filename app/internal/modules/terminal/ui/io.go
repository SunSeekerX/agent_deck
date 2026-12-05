package ui

import (
	"fmt"
	"os"
	"time"

	"agent_deck/internal/drivers/terminal/kit"
	"agent_deck/internal/kit/i18n"
)

type terminalIORequest struct{ cancelled bool }

// terminalIOWorkers 限制不可取消的文件系统检查，避免不可达 UNC 导致无限堆积后台任务。
var terminalIOWorkers = make(chan struct{}, 4)

func (m *Module) terminalDirValidator() func(string, bool, string) error {
	if m.ws.ValidateWorkDir != nil {
		return m.ws.ValidateWorkDir
	}
	return termkit.ValidateServiceWorkDir
}

func (m *Module) terminalPathStat() func(string) (os.FileInfo, error) {
	if m.ws.StatPath != nil {
		return m.ws.StatPath
	}
	return os.Stat
}

func (m *Module) cancelTerminalIO(key string) {
	if req := m.ws.PendingIO[key]; req != nil {
		req.cancelled = true
		delete(m.ws.PendingIO, key)
	}
}

// runTerminalIO 所有状态捕获和提交均在 UI 线程；work 只接收调用时捕获的数据。
func (m *Module) runTerminalIO(key, errorTitle string, work func() error, commit func() error) {
	if m.quitting {
		return
	}
	if m.ws.PendingIO == nil {
		m.ws.PendingIO = make(map[string]*terminalIORequest)
	}
	if m.ws.PendingIO[key] != nil {
		return
	}
	req := &terminalIORequest{}
	m.ws.PendingIO[key] = req
	stopCh := m.stopCh
	go func() {
		result := make(chan error, 1)
		timer := time.NewTimer(8 * time.Second)
		defer timer.Stop()
		select {
		case terminalIOWorkers <- struct{}{}:
			go func() {
				defer func() { <-terminalIOWorkers }()
				result <- work()
			}()
		case <-stopCh:
			return
		case <-timer.C:
			m.finishTerminalIO(key, req, errorTitle, fmt.Errorf("terminal filesystem operation timed out"), nil)
			return
		}
		select {
		case err := <-result:
			m.finishTerminalIO(key, req, errorTitle, err, commit)
		case <-stopCh:
		case <-timer.C:
			m.finishTerminalIO(key, req, errorTitle, fmt.Errorf("terminal filesystem operation timed out"), nil)
		}
	}()
}

func (m *Module) finishTerminalIO(key string, req *terminalIORequest, title string, err error, commit func() error) {
	m.updateUI(func() {
		if m.ws.PendingIO[key] != req || req.cancelled {
			return
		}
		delete(m.ws.PendingIO, key)
		if m.quitting {
			return
		}
		if err == nil && commit != nil {
			err = commit()
		}
		if err != nil {
			m.toast(i18n.T(title), i18n.FormatError(err), "error")
		}
	})
}

// StartProjectServiceAsync 在后台校验工作目录后再在 UI 线程拉起常驻开发服务。
func (m *Module) StartProjectServiceAsync(projectID, serviceID string, restart bool) {
	if m.isDemo() {
		if restart {
			m.StopProjectService(projectID, serviceID)
		}
		_, _ = m.StartProjectService(projectID, serviceID, true)
		return
	}
	proj, _ := m.findProjectWorkspace(projectID)
	if proj == nil {
		return
	}
	var service termkit.ServiceSpec
	for _, candidate := range proj.Services {
		if candidate.ID == serviceID {
			service = candidate
			break
		}
	}
	if service.ID == "" {
		return
	}
	project := *proj
	prof, ok := m.findTerminalProfile(service.ProfileID)
	if !ok {
		prof = m.defaultServiceProfileForProject(project)
	}
	dir, isWSL, distro := termkit.ResolveProjectDir(project, prof, service.WorkDir)
	validate, demo := m.terminalDirValidator(), m.isDemo()
	m.runTerminalIO("service:"+projectID+":"+serviceID, "t_termcmd_toast_svc_start_failed", func() error {
		if demo {
			return nil
		}
		return validate(dir, isWSL, distro)
	}, func() error {
		current, _ := m.findProjectWorkspace(projectID)
		if current == nil || current.WindowsDir != project.WindowsDir || current.WSLDir != project.WSLDir || current.WSLDistro != project.WSLDistro || current.DefaultServiceProfileID != project.DefaultServiceProfileID {
			return nil
		}
		for _, candidate := range current.Services {
			if candidate.ID != serviceID {
				continue
			}
			if candidate != service {
				return nil
			}
			currentProf, ok := m.findTerminalProfile(candidate.ProfileID)
			if !ok {
				currentProf = m.defaultServiceProfileForProject(*current)
			}
			currentDir, currentWSL, currentDistro := termkit.ResolveProjectDir(*current, currentProf, candidate.WorkDir)
			if currentDir != dir || currentWSL != isWSL || currentDistro != distro || currentProf.Program != prof.Program || currentProf.ID != prof.ID {
				return nil
			}
			if restart {
				m.StopProjectService(projectID, serviceID)
			}
			_, err := m.startProjectService(projectID, serviceID, true, true)
			return err
		}
		return nil
	})
}
