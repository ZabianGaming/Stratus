// Command pcs-tray is the pCloud Sync tray icon and dashboard (Phase 4,
// ADR-0012). It holds no sync logic: everything goes through the agent's
// user-only named pipe, so quitting the tray or closing the dashboard never
// affects syncing.
//
//	pcs-tray              tray icon (started at sign-in)
//	pcs-tray window [tab] dashboard window (started by the tray; own process)
//	pcs-tray weblogin     pCloud website sign-in for the trash view (own process)
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "window" {
		tab := ""
		if len(os.Args) >= 3 {
			tab = os.Args[2]
		}
		os.Exit(runWindow(tab))
	}
	if len(os.Args) == 2 && os.Args[1] == "weblogin" {
		os.Exit(runWebLogin())
	}
	if len(os.Args) >= 2 {
		fmt.Fprintln(os.Stderr, "usage: pcs-tray [window [tab] | weblogin]")
		os.Exit(2)
	}
	os.Exit(runTray())
}
