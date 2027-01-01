package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"

	"pcloudsync/internal/mount"
)

// Duplicate files (ADR-0027): the network drive finds them in its saved index and
// confirms them with pCloud's checksums, over the same route as search. Nothing
// here changes a file, and names are never recorded.

type dupFile struct {
	mount.DupFile
	Path string `json:"path"` // on the drive, as Windows shows it
}

type dupGroup struct {
	Size      int64     `json:"size"`
	Extra     int64     `json:"extra"`
	Files     []dupFile `json:"files"`
	MoreFiles int       `json:"more_files,omitempty"`
}

type duplicatesReply struct {
	State      string        `json:"state"` // as in searchReply
	Hashing    bool          `json:"hashing"`
	Scan       mount.DupScan `json:"scan"`
	Unchecked  int           `json:"unchecked"`
	Unknown    int           `json:"unknown"`
	Groups     []dupGroup    `json:"groups"`
	Total      int           `json:"total"`
	ExtraFiles int           `json:"extra_files"`
	ExtraSize  int64         `json:"extra_size"`
	Next       int           `json:"next"` // offset of the next page, 0 when this is the last
}

// dupGroupMax keeps one group of long paths from filling a whole answer.
const dupGroupMax = searchMaxReply / 2

type duplicatesFunc func(context.Context, mount.DupQuery) (mount.Duplicates, error)

func (n *netDrive) duplicates(ctx context.Context, cfg settings, raw json.RawMessage) (any, error) {
	var ask duplicatesFunc
	if w := n.rr.mountWorker(netDriveName); w != nil {
		ask = w.Duplicates
	}
	return driveDuplicates(ctx, raw, n.driveStatus(cfg), ask)
}

func driveDuplicates(ctx context.Context, raw json.RawMessage, st *mountStatus, ask duplicatesFunc) (any, error) {
	var q mount.DupQuery
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&q); err != nil || q.Offset < 0 || q.Scan != "" && q.Scan != "start" && q.Scan != "stop" {
		return nil, errors.New("duplicate files: bad request")
	}
	out := duplicatesReply{Groups: []dupGroup{}}
	if out.State = notAnswering(st, ask != nil); out.State != "" {
		return out, nil
	}
	res, err := ask(ctx, q)
	if errors.Is(err, mount.ErrNoSearch) {
		out.State = "none"
		return out, nil
	}
	if err != nil {
		return nil, errors.New("the network drive did not answer; try again")
	}
	out.State, out.Hashing, out.Scan, out.Unchecked, out.Unknown = res.State, res.Hashing, res.Scan, res.Unchecked, res.Unknown
	out.Total, out.ExtraFiles, out.ExtraSize = res.Total, res.ExtraFiles, res.ExtraSize
	size := 0
	for _, g := range res.Groups {
		d, n := dupGroup{Size: g.Size, Extra: g.Extra, MoreFiles: g.MoreFiles}, 0
		for i, f := range g.Files {
			it := dupFile{f, mount.DrivePath(st.Letter, f.Remote)}
			b, _ := json.Marshal(it)
			if n += len(b) + 1; n > dupGroupMax && i >= 2 {
				n -= len(b) + 1
				d.MoreFiles += len(g.Files) - i
				break
			}
			d.Files = append(d.Files, it)
		}
		if size += n + 100; size > searchMaxReply && len(out.Groups) > 0 {
			break
		}
		out.Groups = append(out.Groups, d)
	}
	if next := q.Offset + len(out.Groups); len(out.Groups) > 0 && next < res.Total {
		out.Next = next
	}
	return out, nil
}
