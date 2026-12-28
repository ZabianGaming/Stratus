package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"pcloudsync/internal/mount"
)

// Account-wide search (ADR-0025): the network drive answers from its saved
// index. pCloud is never asked, and the search text is never recorded.

const (
	searchMinChars = 2
	searchMaxChars = 200
	// searchMaxReply keeps the answer under what the agent's pipe carries (256 KB).
	searchMaxReply = 200 << 10
)

type searchItem struct {
	mount.SearchHit
	Path string `json:"path"` // on the drive, as Windows shows it
}

type searchReply struct {
	// State is the index's (ready, building, none), or off, starting or
	// unavailable when the drive is not there to answer.
	State  string       `json:"state"`
	Items  []searchItem `json:"items"`
	Total  int          `json:"total"`
	More   bool         `json:"more"`
	Listed time.Time    `json:"listed"`
}

type searchFunc func(context.Context, mount.SearchQuery) (mount.SearchResult, error)

// driveStatus is the network drive's state, nil when it is off.
func (n *netDrive) driveStatus(cfg settings) *mountStatus {
	for _, s := range n.rr.mountStatus(cfg) {
		if s.Name == netDriveName {
			return &s
		}
	}
	return nil
}

// notAnswering says why the drive cannot be asked, or "" when it can.
func notAnswering(st *mountStatus, worker bool) string {
	switch {
	case st == nil:
		return "off"
	case st.State == "starting" || st.State == "waiting" || st.State == "backoff":
		return "starting"
	case st.State != "running" || !worker:
		return "unavailable"
	}
	return ""
}

func (n *netDrive) search(ctx context.Context, cfg settings, raw json.RawMessage) (any, error) {
	var find searchFunc
	if w := n.rr.mountWorker(netDriveName); w != nil {
		find = w.Search
	}
	return searchDrive(ctx, raw, n.driveStatus(cfg), find)
}

func searchDrive(ctx context.Context, raw json.RawMessage, st *mountStatus, find searchFunc) (any, error) {
	var q mount.SearchQuery
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil {
		return nil, errors.New("search: bad request")
	}
	q.Text = strings.TrimSpace(q.Text)
	if n := utf8.RuneCountInString(q.Text); n < searchMinChars || n > searchMaxChars {
		return nil, fmt.Errorf("type %d to %d characters to search", searchMinChars, searchMaxChars)
	}
	out := searchReply{Items: []searchItem{}}
	if out.State = notAnswering(st, find != nil); out.State != "" {
		return out, nil
	}
	res, err := find(ctx, q)
	if errors.Is(err, mount.ErrNoSearch) {
		out.State = "none"
		return out, nil
	}
	if err != nil {
		return nil, errors.New("the network drive did not answer the search; try again")
	}
	out.State, out.Total, out.More, out.Listed = res.State, res.Total, res.More, res.Listed
	size := 0
	for _, h := range res.Items {
		it := searchItem{h, mount.DrivePath(st.Letter, h.Remote)}
		b, _ := json.Marshal(it)
		if size += len(b) + 1; size > searchMaxReply {
			out.More = true
			break
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}
