package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"pcloudsync/internal/agentpath"
	"pcloudsync/internal/install"
	"pcloudsync/internal/jobobj"
	"pcloudsync/internal/single"
	"pcloudsync/internal/supervisor"
)

// keeper is the Task Scheduler entry point. It holds a kill-on-close job, so
// if the keeper dies the core and every worker die with it, and Task
// Scheduler restarts the keeper (1-minute minimum). If the core dies, the
// keeper restarts it within ~1 s. The keeper does nothing else, so it has
// little reason to crash.
func keeper() int {
	release, err := single.Acquire("pcs-keeper" + suffix())
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 3
	}
	defer release()
	// Before anything opens a file in the data folder (ADR-0024).
	older := install.Layout{Root: install.DefaultRoot()}.HasOlderThan(agentpath.MovedIn)
	moved, moveErr := agentpath.MoveData(older)
	agentpath.RecordRunning("keeper")
	if _, err := jobobj.JoinNew(); err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent: job object:", err)
		return 1
	}
	log := openLog("keeper.log")
	log.Record("keeper-start", "", version)
	if moved {
		log.Record("data-folder-moved", "", home())
	}
	if moveErr != nil {
		log.Record("data-folder-move-failed", "", moveErr.Error())
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	exe, err := os.Executable()
	if err != nil {
		return 1
	}
	sup := supervisor.New(supervisor.DefaultPolicy(), log)
	sup.Run(ctx, supervisor.Spec{Name: "core", CleanRestartCodes: []int{exitRestart}, StopCodes: []int{exitQuit}, Command: func(ctx context.Context) *exec.Cmd {
		c := exec.CommandContext(ctx, exe, "core")
		c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
		return c
	}})
	log.Record("keeper-stop", "", "")
	return 0
}
