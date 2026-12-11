package main

import (
	"fmt"
	"os"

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
			}
		}
	case "uninstall":
		err = task.Uninstall(task.Name)
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 1
	}
	return 0
}
