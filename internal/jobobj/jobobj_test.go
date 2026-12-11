package jobobj

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The test binary re-executes itself in helper roles selected by PCS_JOB_ROLE.
func TestMain(m *testing.M) {
	switch os.Getenv("PCS_JOB_ROLE") {
	case "parent":
		// Join a kill-on-close job, then start a long-lived grandchild that
		// inherits it, print its PID and wait to be killed.
		if _, err := JoinNew(); err != nil {
			fmt.Println("ERR", err)
			os.Exit(2)
		}
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "PCS_JOB_ROLE=sleeper")
		if err := c.Start(); err != nil {
			fmt.Println("ERR", err)
			os.Exit(2)
		}
		fmt.Println(c.Process.Pid)
		time.Sleep(time.Minute)
		os.Exit(0)
	case "sleeper":
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func alive(pid int) bool {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	ev, _ := windows.WaitForSingleObject(h, 0)
	return ev == uint32(windows.WAIT_TIMEOUT)
}

func TestKillingJobOwnerKillsDescendants(t *testing.T) {
	parent := exec.Command(os.Args[0])
	parent.Env = append(os.Environ(), "PCS_JOB_ROLE=parent")
	out, _ := parent.StdoutPipe()
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	pid, err := strconv.Atoi(line[:len(line)-1])
	if err != nil {
		parent.Process.Kill()
		t.Fatalf("helper said %q", line)
	}
	if !alive(pid) {
		t.Fatal("grandchild not running")
	}
	parent.Process.Kill() // simulate an agent crash
	parent.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for alive(pid) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if alive(pid) {
		p, _ := os.FindProcess(pid)
		p.Kill()
		t.Fatal("grandchild survived its job owner: orphan")
	}
}
