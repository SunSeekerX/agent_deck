package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"agent_deck/internal/core/config"
	"agent_deck/internal/core/host"
	"agent_deck/internal/core/instance"
	"agent_deck/internal/core/model"
	"agent_deck/internal/core/storage"
	_ "agent_deck/internal/core/storage/duckdbdriver"
	"agent_deck/internal/core/uikit"
	"agent_deck/internal/core/updater"
	_ "agent_deck/internal/drivers/agents"
	"agent_deck/internal/drivers/sysnet"
	termkit "agent_deck/internal/drivers/terminal/kit"
	_ "agent_deck/internal/drivers/winclean"
	_ "agent_deck/internal/drivers/windrv"
	_ "agent_deck/internal/drivers/winopt"
	"agent_deck/internal/kit/applog"
	"agent_deck/internal/kit/devnet"
	"agent_deck/internal/kit/i18n"
	"agent_deck/internal/kit/uistore"
	"agent_deck/internal/kit/winelev"
	"agent_deck/internal/modules/chat"
	"agent_deck/internal/modules/disk_lens"
	"agent_deck/internal/modules/mcp_server"
	"agent_deck/internal/modules/quickstart/relay_dir"
	"agent_deck/internal/modules/sessions"
	softwaremgr "agent_deck/internal/modules/software_manager"
	"agent_deck/internal/shell"
	"github.com/egoist/mygo"
	_ "github.com/egoist/mygo/locales/ja"
	_ "github.com/egoist/mygo/locales/zh-Hans"
	_ "github.com/egoist/mygo/locales/zh-Hant"
	"github.com/egoist/mygo/ui"
)

