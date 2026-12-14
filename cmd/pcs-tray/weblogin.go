package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sync"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/single"
)

// Website sign-in for the trash view (ADR-0017). pCloud's trash methods refuse
// the OAuth token Stratus syncs with, and a password sign-in can hit pCloud's
// email verification. This window shows pCloud's own website instead, so every
// sign-in option pCloud offers works (including Sign in with Apple at the
// verification step). After sign-in the website keeps its session in the
// "pcauth" cookie (set by its own script, so readable from the page); the
// window passes that value to the agent, which keeps it only if it belongs to
// the synced account.
//
// The window runs in its own process with its own, emptied WebView2 profile,
// and has exactly one binding (pcsWebAuth). It has none of the dashboard's.

const webLoginTitle = "Sign in to pCloud - Stratus"

// webLoginScript runs in every page of the window. Only on pcloud.com pages it
// watches for the session cookie the website sets after sign-in.
const webLoginScript = `(function () {
  var sent = "";
  setInterval(function () {
    if (!/(^|\.)pcloud\.com$/.test(location.hostname) || typeof window.pcsWebAuth !== "function") return;
    var m = document.cookie.match(/(?:^|;\s*)pcauth=([^;]+)/);
    if (m && m[1] !== sent) { sent = m[1]; window.pcsWebAuth(decodeURIComponent(m[1])); }
  }, 1000);
})();`

// webAuthShape is what a pCloud session token looks like; anything else is
// never sent to pCloud (invalid-token traffic can get the IP blocked).
var webAuthShape = regexp.MustCompile(`^[A-Za-z0-9]{20,64}$`)

const webLoginMaxTries = 3

func webLoginDir() string { return filepath.Join(filepath.Dir(agentpath.Home()), "webview-login") }

func startWebLogin() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return exec.Command(exe, "weblogin").Start()
}

func runWebLogin() int {
	release, err := single.Acquire("pcs-weblogin" + agentpath.Suffix())
	if err != nil {
		focusTitle(webLoginTitle)
		return 0
	}
	defer release()
	dir := webLoginDir()
	os.RemoveAll(dir) // always start signed out; also clears a copy a previous run could not delete
	os.MkdirAll(dir, 0o700)
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		AutoFocus: true,
		DataPath:  dir,
		WindowOptions: webview2.WindowOptions{
			Title: webLoginTitle, Width: 980, Height: 760, Center: true, IconId: iconResource,
		},
	})
	if w == nil {
		return 1
	}
	showNormal(uintptr(w.Window()))
	var mu sync.Mutex
	tries := 0
	w.Bind("pcsWebAuth", func(auth string) (bool, error) {
		mu.Lock()
		defer mu.Unlock()
		if !webAuthShape.MatchString(auth) || tries >= webLoginMaxTries {
			return false, nil
		}
		tries++
		p, _ := json.Marshal(map[string]string{"auth": auth})
		if _, err := agentCall("trash-weblogin", p); err != nil {
			return false, err
		}
		// Signed in: drop the website's copy of the session and close. The
		// session itself stays valid; Stratus now holds it, encrypted.
		w.Dispatch(func() {
			w.Eval(`document.cookie="pcauth=; Max-Age=0; path=/"; document.cookie="pcauth=; Max-Age=0; path=/; domain=.pcloud.com";`)
			go func() { time.Sleep(300 * time.Millisecond); w.Dispatch(w.Terminate) }()
		})
		return true, nil
	})
	w.Init(webLoginScript)
	w.Navigate("https://my.pcloud.com/")
	w.Run()
	w.Destroy()
	for i := 0; i < 10; i++ { // WebView2's helper processes may hold the profile briefly
		if os.RemoveAll(dir) == nil {
			break
		}
		time.Sleep(500 * time.Millisecond)
	}
	return 0
}

func focusTitle(title string) {
	user32 := windows.NewLazySystemDLL("user32.dll")
	t, _ := windows.UTF16PtrFromString(title)
	h, _, _ := user32.NewProc("FindWindowW").Call(0, uintptr(unsafe.Pointer(t)))
	if h != 0 {
		user32.NewProc("ShowWindow").Call(h, 9)
		user32.NewProc("SetForegroundWindow").Call(h)
	}
}
