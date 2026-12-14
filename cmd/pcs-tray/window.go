package main

import (
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/single"
)

//go:embed ui/index.html
var indexHTML string

//go:embed mark/header.png
var headerLogo []byte

// iconResource is the icon group embedded by scripts/winres.sh
// (packaging/winres/winres.json). Without it Windows shows a default icon.
const iconResource = 1

const windowTitle = "Stratus"

// runWindow shows the dashboard. One window per user; a second launch brings
// the existing one forward. Closing it ends this process and frees WebView2.
func runWindow(tab string) int {
	release, err := single.Acquire("pcs-window" + agentpath.Suffix())
	if err != nil {
		focusExisting()
		return 0
	}
	defer release()
	dataDir := filepath.Join(filepath.Dir(agentpath.Home()), "webview")
	os.MkdirAll(dataDir, 0o700)
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:     os.Getenv("PCS_UI_DEBUG") == "1",
		AutoFocus: true,
		DataPath:  dataDir,
		WindowOptions: webview2.WindowOptions{
			Title: windowTitle, Width: 1120, Height: 760, Center: true, IconId: iconResource,
		},
	})
	if w == nil {
		windows.MessageBox(0, windows.StringToUTF16Ptr("The dashboard needs the Microsoft Edge WebView2 Runtime, which is part of Windows 10 and 11 updates."),
			windows.StringToUTF16Ptr(windowTitle), windows.MB_ICONERROR)
		return 1
	}
	defer w.Destroy()
	w.SetSize(1120, 760, webview2.HintNone)
	// Show explicitly: a parent that started us with SW_HIDE (STARTF_USESHOWWINDOW)
	// would otherwise leave the window hidden, and restoring it later shows a blank page.
	showNormal(uintptr(w.Window()))
	w.Bind("pcsCall", func(method, params string) (string, error) {
		out, err := agentCall(method, json.RawMessage(params))
		return string(out), err
	})
	w.Bind("pcsOpen", func(p string) error { return openInExplorer(p) })
	w.Bind("pcsOpenWeb", func(url string) error { return openWeb(url) })
	w.Bind("pcsWebLogin", func() error { return startWebLogin() })
	w.Bind("pcsPickFolder", func(start string) (string, error) {
		return pickFolder(uintptr(w.Window()), "Choose the folder on this PC", start)
	})
	html := lockPage(strings.Replace(indexHTML, "STRATUS_LOGO", "data:image/png;base64,"+base64.StdEncoding.EncodeToString(headerLogo), 1))
	if tab != "" {
		w.Init("history.replaceState(null,'','#" + jsSafe(tab) + "')")
	}
	w.SetHtml(html)
	w.Run()
	return 0
}

func jsSafe(s string) string {
	out := []rune{}
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r == '-' {
			out = append(out, r)
		}
	}
	return string(out)
}

func showNormal(h uintptr) {
	if h == 0 {
		return
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	user32.NewProc("ShowWindow").Call(h, 1) // SW_SHOWNORMAL; the first call may be overridden by STARTUPINFO
	user32.NewProc("ShowWindow").Call(h, 1)
	user32.NewProc("SetForegroundWindow").Call(h)
}

func focusExisting() {
	user32 := windows.NewLazySystemDLL("user32.dll")
	find := user32.NewProc("FindWindowW")
	title, _ := windows.UTF16PtrFromString(windowTitle)
	h, _, _ := find.Call(0, uintptr(unsafe.Pointer(title)))
	if h != 0 {
		user32.NewProc("ShowWindow").Call(h, 9) // SW_RESTORE
		user32.NewProc("SetForegroundWindow").Call(h)
	}
}
