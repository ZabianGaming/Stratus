package main

import (
	"fmt"
	"os"
	"path/filepath"

	"pcloudsync/internal/task"
	"pcloudsync/internal/winfs"
)

func taskCmd(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: pcs-agent task install|uninstall")
		return 2
	}
	var err error
	switch args[0] {
	case "install":
		var exe, sid string
		if exe, err = os.Executable(); err == nil {
			if sid, err = winfs.CurrentUserSID(); err == nil {
				err = task.Install(task.Name, exe, sid)
				tray := filepath.Join(filepath.Dir(exe), "pcs-tray.exe")
				if _, serr := os.Stat(tray); err == nil && serr == nil {
					err = task.InstallArgs(task.TrayName, tray, "", sid)
				}
			}
		}
	case "uninstall":
		err = task.Uninstall(task.Name)
		task.Uninstall(task.TrayName) // may not exist
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 1
	}
	return 0
}
