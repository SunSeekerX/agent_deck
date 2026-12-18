package ui

import (
	"context"
	"image"
	"image/color"
	"time"

	"agent_deck/internal/modules/compare"
)

// LoadDemoData populates realistic, immediately interactive sample sessions covering all 12 Compare Studio modes.
func (m *Module) LoadDemoData() {
	st := m.ensureState()
	st.Tabs = nil
	st.NextTabSeq = 0
	st.ShowHome = false
	st.ExplorerMenu = compare.ShellExtensionStatus{Installed: true, ExePath: `C:\Users\demo\AppData\Local\Programs\agent_deck\agent_deck.exe`}

	now := time.Now()
	st.Store = compare.DefaultSessionStoreData()
	st.Store.Saved = []compare.SavedSession{
		{
			ID: "demo_s1", Name: "agent_deck v7 ↔ v8", Folder: "Projects", Kind: compare.SessionFolder,
			Left: `D:\code\release_v7`, Right: `D:\code\release_v8`,
			Filter:       compare.FilterConfig{NameFilter: `-.git\;-node_modules\;-*.tmp`},
			LastOpenedAt: now.Add(-15 * time.Minute), CreatedAt: now.Add(-48 * time.Hour),
		},
		{
			ID: "demo_s2", Name: "gateway_router.go Merge", Folder: "Projects", Kind: compare.SessionTextMerge,
			Left: `D:\code\branch_a\router.go`, Base: `D:\code\main\router.go`, Right: `D:\code\branch_b\router.go`,
			LastOpenedAt: now.Add(-2 * time.Hour), CreatedAt: now.Add(-24 * time.Hour),
		},
		{
			ID: "demo_s3", Name: "Prod Mirror Sync", Folder: "Deploy", Kind: compare.SessionFolderSync,
			Left: `D:\build\dist`, Right: `sftp://prod_web/var/www/app`,
			Sync:         compare.DefaultSyncConfig(compare.SyncMirrorRight),
			LastOpenedAt: now.Add(-5 * time.Hour), CreatedAt: now.Add(-72 * time.Hour),
		},
		{
			ID: "demo_s4", Name: "Pricing Sheet CSV", Folder: "Data", Kind: compare.SessionTable,
			Left: `D:\data\pricing_q3.csv`, Right: `D:\data\pricing_q4.csv`,
			LastOpenedAt: now.Add(-8 * time.Hour), CreatedAt: now.Add(-96 * time.Hour),
		},
	}
	st.Store.Recent = append([]compare.SavedSession(nil), st.Store.Saved...)

	// 1. Pre-open a rich Folder Compare tab (using in-memory VFS).
	lv := compare.NewMemoryVFS(`D:\projects\service_v1`)
	rv := compare.NewMemoryVFS(`D:\projects\service_v2`)
	tOld := now.Add(-48 * time.Hour)
	tNew := now.Add(-2 * time.Hour)
	lv.PutFile("cmd/server/main.go", []byte("package main\nfunc main() { serve(8080) }\n"), tOld)
	rv.PutFile("cmd/server/main.go", []byte("package main\nfunc main() { serve(9090) }\n"), tNew)
	lv.PutFile("internal/auth/token.go", []byte("package auth\nconst TTL = 3600\n"), tOld)
	rv.PutFile("internal/auth/token.go", []byte("package auth\nconst TTL = 3600\n"), tOld)
	lv.PutFile("internal/legacy/old_codec.go", []byte("package legacy\n"), tOld)
	rv.PutFile("internal/cache/s3fifo.go", []byte("package cache\n// zero-lock cache\n"), tNew)
	lv.PutFile("config/app.toml", []byte("port = 8080\nmode = \"dev\"\n"), tNew)
	rv.PutFile("config/app.toml", []byte("port = 8080\nmode = \"prod\"\n"), tOld)

	fTab := m.openNewTab(compare.SessionFolder, `D:\projects\service_v1`, `D:\projects\service_v2`, "", "")
	fTab.Title = "service_v1 ↔ service_v2"
	fRes, _ := compare.CompareFolders(context.Background(), lv, rv, compare.DefaultFolderCriteria(), compare.FilterConfig{})
	fTab.FolderResult = fRes

	// 2. Pre-open a rich 2-Way Text Compare tab with inline diffs + unimportant comment diff.
	tTab := m.openNewTab(compare.SessionText, `D:\projects\service_v1\router.go`, `D:\projects\service_v2\router.go`, "", "")
	tTab.Title = "router.go"
	tTab.LeftText = "package gateway\n\n// Legacy router v1\nfunc Dispatch(req *Request) (*Response, error) {\n\ttimeout := 15 * time.Second\n\tif req.Model == \"\" {\n\t\treturn nil, ErrMissingModel\n\t}\n\treturn forwardHTTP(req, timeout)\n}\n"
	tTab.RightText = "package gateway\n\n// Optimized zero-copy router v2\nfunc Dispatch(req *Request) (*Response, error) {\n\ttimeout := 30 * time.Second\n\tif req.Model == \"\" {\n\t\treturn nil, ErrMissingModel\n\t}\n\tif req.FastPath {\n\t\treturn forwardFastPath(req, timeout)\n\t}\n\treturn forwardHTTP(req, timeout)\n}\n"
	tTab.TextRules.IgnoreComments = true
	tTab.LeftDetectedEnc = "utf-8"
	tTab.RightDetectedEnc = "utf-8"
	tTab.recomputeTextDiff()

	// 3. Pre-open a 3-Way Text Merge tab with an interactive conflict.
	mTab := m.openNewTab(compare.SessionTextMerge, "feature_a/config.toml", "feature_b/config.toml", "main/config.toml", "merged/config.toml")
	mTab.Title = "3-Way Merge · config.toml"
	mTab.BaseText = "[gateway]\nlisten = \"127.0.0.1:8787\"\ntimeout_sec = 30\nmax_retries = 2\n"
	mTab.LeftText = "[gateway]\nlisten = \"127.0.0.1:8787\"\ntimeout_sec = 45\nmax_retries = 2\nfast_path = true\n"
	mTab.RightText = "[gateway]\nlisten = \"127.0.0.1:8787\"\ntimeout_sec = 60\nmax_retries = 3\n"
	mTab.TextMerge = compare.MergeText3Way(mTab.LeftText, mTab.BaseText, mTab.RightText, mTab.TextRules)
	mTab.OutputText = mTab.TextMerge.BuildOutput()
	mTab.syncMergeOutputBuffer()

	// 4. Pre-open a Picture Compare tab with synthetic GPU test images so Tolerance/Heatmap/Blend/Swipe work instantly.
	pTab := m.openNewTab(compare.SessionPicture, "ui_v7.png", "ui_v8.png", "", "")
	pTab.Title = "Picture · ui_v7 vs ui_v8"
	imgL, imgR := buildDemoPictures()
	pTab.LeftImgRaw = imgL
	pTab.RightImgRaw = imgR
	pTab.LeftImgFmt = "png"
	pTab.RightImgFmt = "png"
	pTab.recomputePictureDiff()

	// Activate Text Compare tab by default for immediate visual impact.
	st.ActiveTabID = tTab.ID
	m.shellRev.Bump()
	m.contentRev.Bump()
}

func (m *Module) RefreshDemoLocalizedData() {
	m.shellRev.Bump()
	m.contentRev.Bump()
}

func buildDemoPictures() (*image.NRGBA, *image.NRGBA) {
	w, h := 160, 100
	l := image.NewNRGBA(image.Rect(0, 0, w, h))
	r := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			base := color.NRGBA{uint8(24 + x/2), uint8(34 + y), uint8(58 + (x+y)/3), 255}
			l.SetNRGBA(x, y, base)
			r.SetNRGBA(x, y, base)
		}
	}
	// Draw a glowing accent pill on both, shifted/colored slightly differently on right.
	for y := 30; y < 70; y++ {
		for x := 30; x < 130; x++ {
			l.SetNRGBA(x, y, color.NRGBA{14, 165, 233, 255})
			if x >= 42 && x < 136 && y >= 34 && y < 68 {
				r.SetNRGBA(x, y, color.NRGBA{56, 217, 250, 255})
			}
		}
	}
	return l, r
}
