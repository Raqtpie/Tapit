//go:build darwin && cgo

package codex

const (
	bundledCLI = bundle + "/Resources/codex-cli/CodexCLI.app/Contents/MacOS/codex"
	spotHelper = bundle + "/Resources/Spot.app/Contents/MacOS/ChatGPT Dot"
	uiHelper   = bundle + "/Frameworks/Codex Framework.framework/Versions/*/Helpers/Codex (Aperitif).app/Contents/MacOS/Codex (Aperitif)"
)
