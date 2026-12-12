package ipc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"pcloudsync/internal/winfs"
)

func startServer(t *testing.T) string {
	t.Helper()
	name := fmt.Sprintf(`\\.\pipe\pcs-test-%d`, time.Now().UnixNano())
	srv, err := Listen(name, map[string]Handler{
		"status": func(json.RawMessage) (any, error) { return map[string]string{"auth": "connected"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	go srv.Serve()
	return name
}

func TestRequestResponse(t *testing.T) {
	name := startServer(t)
	var out map[string]string
	if err := Call(context.Background(), name, "status", nil, &out); err != nil {
		t.Fatal(err)
	}
	if out["auth"] != "connected" {
		t.Fatalf("got %v", out)
	}
}

func TestUnknownMethodIsAnError(t *testing.T) {
	name := startServer(t)
	err := Call(context.Background(), name, "format-c", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "unknown method") {
		t.Fatalf("got %v", err)
	}
}

func TestPipeDACLAllowsOnlyUserAndSystem(t *testing.T) {
	name := startServer(t)
	// Reading the DACL opens the pipe; retry while the listener is between instances.
	var sd *windows.SECURITY_DESCRIPTOR
	var err error
	for i := 0; i < 40; i++ {
		if sd, err = windows.GetNamedSecurityInfo(name, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION); err != windows.ERROR_PIPE_BUSY {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	sid, _ := winfs.CurrentUserSID()
	if sids, err := winfs.AllowedSIDs(sd); err != nil || len(sids) != 2 || sids[0] != sid || sids[1] != "S-1-5-18" {
		t.Fatalf("pipe DACL too broad: %s (%v, %v)", sd.String(), sids, err)
	}
}

func TestClientFromAnotherUserIsRejected(t *testing.T) {
	sid, _ := winfs.CurrentUserSID()
	if err := checkClientPID(windows.GetCurrentProcessId(), sid); err != nil {
		t.Fatalf("own process rejected: %v", err)
	}
	// PID 4 is the System process: a different principal, not inspectable.
	if err := checkClientPID(4, sid); err == nil {
		t.Fatal("System process accepted as client")
	}
}

func TestOversizedRequestIsRejected(t *testing.T) {
	name := startServer(t)
	err := Call(context.Background(), name, "status", strings.Repeat("x", maxMessage+1), nil)
	if err == nil {
		t.Fatal("oversized request accepted")
	}
}

func TestPipeNameIsPerUser(t *testing.T) {
	sid, _ := winfs.CurrentUserSID()
	if n, _ := AgentPipeName(); n != `\\.\pipe\pcs-agent-`+sid {
		t.Fatalf("pipe name %s", n)
	}
}