func main() {
	if handled, code := handleEarlyHookAndSkillsCLI(os.Args[1:]); handled {
		os.Exit(code)
	}
	termkit.EnsureConsoleCtrlCEnabled()
	if handled, code := softwaremgr.HandleInternal(os.Args[1:]); handled {
		os.Exit(code)
	}
	if handled, code := winelev.HandleInternal(os.Args[1:]); handled {
		os.Exit(code)
	}
	if handled, code := updater.HandleInternalUpdateArgs(os.Args[1:]); handled {
		os.Exit(code)
	}
	if spec, ok := termkit.ParseElevatedTerminalArgs(os.Args[1:]); ok {
		if err := runElevatedTerminalApp(spec); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		return
	}
	var (
		demoMode         bool
		portableMode     bool
		useRealData      bool
		dataDir          string
		configPath       string
		themeArg         string
		langArg          string
		logLevelArg      string
		moduleArg        string
		openFileArg      string
		openPathArgs     []string
		showVersion      bool
		relaunchWait     bool
		internalMFTScan  bool
		mftTarget        string
		mftPipe          string
		initialImportURI    string
		initialTermChain    string
		initialCompareReq   *host.CompareRoutePayload
	)

	// 在 flag.Parse() 之前优先识别增强 CLI 子命令（mcp-serve / notify / open / term），兼容前置或后置 --data-dir/--portable
	if subcmd, preGlobal, subArgs := splitCLISubcommand(os.Args[1:]); subcmd != "" {
		combined := append(append([]string(nil), preGlobal...), subArgs...)
		switch subcmd {
		case "mcp-serve":
			if err := runMCPServeCLI(combined); err != nil {
				fmt.Fprintln(os.Stderr, err.Error())
				os.Exit(1)
			}
			return
		case "notify":
			if err := runNotifyCLI(combined); err != nil {
				fmt.Fprintln(os.Stderr, err.Error())
				os.Exit(1)
			}
			return
		case "open":
			fs := flag.NewFlagSet("open", flag.ContinueOnError)
			fs.BoolVar(&demoMode, "demo", false, "")
			fs.BoolVar(&portableMode, "portable", false, "")
			fs.BoolVar(&useRealData, "real-data", false, "")
			fs.StringVar(&dataDir, "data-dir", "", "")
			fs.StringVar(&configPath, "config", "", "")
			fs.StringVar(&themeArg, "theme", "", "")
			fs.StringVar(&langArg, "lang", "", "")
			fs.StringVar(&logLevelArg, "log-level", "", "")
			var fileFlag string
			fs.StringVar(&fileFlag, "file", "", "要打开的文件路径（支持 path[:line[:col]]）")
			fs.StringVar(&openFileArg, "open-file", "", "要打开的文件路径（支持 path[:line[:col]]）")
			_ = fs.Parse(combined)
			if strings.TrimSpace(openFileArg) == "" {
				openFileArg = strings.TrimSpace(fileFlag)
			}
			initialImportURI = relaydir.FindImportURIInArgs(fs.Args())
			if strings.TrimSpace(openFileArg) != "" {
				openPathArgs = append(openPathArgs, strings.TrimSpace(openFileArg))
			}
			openPathArgs = append(openPathArgs, collectPositionalLaunchPaths(fs.Args())...)
			if strings.TrimSpace(openFileArg) == "" && len(openPathArgs) > 0 {
				openFileArg = openPathArgs[0]
			}
		case "compare":
			cwd, _ := os.Getwd()
			parsed, cerr := parseCompareCLIArgs(combined, cwd)
			if cerr != nil {
				fmt.Fprintln(os.Stderr, cerr.Error())
				if parsed.BCQuick {
					os.Exit(100)
				}
				os.Exit(2)
			}
			if parsed.Headless {
				os.Exit(runHeadlessCompareCLI(parsed))
			}
			if parsed.SelectLeft || parsed.WithLeft {
				if resolveCompareWithLeftPayload(&parsed, detectDevMode()) {
					os.Exit(parsed.ExitCode)
				}
			}
			demoMode = parsed.Demo
			portableMode = parsed.Portable
			useRealData = parsed.UseRealData
			dataDir = parsed.DataDir
			configPath = parsed.ConfigPath
			themeArg = parsed.Theme
			langArg = parsed.Lang
			logLevelArg = parsed.LogLevel
			moduleArg = string(host.ModuleCompare)
			reqCopy := parsed.Payload
			initialCompareReq = &reqCopy
		case "term":
			fs := flag.NewFlagSet("term", flag.ContinueOnError)
			fs.BoolVar(&demoMode, "demo", false, "")
			fs.BoolVar(&portableMode, "portable", false, "")
			fs.BoolVar(&useRealData, "real-data", false, "")
			fs.StringVar(&dataDir, "data-dir", "", "")
			fs.StringVar(&configPath, "config", "", "")
			fs.StringVar(&themeArg, "theme", "", "")
			fs.StringVar(&langArg, "lang", "", "")
			fs.StringVar(&logLevelArg, "log-level", "", "")
			_ = fs.Parse(preGlobal)
			cwd, _ := os.Getwd()
			initialTermChain = formatTerminalChainArgv(subArgs, cwd)
			if initialTermChain == "" {
				initialTermChain = "new-tab"
			}
		}
	} else {
		flag.BoolVar(&demoMode, "demo", false, "演示模式：使用隔离示例数据，不读写真实 Agent 配置")
		flag.BoolVar(&portableMode, "portable", false, "便携模式：强制将全部数据存放在可执行文件同目录 .\\data 下")
		flag.BoolVar(&useRealData, "real-data", false, "开发模式下挂载真实生产数据目录（%APPDATA%\\agent_deck）联调")
		flag.StringVar(&dataDir, "data-dir", "", "指定自定义数据根目录（最高优先级）")
		flag.StringVar(&configPath, "config", "", "指定隔离的应用配置文件路径")
		flag.StringVar(&themeArg, "theme", "", "临时覆盖外观模式：system / light / dark")
		flag.StringVar(&langArg, "lang", "", "临时覆盖界面语言（如 zh-Hans / en / ja / ar / auto）")
		flag.StringVar(&logLevelArg, "log-level", "", "临时覆盖日志级别：debug / info / warn / error")
		flag.StringVar(&moduleArg, "module", "", "启动时默认打开的模块：quickstart / agents / accounts / sessions / mcp / rules / gateway / supported / env / network / wintweak / disk / software / drivers / cleaner / history / heatmap / settings / about / terminal / workspace / commands / assistant / chat / ssh / sftp")
		flag.StringVar(&openFileArg, "open-file", "", "启动时在代码工作台打开指定文件（支持 path / path:line / path:line:col）")
		flag.BoolVar(&showVersion, "version", false, "显示应用版本并退出")
		flag.BoolVar(&relaunchWait, "relaunch-wait", false, "管理员提权重启时退避等待旧实例释放单实例锁（内部参数）")
		flag.BoolVar(&internalMFTScan, "internal-mft-scan", false, "内部提权 NTFS MFT 扫描子进程入口")
		flag.StringVar(&mftTarget, "mft-target", "", "内部 MFT 扫描目标卷或目录路径")
		flag.StringVar(&mftPipe, "mft-pipe", "", "内部 MFT 扫描结果回传 Named Pipe 名称")
		flag.Parse()
		initialImportURI = relaydir.FindImportURIInArgs(flag.Args())
		if strings.TrimSpace(openFileArg) != "" {
			openPathArgs = append(openPathArgs, strings.TrimSpace(openFileArg))
		}
		openPathArgs = append(openPathArgs, collectPositionalLaunchPaths(flag.Args())...)
	}

	if internalMFTScan {
		if err := disklens.RunInternalMFTScan(mftTarget, mftPipe); err != nil {
			fmt.Fprintln(os.Stderr, err.Error())
			os.Exit(1)
		}
		return
	}

	if showVersion {
		version := updater.DisplayVersion()
		if updater.BuildCommit != "" {
			version += " (" + updater.BuildCommit + ")"
		}
		fmt.Println("AgentDeck " + version)
		return
	}

	if !demoMode && strings.TrimSpace(os.Getenv("AGENT_DECK_DEMO")) == "1" {
		demoMode = true
	}
	if strings.TrimSpace(themeArg) == "" {
		themeArg = strings.TrimSpace(os.Getenv("AGENT_DECK_THEME"))
	}
	if strings.TrimSpace(langArg) == "" {
		langArg = strings.TrimSpace(os.Getenv("AGENT_DECK_LANG"))
	}
	if strings.TrimSpace(logLevelArg) == "" {
		logLevelArg = strings.TrimSpace(os.Getenv("AGENT_DECK_LOG_LEVEL"))
	}
	isDev := detectDevMode()
	if isDev {
		devnet.InstallDefaultTransport()
		devnet.Enable(true)
	}
	if !useRealData && strings.TrimSpace(os.Getenv("AGENT_DECK_USE_REAL_DATA")) == "1" {
		useRealData = true
	}

	var appearanceOverride appcfg.AppearanceMode
	if trimmed := strings.TrimSpace(themeArg); trimmed != "" {
		appearanceOverride = appcfg.ParseAppearance(trimmed)
	}

	appName := "AgentDeck"
	if demoMode || strings.TrimSpace(configPath) != "" {
		appName = "AgentDeck Preview"
	} else if isDev {
		if useRealData {
			appName = "AgentDeck Dev (Real)"
		} else {
			appName = "AgentDeck Dev"
		}
	}
	mygo.App.SetName(appName)

	var resolvedLayout appcfg.DataLayout
	var initialLayout *appcfg.DataLayout
	var initialConfig *appcfg.Config
	var initialConfigErr error
	// 将进程全局活跃布局与 MyGo 全部运行路径（UserData/Cache/Logs/Temp）严格隔离到解析后的数据根目录，
	// 开发态业务数据收敛于仓库根 dev_data/，便携版收敛于 .\data\；MyGo GPU 着色器缓存按用户选择保留系统目录。
	if !demoMode {
		if layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{
			DataDir:       strings.TrimSpace(dataDir),
			ConfigPath:    strings.TrimSpace(configPath),
			ForcePortable: portableMode,
			DevMode:       isDev,
			UseRealData:   useRealData,
		}); err == nil && strings.TrimSpace(layout.Root) != "" {
			resolvedLayout = layout
			layoutCopy := layout
			initialLayout = &layoutCopy
			appcfg.SetActiveLayout(layout)
			_ = os.MkdirAll(layout.Root, 0o755)
			_ = os.MkdirAll(layout.CacheDir, 0o755)
			_ = os.MkdirAll(layout.LogsDir, 0o755)
			_ = os.MkdirAll(layout.TempDir, 0o755)
			mygo.App.SetPath(mygo.PathUserData, layout.Root)
			mygo.App.SetPath(mygo.PathCache, layout.CacheDir)
			mygo.App.SetPath(mygo.PathLogs, layout.LogsDir)
			mygo.App.SetPath(mygo.PathTemp, layout.TempDir)
			if strings.TrimSpace(layout.CacheDir) != "" && (layout.Mode != appcfg.DataModeInstalled || strings.TrimSpace(os.Getenv("TURSO_GO_CACHE_DIR")) == "") {
				_ = os.Setenv("TURSO_GO_CACHE_DIR", layout.CacheDir)
			}
		}
	} else if demoTmp, derr := os.MkdirTemp("", "agent_deck_demo_*"); derr == nil {
		mygo.App.SetPath(mygo.PathUserData, demoTmp)
		mygo.App.SetPath(mygo.PathCache, demoTmp)
		mygo.App.SetPath(mygo.PathLogs, demoTmp)
		mygo.App.SetPath(mygo.PathTemp, demoTmp)
		_ = os.Setenv("TURSO_GO_CACHE_DIR", demoTmp)
		defer func() { _ = os.RemoveAll(demoTmp) }()
	}

	// 若恰好在更新热替换瞬间被用户双击启动：先记录本进程启动时的磁盘 EXE 身份并等待目录级更新锁释放，
	// 若自身映像已被移走则自动转发启动原位新版；等待更新锁超时绝不能静默继续启动。
	exePath := executablePath()
	startupExeID := ""
	if !demoMode && !isDev && exePath != "" {
		startupExeID = updater.SnapshotExeIdentity(exePath)
		updCtx, updCancel := context.WithTimeout(context.Background(), 20*time.Second)
		forwarded, werr := updater.WaitIfUpdatingAndForward(updCtx, exePath, os.Args[1:])
		updCancel()
		if werr != nil {
			applog.ShowFatalErrorDialog("AgentDeck", "AgentDeck is currently applying an update. Please wait a moment and try launching again.\n\n"+werr.Error())
			fmt.Fprintln(os.Stderr, werr)
			os.Exit(1)
		}
		if forwarded {
			return
		}
	}

	var launchBroker *instance.Broker
	if !demoMode && runtime.GOOS == "windows" {
		cwd, _ := os.Getwd()
		for attempt := 0; attempt < 3; attempt++ {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			broker, primary, err := instance.Acquire(ctx, resolvedLayout.Root, instance.Launch{Args: os.Args[1:], WorkingDir: cwd}, relaunchWait)
			cancel()
			if err != nil {
				applog.ShowFatalErrorDialog("AgentDeck", "Unable to coordinate this data directory's running instance:\n\n"+err.Error())
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if !primary {
				return
			}
			launchBroker = broker
			if !isDev && exePath != "" {
				releasePrimary := func() {
					if launchBroker != nil {
						launchBroker.Close()
						launchBroker = nil
					}
				}
				postCtx, postCancel := context.WithTimeout(context.Background(), 20*time.Second)
				postAct, perr := updater.CheckPostPrimaryUpdateRace(postCtx, exePath, startupExeID, os.Args[1:], releasePrimary)
				postCancel()
				if perr != nil {
					releasePrimary()
					applog.ShowFatalErrorDialog("AgentDeck", "AgentDeck is currently applying an update. Please wait a moment and try launching again.\n\n"+perr.Error())
					fmt.Fprintln(os.Stderr, perr)
					os.Exit(1)
				}
				if postAct == updater.PostPrimaryForwarded {
					releasePrimary()
					return
				}
				if postAct == updater.PostPrimaryRetryPrimary {
					releasePrimary()
					continue
				}
			}
			break
		}
		if launchBroker == nil {
			applog.ShowFatalErrorDialog("AgentDeck", "AgentDeck is currently applying an update. Please wait a moment and try launching again.")
			os.Exit(1)
		}
		defer func() {
			if launchBroker != nil {
				launchBroker.Close()
			}
		}()
	} else if !demoMode && !isDev && strings.TrimSpace(configPath) == "" {
		acquired := mygo.App.RequestSingleInstanceLock()
		if !acquired && relaunchWait {
			deadline := time.Now().Add(4 * time.Second)
			for time.Now().Before(deadline) {
				time.Sleep(150 * time.Millisecond)
				if mygo.App.RequestSingleInstanceLock() {
					acquired = true
					break
				}
			}
		}
		if !acquired {
			return
		}
	}
	// 赢得单实例主身份后（且仍在开库之前！）再执行更新启动健康看门狗：
	// 若恢复失败或回滚后自动重拉旧版失败（StartActionAbort），严禁继续开库或无锁运行，直接弹窗提示并退出！
	if !demoMode && !isDev && exePath != "" {
		releaseBeforeRollback := func() {
			if launchBroker != nil {
				launchBroker.Close()
				launchBroker = nil
			}
		}
		startRes := updater.CheckUpdatedStart(filepath.Dir(exePath), resolvedLayout.Root, updater.BuildVersion, releaseBeforeRollback)
		switch startRes.Action {
		case updater.StartActionRelaunched:
			return
		case updater.StartActionAbort:
			msg := "AgentDeck could not finish recovering from a previous update. Your backup has been preserved; please relaunch AgentDeck or check directory permissions."
			if startRes.Err != nil {
				msg += "\n\n" + startRes.Err.Error()
			}
			applog.ShowFatalErrorDialog("AgentDeck", msg)
			fmt.Fprintln(os.Stderr, msg)
			os.Exit(1)
		}
	}
	// 赢得单实例锁后立即初始化结构化日志落盘、debug.SetCrashOutput 崩溃捕获、无控制台 stderr 捕获与上次异常退出哨兵
	logCfg := appcfg.DefaultLoggingConfig()
	if !demoMode && strings.TrimSpace(resolvedLayout.ConfigFile) != "" {
		res, lerr := appcfg.Load(resolvedLayout.ConfigFile)
		res.Config.Normalize()
		cfgCopy := res.Config
		initialConfig = &cfgCopy
		initialConfigErr = lerr
		if lerr == nil {
			logCfg = res.Config.Logging
		}
	}
	effectiveLogLevel := applog.ParseLevel(logCfg.EffectiveLevel(isDev, logLevelArg))
	buildProf := strings.TrimSpace(updater.BuildProfile)
	if buildProf == "" {
		if demoMode {
			buildProf = "demo"
		} else if isDev {
			buildProf = "dev"
		} else {
			buildProf = "release"
		}
	}
	_, logInitErr := applog.Init(applog.Options{
		LogsDir:            resolvedLayout.LogsDir,
		FileName:           "app.jsonl",
		Level:              effectiveLogLevel,
		MaxSizeMB:          logCfg.MaxSizeMB,
		MaxFiles:           logCfg.MaxFiles,
		MaxAgeDays:         logCfg.MaxAgeDays,
		Compress:           logCfg.Compress,
		KeepCrashReports:   logCfg.KeepCrashReports,
		MirrorStderr:                 isDev,
		EnableCrashCapture:           !demoMode,
		EnableSentinel:               !demoMode,
		SuppressSyntheticUncleanExit: isDev,
		BridgeStdLog:                 true,
		AppVersion:         updater.DisplayVersion(),
		BuildCommit:        updater.BuildCommit,
		BuildProfile:       buildProf,
		DataMode:           string(resolvedLayout.Mode),
	})
	uistore.SetPanicHandler(func(scope string, recovered any, stack []byte) {
		applog.ReportRecoveredPanicWithStack("uistore", scope, recovered, stack, nil)
	})
	defer func() {
		if rec := recover(); rec != nil {
			rep := applog.ReportRecoveredPanic("main", "main_goroutine", rec, nil)
			_ = applog.CloseAbnormal(&rep)
			if !demoMode && !isDev {
				applog.ShowFatalErrorDialog("AgentDeck", fmt.Sprintf("AgentDeck encountered an unexpected error and had to close.\n\n%s\n\nCrash report: %s", rep.Summary, rep.FilePath))
			}
			fmt.Fprintf(os.Stderr, "AgentDeck panic: %v (report: %s)\n", rec, rep.FilePath)
			os.Exit(2)
		}
		_ = applog.Close()
	}()
	if logInitErr != nil {
		fmt.Fprintf(os.Stderr, "applog init warning: %v\n", logInitErr)
	}
	if !demoMode && strings.TrimSpace(resolvedLayout.TempDir) != "" {
		tmpDir := resolvedLayout.TempDir
		applog.Go("main", "cleanup_stale_temp", func() {
			_ = appcfg.CleanupStaleTempFiles(tmpDir, 24*time.Hour)
		})
	}
	applog.L("main").Info("AgentDeck starting",
		"version", updater.DisplayVersion(),
		"commit", updater.BuildCommit,
		"profile", buildProf,
		"dev", isDev,
		"demo", demoMode,
		"data_mode", string(resolvedLayout.Mode),
		"log_level", effectiveLogLevel.String(),
	)

	mygo.App.SetLanguages(i18n.SupportedTags()...)
	mygo.App.SetMenu(nil)

	if appearanceOverride != "" {
		mygo.Theme.SetSource(toThemeSource(appearanceOverride))
	}

	// 演示隔离模式（--demo）默认不挂载系统托盘与全局热键；
	// 开发热重载（mygo dev）保持托盘正常显示，并在每次启动创建托盘前自动回收上一次被强杀遗留的旧托盘句柄，避免图标堆积。
	shellOpts := shell.Options{
		Demo:                 demoMode,
		DevMode:              isDev,
		UseRealData:          useRealData,
		Portable:             portableMode,
		DataDir:              strings.TrimSpace(dataDir),
		ConfigPath:           strings.TrimSpace(configPath),
		AppearanceOverride:   appearanceOverride,
		LanguageOverride:     strings.TrimSpace(langArg),
		LogLevelOverride:     strings.TrimSpace(logLevelArg),
		InitialModule:        host.ModuleID(strings.TrimSpace(moduleArg)),
		InitialImportURI:     initialImportURI,
		InitialLayout:        initialLayout,
		InitialConfig:        initialConfig,
		InitialConfigErr:     initialConfigErr,
		DisableTrayAndHotKey: demoMode,
	}
	attachStorageHooks(&shellOpts)
	deckApp := shell.New(shellOpts, defaultFeatures()...)

	mygo.App.OnLocaleChanged(deckApp.HandleHostLocaleChanged)
	handleSecondLaunch := func(argv []string, workingDir string) {
		if cmpReq, ok := parseComparePayloadFromSecondInstance(argv, workingDir, isDev); ok {
			deckApp.Navigate(host.ModuleCompare, *cmpReq)
			deckApp.ShowAndFocus()
			return
		}
		if termChain := parseTermChainFromArgs(argv, workingDir); termChain != "" {
			deckApp.HandleTerminalCLIArgs(termChain)
			deckApp.ShowAndFocus()
			return
		}
		if uri := relaydir.FindImportURIInArgs(argv); uri != "" {
			deckApp.HandleImportURI(uri)
		}
		if mod := parseModuleFromArgs(argv); mod != "" {
			deckApp.HandleSecondInstanceModule(mod)
		}
		if pathSpecs := parseOpenPathsFromArgs(argv); len(pathSpecs) > 0 {
			resolved := make([]string, 0, len(pathSpecs))
			for _, spec := range pathSpecs {
				resolved = append(resolved, resolveLaunchFileSpec(spec, workingDir))
			}
			deckApp.HandleOpenPathsArg(resolved)
		}
		deckApp.ShowAndFocus()
	}
	mygo.App.OnSecondInstance(func(argv []string, workingDir string) {
		mygo.RunOnMain(func() { handleSecondLaunch(argv, workingDir) })
	})
	mygo.App.OnWindowAllClosed(func() {
		if !deckApp.CanKeepAliveInTray() {
			mygo.App.Quit()
		}
	})
	mygo.App.OnBeforeQuit(deckApp.HandleBeforeQuit)
	mygo.App.OnQuitCanceled(func() {
		deckApp.MarkQuitting(false)
	})
	mygo.App.OnWillQuit(func(*mygo.QuitEvent) {
		if launchBroker != nil {
			launchBroker.StopAccepting()
		}
		if !updater.HasScheduledRelaunch() && !updater.HasPendingElevatedHandoff() {
			updater.ConfirmHealthyStart()
		}
		deckApp.Shutdown()
	})

	mygo.App.WhenReady(func() {
		appIcon := uikit.AppIconPNG()
		if isDev {
			appIcon = uikit.DevAppIconPNG()
		}
		_ = mygo.App.Dock.SetIcon(appIcon)

		title := deckApp.WindowTitle()
		cfg := deckApp.Config()
		displays := mygo.Screen.Displays()
		minW, minH := appcfg.EffectiveMinWindowSize(cfg.EffectiveUIScale())
		minW, minH = shell.ClampMinWindowSizeToDisplays(minW, minH, displays)
		initW, initH, initX, initY, hasPos, initMax := cfg.EffectiveStartupWindowBounds()
		if initW < minW {
			initW = minW
		}
		if initH < minH {
			initH = minH
		}
		initBounds, hasPos := shell.FitStartupWindowBounds(
			mygo.Rectangle{X: initX, Y: initY, Width: initW, Height: initH},
			hasPos && !demoMode,
			displays,
		)
		initW, initH = initBounds.Width, initBounds.Height
		minW = min(minW, initW)
		minH = min(minH, initH)
		var initPos *mygo.Point
		if hasPos && !demoMode {
			initPos = &mygo.Point{X: initBounds.X, Y: initBounds.Y}
		}
		lightP := uikit.PaletteForOptions(cfg.NormalizedThemePreset(), false, cfg.EffectiveThemeBrightness())
		darkP := uikit.PaletteForOptions(cfg.NormalizedThemePreset(), true, cfg.EffectiveThemeBrightness())
		bgExpr := fmt.Sprintf("light-dark(#%02x%02x%02x, #%02x%02x%02x)",
			lightP.Canvas.R, lightP.Canvas.G, lightP.Canvas.B,
			darkP.Canvas.R, darkP.Canvas.G, darkP.Canvas.B)

		win := mygo.NewWindow(mygo.WindowOptions{
			Title:           title,
			Width:           initW,
			Height:          initH,
			Position:        initPos,
			MinWidth:        minW,
			MinHeight:       minH,
			Maximized:       initMax && !demoMode,
			Hidden:          true,
			TitleBarStyle:   mygo.TitleBarHiddenInset,
			TitleBarHeight:  46,
			BackgroundColor: bgExpr,
			Vibrancy:        toWindowVibrancy(cfg.Terminal.NormalizedWindowVibrancy()),
			Content:         ui.View(deckApp.View),
		})
		if op := cfg.Terminal.EffectiveBackgroundOpacity(); op < 100 {
			win.SetOpacity(float64(op) / 100.0)
		}
		_ = win.SetIcon(appIcon)
		_ = uikit.SetWindowCornerPreference(win.NativeHandle(), uikit.WindowCornerRound)
		win.OnClose(deckApp.HandleWindowClose)
		win.OnReadyToShow(func() {
			_ = uikit.SetWindowCornerPreference(win.NativeHandle(), uikit.WindowCornerRound)
			deckApp.RevealInitialWindow()
			if chain := strings.TrimSpace(initialTermChain); chain != "" {
				initialTermChain = ""
				deckApp.HandleTerminalCLIArgs(chain)
			}
			if initialCompareReq != nil {
				req := *initialCompareReq
				initialCompareReq = nil
				deckApp.Navigate(host.ModuleCompare, req)
			}
		})
		deckApp.AttachWindow(win)
		if launchBroker != nil {
			launchBroker.SetHandler(func(launch instance.Launch) {
				deckApp.UpdateUI(func() { handleSecondLaunch(launch.Args, launch.WorkingDir) })
			})
		}
		if len(openPathArgs) > 0 {
			cwd, _ := os.Getwd()
			resolved := make([]string, 0, len(openPathArgs))
			for _, spec := range openPathArgs {
				resolved = append(resolved, resolveLaunchFileSpec(spec, cwd))
			}
			deckApp.HandleOpenPathsArg(resolved)
		} else if spec := strings.TrimSpace(openFileArg); spec != "" {
			deckApp.HandleOpenFileArg(spec)
		}
	})

	if err := mygo.App.Run(); err != nil {
		rep := applog.RecordFatalError("main", "mygo_app_run", err, nil)
		_ = applog.CloseAbnormal(&rep)
		if !demoMode && !isDev {
			applog.ShowFatalErrorDialog("AgentDeck", fmt.Sprintf("AgentDeck failed to start or exited with an error:\n\n%s\n\nLog file: %s", err.Error(), rep.FilePath))
		}
		fmt.Fprintf(os.Stderr, "AgentDeck fatal error: %v (report: %s)\n", err, rep.FilePath)
		os.Exit(1)
	}
	applog.L("main").Info("AgentDeck exited cleanly")
	// 若存在待提交的更新助手交接：在释放单实例锁之前先提交并等待助手获取目录更新锁（零空窗锁交接）；
	// 若提交写盘失败或助手已过期退出，绝不静默关闭应用——释放单实例锁后重新拉起当前旧版并提示用户重试。
	if updater.HasPendingElevatedHandoff() {
		if err := updater.CommitElevatedHandoffAndWaitLock(12 * time.Second); err != nil {
			applog.L("main").Error("commit update handoff failed; reopening current version", "error", err)
			updater.CancelElevatedHandoff()
			if launchBroker != nil {
				launchBroker.Close()
				launchBroker = nil
			}
			if exePath != "" {
				cwd, _ := os.Getwd()
				_ = updater.RelaunchSelf(exePath, cwd, os.Args[1:])
			}
			if !demoMode && !isDev {
				applog.ShowFatalErrorDialog("AgentDeck", "Update handoff could not complete (helper unavailable or commit failed). AgentDeck has been reopened without applying the update.\n\n"+err.Error())
			}
			return
		}
	}
	if launchBroker != nil {
		launchBroker.Close()
		launchBroker = nil
	}
	if err := updater.ExecuteScheduledRelaunch(); err != nil {
		applog.L("main").Error("relaunch after update failed", "error", err)
	}
}

