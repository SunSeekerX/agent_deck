# Terminal adapter provenance

Based on the MIT-licensed terminal plugin in `github.com/egoist/mygo v1.0.0-beta.6` (release tag is the source of truth). `LICENSE` preserves the upstream license.

The application continues to use the published MyGo framework and the official `terminal.LibraryPath()` resolver and native manifest. No dependency cache patches or local module replacements are required.

Local extensions expose ConPTY resize policy and direct viewport/semantic prompt navigation. Keep upstream rendering, input, image and clipboard protocol behavior covered by the accompanying upstream tests when updating this package.

Public extensions are in `viewport.go`: `SetResizePullBack`, `SetConPTYCompatibility`, `ScrollPosition`, `ScrollToBottom`, and `JumpPrompt`. The ConPTY compatibility path suppresses only a same-position absolute cursor move while the native parser is at ground and has a pending wrap, matching Windows cursor semantics; no synthetic output probes are generated. Semantic command navigation uses the pinned Ghostty C ABI's prompt callback and owned tracked references. All new native struct/enum layouts are verified at load.

Connections may implement `WriteControlReply([]byte) error` to receive terminal protocol responses separately from user input. Responses remain ordered through the existing input queue, bypassing user-input broadcast and read-only locks.

Double-click selection uses Ghostty's word gesture and the same cell ranges as link hover and activation. The shared `kit.PrintedURLAt` detector infers web targets for bare domains and local services. Selection always keeps the displayed text, including for OSC 8 labels. Cached hits expire on viewport changes. See `link_selection_test.go`.

The view's menu and clipboard permission labels use AgentDeck's locale bundles. Upstream tests use a local copy of MyGo's test wait helper and native Git Bash on Windows, avoiding the WSL launcher. Tests for the extensions are in `viewport_test.go`, `internal/vt/conpty_test.go`, and `internal/vt/prompts_test.go`; real ConPTY tests remain in the sibling `theme` package.
