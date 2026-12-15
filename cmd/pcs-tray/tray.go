package main

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"fyne.io/systray"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/single"
)

var stateLabel = map[string]string{
	"connected": "Up to date", "syncing": "Syncing", "offline": "Offline: files on this PC still work",
	"recovering": "Recovering", "paused": "Paused", "degraded": "Having trouble; retrying", "attention": "Needs your attention",
	"authorization-required": "Sign-in needed", "unconfigured": "Not set up yet", "agent-down": "Sync agent is not running",
}

func runTray() int {
	release, err := single.Acquire("pcs-tray" + agentpath.Suffix())
	if err != nil {
		return 0 // already running
	}
	defer release()
	agentpath.RecordRunning("tray")
	systray.Run(onReady, func() {})
	return 0
}

func openDashboard(tab string) {
	exe, _ := os.Executable()
	args := []string{"window"}
	if tab != "" {
		args = append(args, tab)
	}
	exec.Command(exe, args...).Start()
}

func onReady() {
	systray.SetIcon(cloudIcon("agent-down"))
	systray.SetTooltip("Stratus")
	mState := systray.AddMenuItem("Checking…", "")
	mState.Disable()
	mReason := systray.AddMenuItem("", "")
	mReason.Disable()
	mReason.Hide()
	systray.AddSeparator()
	mOpen := systray.AddMenuItem("Open dashboard", "Status, folders, conflicts and settings")
	mReview := systray.AddMenuItem("Review what needs attention", "")
	mReview.Hide()
	mStart := systray.AddMenuItem("Start sync agent", "Starts the background agent now")
	mStart.Hide()
	mUpdate := systray.AddMenuItem("", "Opens the dashboard, where you can install it")
	mUpdate.Hide()
	const maxDrives = 6
	type driveItem struct {
		item *systray.MenuItem
		path string
	}
	drives := make([]driveItem, maxDrives)
	for i := range drives {
		drives[i].item = systray.AddMenuItem("", "")
		drives[i].item.Hide()
		go func(d *driveItem) {
			for range d.item.ClickedCh {
				if d.path != "" {
					openInExplorer(d.path)
				}
			}
		}(&drives[i])
	}
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("Quit Stratus", "Stops syncing and closes Stratus until you open it again or next sign in")

	update := func() {
		st, err := fetchStatus()
		state, reason := "agent-down", ""
		if err == nil {
			state = st.Summary.State
			if len(st.Summary.Reasons) > 0 {
				reason = st.Summary.Reasons[0]
			}
		}
		systray.SetIcon(cloudIcon(state))
		label := stateLabel[state]
		if label == "" {
			label = state
		}
		systray.SetTooltip(truncate("Stratus: "+label, 120))
		mState.SetTitle(label)
		if reason != "" {
			mReason.SetTitle(truncate(reason, 80))
			mReason.Show()
		} else {
			mReason.Hide()
		}
		if state == "attention" || state == "authorization-required" || state == "unconfigured" {
			mReview.Show()
		} else {
			mReview.Hide()
		}
		if state == "agent-down" {
			mStart.Show()
		} else {
			mStart.Hide()
		}
		if st != nil && st.Update.Available != nil {
			mUpdate.SetTitle("Update available: Stratus " + st.Update.Available.Version)
			mUpdate.Show()
		} else {
			mUpdate.Hide()
		}
		i := 0
		if st != nil {
			add := func(letter, name, local string) {
				if i >= maxDrives {
					return
				}
				path := local
				title := "Open " + name
				if letter != "" {
					path = strings.ToUpper(letter) + `:\`
					title = fmt.Sprintf("Open %s: (%s)", strings.ToUpper(letter), name)
				}
				if path == "" {
					return
				}
				drives[i].path = path
				drives[i].item.SetTitle(title)
				drives[i].item.Show()
				i++
			}
			for _, r := range st.Roots {
				add(r.Letter, r.Name, r.Local)
			}
			for _, p := range st.Pairs {
				add(p.Letter, p.Name, p.Local)
			}
			for _, m := range st.Mounts {
				add(m.Letter, m.Name, "")
			}
		}
		for ; i < maxDrives; i++ {
			drives[i].path = ""
			drives[i].item.Hide()
		}
	}
	update()
	started := time.Now()
	checkUpdated := func() {
		if time.Since(started) > justUpdatedFor {
			return
		}
		if _, ok := justUpdated(agentpath.Home(), started, time.Now()); ok {
			openDashboard(updatedTab)
		}
	}
	checkUpdated()
	go func() {
		t := time.NewTicker(5 * time.Second)
		for {
			select {
			case <-t.C:
				update()
				checkUpdated()
			case <-mOpen.ClickedCh:
				openDashboard("")
			case <-mReview.ClickedCh:
				openDashboard("overview")
			case <-mUpdate.ClickedCh:
				openDashboard("support")
			case <-mStart.ClickedCh:
				startAgent()
				time.Sleep(2 * time.Second)
				update()
			case <-mQuit.ClickedCh:
				quitAgent() // agent already stopped: nothing to do
				systray.Quit()
				return
			}
		}
	}()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