// buildDevMode 由构建脚本通过 -ldflags "-X main.buildDevMode=1" 注入，使 build:debug 独立产物默认以开发态运行
var buildDevMode = ""

func detectDevMode() bool {
	return detectDevModeFrom(buildDevMode, os.Getenv, executablePath())
}

func executablePath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return exe
}

func detectDevModeFrom(buildFlag string, getenv func(string) string, exePath string) bool {
	bf := strings.TrimSpace(buildFlag)
	if strings.EqualFold(bf, "1") || strings.EqualFold(bf, "true") {
		return true
	}
	if getenv != nil {
		if strings.EqualFold(strings.TrimSpace(getenv("MYGO_ENV")), "development") {
			return true
		}
		if strings.TrimSpace(getenv("MYGO_DEV")) == "1" ||
			strings.TrimSpace(getenv("MYGO_DEV_WINDOWS")) != "" ||
			strings.TrimSpace(getenv("MYGO_DEV_URL")) != "" {
			return true
		}
	}
	if exePath != "" {
		norm := strings.ToLower(strings.ReplaceAll(exePath, `\`, "/"))
		if strings.Contains(norm, "/.mygo/dev/") || strings.Contains(norm, "/go-build") {
			return true
		}
	}
	return false
}

func toThemeSource(mode appcfg.AppearanceMode) mygo.ThemeSource {
	switch mode {
	case appcfg.AppearanceLight:
		return mygo.ThemeLight
	case appcfg.AppearanceDark:
		return mygo.ThemeDark
	default:
		return mygo.ThemeSystem
	}
}

func toWindowVibrancy(raw string) mygo.Vibrancy {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "mica":
		return mygo.VibrancyMica
	case "acrylic":
		return mygo.VibrancyAcrylic
	case "tabbed":
		return mygo.VibrancyTabbed
	default:
		return mygo.VibrancyNone
	}
}

// parseModuleFromArgs 从二次拉起进程的命令行参数中解析 --module / -module 参数值
func parseModuleFromArgs(argv []string) string {
	for i := 0; i < len(argv); i++ {
		arg := strings.TrimSpace(argv[i])
		low := strings.ToLower(arg)
		switch {
		case low == "--module" || low == "-module":
			if i+1 < len(argv) {
				if v := strings.TrimSpace(argv[i+1]); v != "" && !strings.HasPrefix(v, "-") {
					return v
				}
			}
		case strings.HasPrefix(low, "--module="):
			if v := strings.TrimSpace(arg[len("--module="):]); v != "" {
				return v
			}
		case strings.HasPrefix(low, "-module="):
			if v := strings.TrimSpace(arg[len("-module="):]); v != "" {
				return v
			}
		}
	}
	return ""
}

func resolveLaunchFileSpec(spec, workingDir string) string {
	spec = strings.Trim(strings.TrimSpace(spec), `"`)
	if spec == "" || workingDir == "" || filepath.IsAbs(spec) {
		return spec
	}
	return filepath.Join(workingDir, spec)
}

// launchPathDedupeKey 对启动参数路径去重时，仅对 Windows 盘符路径及 WSL UNC 主机/发行版前缀忽略大小写，
// 对 WSL Linux 子路径、POSIX 绝对路径与 ssh:// URI 严格保留原始大小写。
func launchPathDedupeKey(raw string) string {
	slash := strings.ReplaceAll(raw, `\`, "/")
	low := strings.ToLower(slash)
	if strings.HasPrefix(low, "ssh://") || strings.HasPrefix(raw, "/") {
		return raw
	}
	if strings.HasPrefix(low, "//wsl.localhost/") || strings.HasPrefix(low, "//wsl$/") {
		rest := strings.TrimPrefix(slash, "//")
		parts := strings.Split(rest, "/")
		if len(parts) >= 2 {
			host := strings.ToLower(parts[0])
			distro := strings.ToLower(parts[1])
			if len(parts) == 2 {
				return "//" + host + "/" + distro
			}
			return "//" + host + "/" + distro + "/" + strings.Join(parts[2:], "/")
		}
	}
	return strings.ToLower(raw)
}

func collectPositionalLaunchPaths(args []string) []string {
	var out []string
	seen := make(map[string]bool, len(args))
	for _, raw := range args {
		arg := strings.Trim(strings.TrimSpace(raw), `"`)
		if arg == "" || strings.HasPrefix(arg, "-") {
			continue
		}
		if relaydir.FindImportURIInArgs([]string{arg}) != "" {
			continue
		}
		key := launchPathDedupeKey(arg)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, arg)
	}
	return out
}

// parseOpenPathsFromArgs 从二次拉起或拖拽到可执行文件的命令行参数中解析全部待打开文件路径/目录（兼容 --open-file / --file / open <paths...> / 直接位置参数）。
func parseOpenPathsFromArgs(argv []string) []string {
	var out []string
	seen := make(map[string]bool, len(argv))
	add := func(raw string) {
		v := strings.Trim(strings.TrimSpace(raw), `"`)
		if v == "" || strings.HasPrefix(v, "-") {
			return
		}
		if relaydir.FindImportURIInArgs([]string{v}) != "" {
			return
		}
		key := launchPathDedupeKey(v)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, v)
	}
	sawOpen := false
	for i := 0; i < len(argv); i++ {
		arg := strings.TrimSpace(argv[i])
		if arg == "" {
			continue
		}
		low := strings.ToLower(arg)
		switch {
		case low == "--open-file" || low == "-open-file" || low == "--file" || low == "-file":
			if i+1 < len(argv) {
				add(argv[i+1])
				i++
			}
		case strings.HasPrefix(low, "--open-file="):
			add(arg[len("--open-file="):])
		case strings.HasPrefix(low, "-open-file="):
			add(arg[len("-open-file="):])
		case strings.HasPrefix(low, "--file="):
			add(arg[len("--file="):])
		case strings.HasPrefix(low, "-file="):
			add(arg[len("-file="):])
		case low == "open" && !sawOpen && len(out) == 0:
			sawOpen = true
		case low == "--data-dir" || low == "-data-dir" || low == "--config" || low == "-config" ||
			low == "--theme" || low == "-theme" || low == "--lang" || low == "-lang" ||
			low == "--log-level" || low == "-log-level" || low == "--module" || low == "-module" ||
			low == "--mft-target" || low == "-mft-target" || low == "--mft-pipe" || low == "-mft-pipe":
			i++
		case strings.HasPrefix(arg, "-"):
			continue
		default:
			add(arg)
		}
	}
	return out
}

// parseOpenFileFromArgs 从二次拉起进程的命令行参数中解析 --open-file / --file / open <path> 参数值
func parseOpenFileFromArgs(argv []string) string {
	paths := parseOpenPathsFromArgs(argv)
	if len(paths) == 0 {
		return ""
	}
	return paths[0]
}

// splitCLISubcommand 在 flag.Parse() 之前识别首个非 flag 子命令（mcp-serve / notify / open / term）并保留前置全局存储参数
func splitCLISubcommand(args []string) (subcmd string, preGlobal []string, subArgs []string) {
	for i := 0; i < len(args); i++ {
		arg := strings.TrimSpace(args[i])
		if arg == "" {
			continue
		}
		if _, isQC := bcQuickSwitch(arg); isQC {
			return "compare", nil, append(append([]string{arg}, preGlobal...), args[i+1:]...)
		}
		if !strings.HasPrefix(arg, "-") {
			low := strings.ToLower(arg)
			switch low {
			case "mcp-serve", "notify", "open", "term", "compare":
				return low, preGlobal, args[i+1:]
			default:
				return "", nil, nil
			}
		}
		low := strings.ToLower(arg)
		switch {
		case low == "--portable" || low == "-portable" ||
			low == "--real-data" || low == "-real-data" ||
			strings.HasPrefix(low, "--portable=") || strings.HasPrefix(low, "-portable=") ||
			strings.HasPrefix(low, "--real-data=") || strings.HasPrefix(low, "-real-data=") ||
			strings.HasPrefix(low, "--data-dir=") || strings.HasPrefix(low, "-data-dir=") ||
			strings.HasPrefix(low, "--config=") || strings.HasPrefix(low, "-config="):
			preGlobal = append(preGlobal, arg)
		case low == "--data-dir" || low == "-data-dir" || low == "--config" || low == "-config":
			preGlobal = append(preGlobal, arg)
			if i+1 < len(args) {
				i++
				preGlobal = append(preGlobal, args[i])
			}
		default:
			// 遇到其它普通 GUI flag（如 --demo / --version / --module / --internal-mft-scan），走原有主入口
			return "", nil, nil
		}
	}
	return "", nil, nil
}

// parseTermChainFromArgs 从二次拉起或命令行参数中解析 `term <...>` 复合终端指令链。
func parseTermChainFromArgs(argv []string, workingDir string) string {
	for i := 0; i < len(argv); i++ {
		arg := strings.TrimSpace(argv[i])
		if arg == "" {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			if !strings.EqualFold(arg, "term") {
				return ""
			}
			chain := formatTerminalChainArgv(argv[i+1:], workingDir)
			if chain == "" {
				return "new-tab"
			}
			return chain
		}
		low := strings.ToLower(arg)
		switch {
		case low == "--portable" || low == "-portable" ||
			low == "--real-data" || low == "-real-data" ||
			low == "--demo" || low == "-demo" ||
			strings.Contains(arg, "="):
			continue
		case low == "--data-dir" || low == "-data-dir" ||
			low == "--config" || low == "-config" ||
			low == "--theme" || low == "-theme" ||
			low == "--lang" || low == "-lang" ||
			low == "--log-level" || low == "-log-level":
			i++
		default:
			return ""
		}
	}
	return ""
}

// formatTerminalChainArgv 将 OS 拆解后的 `term` 子命令参数安全重组为供 termkit.SplitTerminalChainString 解析的字符串，
// 保留含空格/分号/反斜杠的 Windows 路径与参数，并将相对 `-d` 路径按拉起进程的工作目录归一化。
func formatTerminalChainArgv(args []string, workingDir string) string {
	if len(args) == 0 {
		return ""
	}
	if len(args) == 1 {
		return strings.TrimSpace(args[0])
	}
	parts := make([]string, 0, len(args))
	expectDir := false
	for _, raw := range args {
		tok := raw
		if expectDir {
			tok = normalizeCLITermDir(tok, workingDir)
			expectDir = false
		} else if tok == "-d" || strings.EqualFold(tok, "--dir") ||
			strings.EqualFold(tok, "--startingdirectory") || strings.EqualFold(tok, "--starting-directory") {
			expectDir = true
		} else if eq := strings.IndexByte(tok, '='); eq > 2 && strings.HasPrefix(tok, "--") {
			key := strings.ToLower(tok[:eq])
			if key == "--dir" || key == "--startingdirectory" || key == "--starting-directory" {
				tok = tok[:eq+1] + normalizeCLITermDir(tok[eq+1:], workingDir)
			}
		}
		parts = append(parts, quoteTerminalChainToken(tok))
	}
	return strings.TrimSpace(strings.Join(parts, " "))
}

func normalizeCLITermDir(raw, workingDir string) string {
	s := strings.TrimSpace(raw)
	// Windows 资源管理器右键磁盘根目录（如 C:\）时，注册表 "%V" 会展开为 "C:\"，导致尾部 \" 被转义成 C:"
	if len(s) == 3 && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) && s[1] == ':' && s[2] == '"' {
		s = s[:2] + `\`
	}
	s = strings.Trim(s, `"`)
	if s == "" {
		return ""
	}
	if workingDir != "" && !filepath.IsAbs(s) && !strings.HasPrefix(s, "~") &&
		!strings.HasPrefix(s, "/") && !strings.HasPrefix(s, `\`) && !(len(s) >= 2 && s[1] == ':') {
		return filepath.Join(workingDir, s)
	}
	return s
}

func quoteTerminalChainToken(tok string) string {
	if tok == ";" {
		return ";"
	}
	if tok == "" {
		return `""`
	}
	if !strings.ContainsAny(tok, " \t\r\n'\";") && !strings.HasSuffix(tok, `\`) {
		return tok
	}
	if !strings.ContainsRune(tok, '\'') {
		return "'" + tok + "'"
	}
	esc := strings.ReplaceAll(tok, `"`, `\"`)
	if strings.HasSuffix(esc, `\`) {
		esc += `\`
	}
	return `"` + esc + `"`
}

// runMCPServeCLI 无 GUI 运行本地 Stdio JSON-RPC 2.0 MCP Server，供 Claude Code / Codex / Cursor / Antigravity 直接拉起
func runMCPServeCLI(args []string) error {
	return runMCPServeCLIWithIO(args, os.Stdin, os.Stdout)
}

func runMCPServeCLIWithIO(args []string, r io.Reader, w io.Writer) error {
	var (
		dataDir      string
		configPath   string
		addrOverride string
		portableMode bool
		useRealData  bool
	)
	fs := flag.NewFlagSet("mcp-serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&dataDir, "data-dir", "", "指定自定义数据根目录")
	fs.StringVar(&configPath, "config", "", "指定隔离的应用配置文件路径")
	fs.StringVar(&addrOverride, "addr", "", "覆盖本地环回 MCP HTTP 代理地址（默认读取配置）")
	fs.BoolVar(&portableMode, "portable", false, "便携模式")
	fs.BoolVar(&useRealData, "real-data", false, "开发模式下挂载真实生产数据目录")
	if err := fs.Parse(args); err != nil {
		return err
	}

	isDev := detectDevMode()
	if !useRealData && strings.TrimSpace(os.Getenv("AGENT_DECK_USE_REAL_DATA")) == "1" {
		useRealData = true
	}
	layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{
		DataDir:       strings.TrimSpace(dataDir),
		ConfigPath:    strings.TrimSpace(configPath),
		ForcePortable: portableMode,
		DevMode:       isDev,
		UseRealData:   useRealData,
	})
	if err != nil {
		return fmt.Errorf("resolve AgentDeck data layout: %w", err)
	}
	appcfg.SetActiveLayout(layout)
	if strings.TrimSpace(layout.CacheDir) != "" && (layout.Mode != appcfg.DataModeInstalled || strings.TrimSpace(os.Getenv("TURSO_GO_CACHE_DIR")) == "") {
		_ = os.Setenv("TURSO_GO_CACHE_DIR", layout.CacheDir)
	}
	cfgRes, _ := appcfg.Load(layout.ConfigFile)
	cfg := cfgRes.Config
	cfg.Normalize()

	if r == os.Stdin && w == os.Stdout {
		// mcp-serve 严格占用 stdout 进行 JSON-RPC 2.0 通信：每个进程写入独立 PID 日志文件避免 Windows 多实例轮转锁冲突，绝不污染 stdout
		_, _ = applog.Init(applog.Options{
			LogsDir:            layout.LogsDir,
			FileName:           fmt.Sprintf("mcp_serve_pid%d.jsonl", os.Getpid()),
			ArchivePrefix:      "mcp_serve_",
			Level:              applog.ParseLevel(cfg.Logging.EffectiveLevel(isDev, os.Getenv("AGENT_DECK_LOG_LEVEL"))),
			MaxSizeMB:          cfg.Logging.MaxSizeMB,
			MaxFiles:           cfg.Logging.MaxFiles,
			MaxAgeDays:         cfg.Logging.MaxAgeDays,
			Compress:           cfg.Logging.Compress,
			KeepCrashReports:   cfg.Logging.KeepCrashReports,
			MirrorStderr:       false,
			EnableCrashCapture: false,
			EnableSentinel:     false,
			BridgeStdLog:       true,
			AppVersion:         updater.DisplayVersion(),
			BuildCommit:        updater.BuildCommit,
			BuildProfile:       "mcp_serve",
			DataMode:           string(layout.Mode),
		})
		defer func() { _ = applog.Close() }()
		applog.L("mcp_serve").Info("starting stdio MCP server", "data_root", layout.Root)
	}

	mcpAddr := strings.TrimSpace(addrOverride)
	if mcpAddr == "" {
		mcpAddr = cfg.EffectiveMCPServerAddr()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 第一重保障：若本机活体桌面 GUI 实例已开启环回 HTTP MCP 且归属同一数据目录，直接透明代理 Stdio JSON-RPC 至 /mcp，
	// 零数据库锁竞争，并自动享有活体 GUI 的 Zvec 语义检索与桌面通知/文件跳转能力；
	// 除纯手动指定 --addr（且未指定 --data-dir/--config/--portable/--real-data）场景外，严格按 data_dir 隔离校验，
	// 严禁把数据目录 B 的请求代理到占用同端口的数据目录 A 实例。
	explicitAddrOnly := strings.TrimSpace(addrOverride) != "" &&
		strings.TrimSpace(dataDir) == "" &&
		strings.TrimSpace(configPath) == "" &&
		!portableMode && !useRealData
	expectedDataDir := ""
	if !explicitAddrOnly {
		expectedDataDir = layout.Root
	}
	shouldProbeHTTP := strings.TrimSpace(addrOverride) != "" ||
		(strings.TrimSpace(dataDir) == "" && strings.TrimSpace(configPath) == "") ||
		cfg.MCPServerEnabled
	if shouldProbeHTTP && strings.TrimSpace(mcpAddr) != "" {
		probeCtx, probeCancel := context.WithTimeout(ctx, 350*time.Millisecond)
		guiOnline := mcpserver.ProbeHTTPHealthForDataDir(probeCtx, mcpAddr, expectedDataDir)
		probeCancel()
		if guiOnline {
			return mcpserver.ServeStdioProxyWithToken(ctx, r, w, mcpAddr, cfg.MCPServerAuthToken)
		}
	}

	// 第二重保障：使用轻量 SharedReadOnly 模式打开存储中枢，彻底跳过 Pebble KV / DuckDB / Zvec 排他锁，
	// 即使桌面 GUI 正在运行（未开启 HTTP MCP）或并发拉起多个 mcp-serve 实例也能无锁共享同一数据目录。
	hub, err := storage.OpenHub(layout, storage.HubOptions{
		AppVersion:          updater.BuildVersion,
		HotCacheMB:          0,
		MaxBackups:          cfg.Storage.MaxBackups,
		EnableZvec:          false,
		BackupBeforeUpgrade: false,
		SharedReadOnly:      true,
	})
	if err != nil {
		return fmt.Errorf("open AgentDeck storage hub: %w", err)
	}
	defer hub.Close()

	store := &readOnlyMCPSessionStore{hub: hub}
	exe := executablePath()

	srv := mcpserver.New(mcpserver.Dependencies{
		Hub:     hub,
		DataDir: layout.Root,
		Store:   store,
		BuildHandoff: func(detail *model.SessionDetail, _, _ string) (any, error) {
			if detail == nil {
				return nil, fmt.Errorf("session detail is nil")
			}
			return chatarena.BuildDeterministicHandoff(*detail), nil
		},
		ServerVersion: updater.DisplayVersion(),
		NotifyDesktop: func(ctx context.Context, in mcpserver.NotifyInput) error {
			// 仅当目标环回 HTTP MCP 服务归属同一数据目录（或纯 --addr 显式指定）时透传通知，
			// 避免向占用同端口的其他数据目录实例误发通知；未匹配或未在线时静默成功不阻断 AI CLI。
			if strings.TrimSpace(mcpAddr) == "" {
				return nil
			}
			probeCtx, probeCancel := context.WithTimeout(ctx, 250*time.Millisecond)
			matched := mcpserver.ProbeHTTPHealthForDataDir(probeCtx, mcpAddr, expectedDataDir)
			probeCancel()
			if !matched {
				return nil
			}
			_ = postLocalNotify(ctx, mcpAddr, cfg.MCPServerAuthToken, in.Title, in.Body, in.Level)
			return nil
		},
		OpenWorkspaceFile: func(_ context.Context, in mcpserver.OpenFileInput) error {
			if strings.TrimSpace(exe) == "" {
				return fmt.Errorf("cannot locate AgentDeck executable")
			}
			spec := strings.TrimSpace(in.Path)
			if in.Line > 0 {
				if in.Col > 0 {
					spec = fmt.Sprintf("%s:%d:%d", spec, in.Line, in.Col)
				} else {
					spec = fmt.Sprintf("%s:%d", spec, in.Line)
				}
			}
			cmdArgs := []string{"--open-file", spec}
			if strings.TrimSpace(dataDir) != "" {
				cmdArgs = append(cmdArgs, "--data-dir", strings.TrimSpace(dataDir))
			}
			if strings.TrimSpace(configPath) != "" {
				cmdArgs = append(cmdArgs, "--config", strings.TrimSpace(configPath))
			}
			if portableMode {
				cmdArgs = append(cmdArgs, "--portable")
			}
			cmd := exec.Command(exe, cmdArgs...)
			return cmd.Start()
		},
		ScanPorts: sysnet.ScanListeningPorts,
	})

	return srv.ServeStdio(ctx, r, w)
}

// readOnlyMCPSessionStore 为 mcp-serve 提供零写入的只读会话查询与详情加载适配，
// 避免触发 sessions.OpenStoreWithHub 的索引重建与命令修复写操作。
type readOnlyMCPSessionStore struct {
	hub *storage.Hub
}

func (s *readOnlyMCPSessionStore) DB() *sql.DB {
	if s == nil || s.hub == nil {
		return nil
	}
	return s.hub.SessionsReadDB()
}

func (s *readOnlyMCPSessionStore) ReadSessions(read func(storage.SQLReader) error) error {
	if s == nil || s.hub == nil {
		return storage.ErrSessionsMirrorUnavailable
	}
	return s.hub.ReadSessions(read)
}

func (s *readOnlyMCPSessionStore) Search(q model.SearchQuery) ([]model.SessionMeta, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}
	var (
		where []string
		args  []any
	)
	if v := strings.TrimSpace(q.AgentID); v != "" {
		where = append(where, "agent_id = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(q.EnvID); v != "" {
		where = append(where, "env_id = ?")
		args = append(args, v)
	}
	sqlQuery := `
		SELECT
			session_key, agent_id, agent_name, env_id, env_label, session_id,
			title, summary, project_dir, model, created_at, last_active_at,
			message_count, total_input_tokens, total_output_tokens,
			source_path, source_size, source_mtime, resume_command, format
		FROM sessions_meta`
	if len(where) > 0 {
		sqlQuery += " WHERE " + strings.Join(where, " AND ")
	}
	sqlQuery += " ORDER BY last_active_at DESC, session_key ASC LIMIT ? OFFSET ?"
	args = append(args, limit, offset)

	var results []model.SessionMeta
	err := s.ReadSessions(func(db storage.SQLReader) error {
		rows, err := db.Query(sqlQuery, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var m model.SessionMeta
			if err := rows.Scan(
				&m.Key, &m.AgentID, &m.AgentName, &m.EnvID, &m.EnvLabel, &m.SessionID,
				&m.Title, &m.Summary, &m.ProjectDir, &m.Model, &m.CreatedAt, &m.LastActiveAt,
				&m.MessageCount, &m.TotalInputTokens, &m.TotalOutputTokens,
				&m.SourcePath, &m.SourceSize, &m.SourceMtime, &m.ResumeCommand, &m.Format,
			); err != nil {
				return err
			}
			results = append(results, m)
		}
		return rows.Err()
	})
	return results, err
}

func (s *readOnlyMCPSessionStore) LoadDetailCached(meta model.SessionMeta) (model.SessionDetail, error) {
	ckey := fmt.Sprintf("ro_sdet:%s@%d:%d", meta.Key, meta.SourceMtime, meta.SourceSize)
	if s != nil && s.hub != nil && s.hub.Cache != nil && meta.Key != "" {
		if v, ok := s.hub.Cache.GetObject(ckey); ok {
			if det, valid := v.(model.SessionDetail); valid {
				return det, nil
			}
		}
	}
	det, err := sessions.LoadDetail(meta)
	if err != nil {
		return det, err
	}
	if s != nil && s.hub != nil && s.hub.Cache != nil && meta.Key != "" {
		s.hub.Cache.SetObject(ckey, det)
	}
	return det, nil
}

// runNotifyCLI 向本机运行中的 AgentDeck MCP /notify 环回端点投递 Hook 通知；
// 参数错误、内容为空或 GUI 未在线/返回非 2xx 时返回非 nil error（退出码非 0），以便 Hook 正确触发响铃 fallback。
func runNotifyCLI(args []string) error {
	return runNotifyCLIWithStdin(args, os.Stdin, isStdinTerminal())
}

func isStdinTerminal() bool {
	if os.Stdin == nil {
		return true
	}
	fi, err := os.Stdin.Stat()
	if err != nil {
		return true
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

type notifyStdinPayload struct {
	Title         string `json:"title"`
	Message       string `json:"message"`
	Body          string `json:"body"`
	HookEventName string `json:"hook_event_name"`
	Level         string `json:"level"`
}

func readOptionalNotifyStdinJSON(r io.Reader) (notifyStdinPayload, bool) {
	if r == nil {
		return notifyStdinPayload{}, false
	}
	ch := make(chan []byte, 1)
	go func() {
		data, err := io.ReadAll(io.LimitReader(r, 32*1024))
		if err == nil {
			ch <- data
			return
		}
		ch <- nil
	}()
	var raw []byte
	select {
	case raw = <-ch:
	case <-time.After(120 * time.Millisecond):
		return notifyStdinPayload{}, false
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return notifyStdinPayload{}, false
	}
	var payload notifyStdinPayload
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return notifyStdinPayload{}, false
	}
	return payload, true
}

func runNotifyCLIWithStdin(args []string, stdin io.Reader, stdinIsTerminal bool) error {
	var (
		title        string
		body         string
		level        string
		source       string
		event        string
		addr         string
		dataDir      string
		configPath   string
		portableMode bool
		useRealData  bool
	)
	fs := flag.NewFlagSet("notify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	fs.StringVar(&title, "title", "", "通知标题")
	fs.StringVar(&body, "body", "", "通知正文")
	fs.StringVar(&level, "level", "info", "通知级别：info | success | warning | error")
	fs.StringVar(&source, "source", "", "Hook 来源标识（如 claude / codex）")
	fs.StringVar(&event, "event", "", "Hook 事件标识（如 notification / stop / task_completed）")
	fs.StringVar(&addr, "addr", "", "覆盖本地环回 MCP Server 地址（默认读取配置）")
	fs.StringVar(&dataDir, "data-dir", "", "指定自定义数据根目录")
	fs.StringVar(&configPath, "config", "", "指定隔离的应用配置文件路径")
	fs.BoolVar(&portableMode, "portable", false, "便携模式")
	fs.BoolVar(&useRealData, "real-data", false, "开发模式下挂载真实生产数据目录")
	if err := fs.Parse(args); err != nil {
		return err
	}

	title = strings.TrimSpace(title)
	body = strings.TrimSpace(body)
	level = strings.TrimSpace(level)
	source = strings.TrimSpace(source)
	event = strings.TrimSpace(event)

	if !stdinIsTerminal && stdin != nil {
		if payload, ok := readOptionalNotifyStdinJSON(stdin); ok {
			if event == "" {
				event = strings.TrimSpace(payload.HookEventName)
			}
			if title == "" {
				title = strings.TrimSpace(payload.Title)
			}
			if body == "" {
				body = strings.TrimSpace(payload.Message)
				if body == "" {
					body = strings.TrimSpace(payload.Body)
				}
			}
			if (level == "" || level == "info") && strings.TrimSpace(payload.Level) != "" {
				level = strings.TrimSpace(payload.Level)
			}
		}
	}

	if title == "" && body == "" && fs.NArg() > 0 {
		body = strings.TrimSpace(strings.Join(fs.Args(), " "))
	}

	if title == "" && (source != "" || event != "") {
		switch {
		case source != "" && event != "":
			title = fmt.Sprintf("AgentDeck · %s (%s)", source, event)
		case source != "":
			title = fmt.Sprintf("AgentDeck · %s", source)
		default:
			title = fmt.Sprintf("AgentDeck · %s", event)
		}
	}
	if body == "" && (source != "" || event != "") {
		switch {
		case source != "" && event != "":
			body = fmt.Sprintf("Hook event: %s (source: %s)", event, source)
		case event != "":
			body = fmt.Sprintf("Hook event: %s", event)
		default:
			body = fmt.Sprintf("Notification from %s", source)
		}
	}
	if title == "" && body == "" {
		return fmt.Errorf("notify requires --title, --body, --source, --event, or a message argument")
	}

	targetAddr := strings.TrimSpace(addr)
	var authToken string
	isDev := detectDevMode()
	if !useRealData && strings.TrimSpace(os.Getenv("AGENT_DECK_USE_REAL_DATA")) == "1" {
		useRealData = true
	}
	if layout, err := appcfg.ResolveLayout(appcfg.LayoutOptions{
		DataDir:       strings.TrimSpace(dataDir),
		ConfigPath:    strings.TrimSpace(configPath),
		ForcePortable: portableMode,
		DevMode:       isDev,
		UseRealData:   useRealData,
	}); err == nil {
		appcfg.SetActiveLayout(layout)
		cfgRes, _ := appcfg.Load(layout.ConfigFile)
		if targetAddr == "" {
			targetAddr = cfgRes.Config.EffectiveMCPServerAddr()
		}
		authToken = strings.TrimSpace(cfgRes.Config.MCPServerAuthToken)
	}
	if targetAddr == "" {
		targetAddr = appcfg.DefaultMCPServerListenAddr
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return postLocalNotify(ctx, targetAddr, authToken, title, body, level)
}

func postLocalNotify(ctx context.Context, addr, authToken, title, body, level string) error {
	normAddr, err := mcpserver.ValidateLoopbackAddr(addr)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(map[string]string{
		"title": strings.TrimSpace(title),
		"body":  strings.TrimSpace(body),
		"level": strings.TrimSpace(level),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+normAddr+"/notify", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := strings.TrimSpace(authToken); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	client := &http.Client{
		Timeout: 2 * time.Second,
		Transport: &http.Transport{
			Proxy: nil, // 严格直连本机环回，防止系统代理劫持 127.0.0.1
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(respBody))
		if msg != "" {
			return fmt.Errorf("notify endpoint returned HTTP %d: %s", resp.StatusCode, msg)
		}
		return fmt.Errorf("notify endpoint returned HTTP %d", resp.StatusCode)
	}
	return nil
}
