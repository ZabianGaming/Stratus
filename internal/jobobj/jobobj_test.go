package jobobj

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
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
	case "outer":
		// keeper-like: own job, then a core-like child that also joins a job.
		if _, err := JoinNew(); err != nil {
			fmt.Println("ERR", err)
			os.Exit(2)
		}
		c := exec.Command(os.Args[0])
		c.Env = append(os.Environ(), "PCS_JOB_ROLE=inner")
		c.Stdout = os.Stdout
		c.Start()
		time.Sleep(time.Minute)
		os.Exit(0)
	case "inner":
		if _, err := JoinNew(); err != nil {
			fmt.Println("ERR", err)
			os.Exit(2)
		}
		normal := exec.Command(os.Args[0])
		normal.Env = append(os.Environ(), "PCS_JOB_ROLE=sleeper")
		away := exec.Command(os.Args[0])
		away.Env = normal.Env
		away.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x01000000} // CREATE_BREAKAWAY_FROM_JOB (the updater's Setup)
		if err := normal.Start(); err != nil {
			fmt.Println("ERR", err)
			os.Exit(2)
		}
		if err := away.Start(); err != nil {
			fmt.Println("ERR", err)
			os.Exit(2)
		}
		fmt.Println(normal.Process.Pid, away.Process.Pid)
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

// The updater starts Setup with CREATE_BREAKAWAY_FROM_JOB from inside the
// core's job (nested in the keeper's). Setup must survive the agent stopping;
// every other child must not.
func TestBreakawayChildOutlivesNestedJobs(t *testing.T) {
	outer := exec.Command(os.Args[0])
	outer.Env = append(os.Environ(), "PCS_JOB_ROLE=outer")
	out, _ := outer.StdoutPipe()
	if err := outer.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	var normal, away int
	if _, err := fmt.Sscan(line, &normal, &away); err != nil {
		outer.Process.Kill()
		t.Fatalf("helper said %q", line)
	}
	defer func() {
		for _, pid := range []int{normal, away} {
			if p, err := os.FindProcess(pid); err == nil {
				p.Kill()
			}
		}
	}()
	outer.Process.Kill() // the installer stops the keeper
	outer.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for alive(normal) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if alive(normal) {
		t.Fatal("ordinary child survived: orphan")
	}
	if !alive(away) {
		t.Fatal("breakaway child (Setup) was killed with the agent")
	}
}
