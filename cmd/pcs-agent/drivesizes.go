package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"

	"pcloudsync/internal/mount"
)

// Folder sizes (ADR-0026): the network drive adds them up from its saved index,
// over the same route as search. pCloud is never asked, and folder names are
// never recorded.

var folderID = regexp.MustCompile(`^(d[0-9]{1,20})?$`) // "" is the top

type sizeItem struct {
	mount.SizeRow
	Path string `json:"path"` // on the drive, as Windows shows it
}

type sizesReply struct {
	State     string     `json:"state"` // as in searchReply
	Gone      bool       `json:"gone,omitempty"`
	Total     sizeItem   `json:"total"`
	Items     []sizeItem `json:"items"`
	RestItems int        `json:"rest_items"`
	RestSize  int64      `json:"rest_size"`
}

type sizesFunc func(context.Context, string) (mount.Sizes, error)

func (n *netDrive) sizes(ctx context.Context, cfg settings, raw json.RawMessage) (any, error) {
	var ask sizesFunc
	if w := n.rr.mountWorker(netDriveName); w != nil {
		ask = w.Sizes
	}
	return driveSizes(ctx, raw, n.driveStatus(cfg), ask)
}

func driveSizes(ctx context.Context, raw json.RawMessage, st *mountStatus, ask sizesFunc) (any, error) {
	var q struct {
		Folder string `json:"folder"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil || !folderID.MatchString(q.Folder) {
		return nil, errors.New("folder sizes: bad request")
	}
	out := sizesReply{Items: []sizeItem{}}
	if out.State = notAnswering(st, ask != nil); out.State != "" {
		return out, nil
	}
	res, err := ask(ctx, q.Folder)
	if errors.Is(err, mount.ErrNoSearch) {
		out.State = "none"
		return out, nil
	}
	if err != nil {
		return nil, errors.New("the network drive did not answer; try again")
	}
	out.State, out.Gone, out.RestItems, out.RestSize = res.State, res.Gone, res.RestItems, res.RestSize
	out.Total = sizeItem{res.Total, mount.DrivePath(st.Letter, res.Remote)}
	in := res.Remote
	if in != "" {
		in += "/"
	}
	size, full := 0, false
	for _, r := range res.Items {
		it := sizeItem{r, mount.DrivePath(st.Letter, in+r.Name)}
		b, _ := json.Marshal(it)
		if size += len(b) + 1; full || size > searchMaxReply {
			full = true // the rest row keeps the sum right
			out.RestItems++
			out.RestSize += r.Size
			continue
		}
		out.Items = append(out.Items, it)
	}
	return out, nil
}
