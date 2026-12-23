package main

import (
	"errors"
	"fmt"
	"os"

	"pcloudsync/internal/creds"
	"pcloudsync/internal/rcloneconf"
)

// credhelper is rclone's --password-command. It prints the config password on
// stdout and nothing else. It refuses RCLONE_PASSWORD_CHANGE: only the agent
// may re-key the config.
func credhelper() int {
	if os.Getenv("RCLONE_PASSWORD_CHANGE") == "1" {
		fmt.Fprintln(os.Stderr, "pcs-agent: password changes are not allowed through rclone")
		return 1
	}
	s, err := credStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 1
	}
	pw, err := s.Password()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 1
	}
	fmt.Println(pw)
	return 0
}

func credsCmd(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "usage: pcs-agent creds init|import <file>|verify|logout --yes")
		return 2
	}
	s, err := credStore()
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 1
	}
	switch args[0] {
	case "init":
		err = s.Init()
		if errors.Is(err, creds.ErrAlreadyInitialized) {
			fmt.Println("already initialized")
			return 0
		}
	case "import":
		if len(args) != 2 {
			return 2
		}
		err = s.Import(args[1])
		if err == nil {
			fmt.Println("imported; the source file was left in place")
		}
	case "verify":
		var plain []byte
		plain, err = s.Load()
		if errors.Is(err, creds.ErrRecoveredFromBackup) {
			fmt.Println("warning: config was corrupt and was restored from a backup")
			err = nil
		}
		if err == nil {
			var secs rcloneconf.Sections
			if secs, err = rcloneconf.Parse(plain); err == nil {
				for name, sec := range secs { // names and types only, never values
					fmt.Printf("%s: type=%s\n", name, sec["type"])
				}
			}
		}
	case "logout":
		if len(args) != 2 || args[1] != "--yes" {
			fmt.Fprintln(os.Stderr, "logout deletes the stored pCloud authorization; confirm with --yes")
			return 2
		}
		if err = s.Logout(); err == nil {
			forgetIndex() // the drive's index and photo details of the old account
		}
	default:
		return 2
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "pcs-agent:", err)
		return 1
	}
	return 0
}
