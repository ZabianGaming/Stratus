//go:build windows

// Package ipc is the GUI/CLI ↔ agent channel (ADR-0009): a named pipe whose
// DACL grants only the current user and SYSTEM, which rejects remote clients
// (go-winio sets PIPE_REJECT_REMOTE_CLIENTS), and which additionally verifies
// that the connecting process runs as the same user. One JSON request and one
// JSON response per connection. No secrets ever cross this channel.
package ipc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	winio "github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"

	"pcloudsync/internal/winfs"
)

const maxMessage = 64 * 1024

type Handler func(params json.RawMessage) (any, error)

type request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type response struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  string          `json:"error,omitempty"`
}

// AgentPipeName is unique per user, so two users on one PC never collide.
func AgentPipeName() (string, error) {
	sid, err := winfs.CurrentUserSID()
	if err != nil {
		return "", err
	}
	return `\\.\pipe\pcs-agent-` + sid, nil
}

type Server struct {
	l        net.Listener
	sid      string
	handlers map[string]Handler
}

func Listen(name string, handlers map[string]Handler) (*Server, error) {
	sid, err := winfs.CurrentUserSID()
	if err != nil {
		return nil, err
	}
	l, err := winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")(A;;GA;;;SY)",
		InputBufferSize:    maxMessage, OutputBufferSize: maxMessage,
	})
	if err != nil {
		return nil, err
	}
	return &Server{l: l, sid: sid, handlers: handlers}, nil
}

func (s *Server) Close() error { return s.l.Close() }

// Serve handles connections until Close.
func (s *Server) Serve() error {
	for {
		c, err := s.l.Accept()
		if err != nil {
			return err
		}
		go s.handle(c)
	}
}

// checkClientPID rejects clients whose process token belongs to another user
// or cannot be inspected.
func checkClientPID(pid uint32, sid string) error {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("client process not inspectable: %w", err)
	}
	defer windows.CloseHandle(h)
	var tok windows.Token
	if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &tok); err != nil {
		return fmt.Errorf("client token not inspectable: %w", err)
	}
	defer tok.Close()
	u, err := tok.GetTokenUser()
	if err != nil {
		return err
	}
	if u.User.Sid.String() != sid {
		return errors.New("client runs as a different user")
	}
	return nil
}

func (s *Server) handle(c net.Conn) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(30 * time.Second))
	reply := func(r response) { json.NewEncoder(c).Encode(r) }

	if f, ok := c.(interface{ Fd() uintptr }); ok {
		var pid uint32
		if err := windows.GetNamedPipeClientProcessId(windows.Handle(f.Fd()), &pid); err != nil {
			return
		}
		if err := checkClientPID(pid, s.sid); err != nil {
			reply(response{Error: "rejected"})
			return
		}
	} else {
		return
	}

	line, err := bufio.NewReader(io.LimitReader(c, maxMessage+1)).ReadBytes('\n')
	if len(line) > maxMessage {
		reply(response{Error: "request too large"})
		return
	}
	if err != nil && len(line) == 0 {
		return
	}
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		reply(response{Error: "bad request"})
		return
	}
	h, ok := s.handlers[req.Method]
	if !ok {
		reply(response{Error: "unknown method " + req.Method})
		return
	}
	res, err := h(req.Params)
	if err != nil {
		reply(response{Error: err.Error()})
		return
	}
	b, err := json.Marshal(res)
	if err != nil {
		reply(response{Error: "encode: " + err.Error()})
		return
	}
	reply(response{Result: b})
}

// Call sends one request and decodes the result into out (if non-nil).
func Call(ctx context.Context, name, method string, params, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	c, err := winio.DialPipeContext(ctx, name)
	if err != nil {
		return err
	}
	defer c.Close()
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	req := request{Method: method}
	if params != nil {
		if req.Params, err = json.Marshal(params); err != nil {
			return err
		}
	}
	if err := json.NewEncoder(c).Encode(req); err != nil {
		return err
	}
	var resp response
	if err := json.NewDecoder(io.LimitReader(c, 4*maxMessage)).Decode(&resp); err != nil {
		return fmt.Errorf("ipc: no valid response: %w", err)
	}
	if resp.Error != "" {
		return errors.New(resp.Error)
	}
	if out != nil {
		return json.Unmarshal(resp.Result, out)
	}
	return nil
}
