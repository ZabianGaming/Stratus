// Command pcs-agent is the pCloud Sync per-user agent.
//
//	pcs-agent run                 keeper: supervises the agent core (Task Scheduler entry point)
//	pcs-agent core                agent core (started by the keeper)
//	pcs-agent status              print agent status as JSON (via the named pipe)
//	pcs-agent credhelper          print the rclone config password (rclone --password-command only)
//	pcs-agent creds init|import <file>|verify|logout --yes
//	pcs-agent task install|uninstall
//	pcs-agent approve-deletes <root> <local> <remote>   apply deletions held for review
//	pcs-agent policy-report <root>                      desired vs actual per folder policy
//	pcs-agent pair <name> preview|init|approve|run       folder pair / full mirror operations
package main

import (
	"fmt"
	"os"

	"pcloudsync/internal/lowprio"
)

var version = "0.1.0-dev"

func usage() int {
	fmt.Fprintln(os.Stderr, "usage: pcs-agent run|core|status|credhelper|creds|task|version")
	return 2
}

func main() {
	if len(os.Args) < 2 {
		os.Exit(usage())
	}
	var code int
	switch os.Args[1] {
	case "run":
		lowprio.Self() // background work yields to games and other foreground programs
		code = keeper()
	case "core":
		lowprio.Self()
		code = core()
	case "status":
		code = statusCmd()
	case "credhelper":
		code = credhelper()
	case "creds":
		code = credsCmd(os.Args[2:])
	case "task":
		code = taskCmd(os.Args[2:])
	case "approve-deletes":
		code = approveCmd(os.Args[2:])
	case "pair":
		code = pairCmd(os.Args[2:])
	case "call": // generic IPC call with JSON params (diagnostics and tests)
		code = rawCall(os.Args[2:])
	case "policy-report":
		if len(os.Args) != 3 {
			code = usage()
		} else {
			code = callAgent("policy-report", map[string]string{"root": os.Args[2]})
		}
	case "version":
		fmt.Println(version)
	default:
		code = usage()
	}
	os.Exit(code)
}
