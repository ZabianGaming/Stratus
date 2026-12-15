// Package pairs runs independent folder pairs and the full mirror with
// upstream rclone (ADR-0004, ADR-0002): bisync for two-way, copy/sync for
// one-way modes. Every run that writes to the cloud holds the cross-device
// createfolder lease (ADR-0008). Initial baselines (--resync) and deletion
// overrides happen only on an explicit owner command, never automatically.
package pairs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

type Mode string

const (
	TwoWay   Mode = "two-way"  // bisync
	Upload   Mode = "upload"   // copy local -> cloud, never deletes
	Download Mode = "download" // copy cloud -> local, never deletes
	Backup   Mode = "backup"   // copy local -> cloud, overwritten cloud files kept in a dated backup dir
	Mirror   Mode = "mirror"   // sync local -> cloud incl. deletes; needs ConfirmMirror
)

type Pair struct {
	Name          string        `json:"name"`
	Local         string        `json:"local"`
	Remote        string        `json:"remote"` // e.g. "pcs:Documents"; "pcs:" for the full mirror
	Mode          Mode          `json:"mode"`
	Interval      time.Duration `json:"interval,omitempty"`           // scheduled run period (default 5m)
	MaxDeletePct  int           `json:"max_delete_percent,omitempty"` // bisync safety abort (default 20)
	ConfirmMirror bool          `json:"confirm_mirror,omitempty"`
	SingleWriter  bool          `json:"single_writer,omitempty"` // owner asserts no other device writes this tree: lease optional
	Letter        string        `json:"letter,omitempty"`
}

// RootScope is a CFAPI root on this device and the remote subtrees it excludes.
type RootScope struct {
	Local    string
	Remote   string
	Excluded []string // root-relative paths with an "exclude" policy
}

// Canonical returns the final path of an existing folder (junctions, subst
// letters and case resolved) or, for a missing one, of its nearest existing
// ancestor plus the remaining components.
func Canonical(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("pairs: %q is not absolute", p)
	}
	p = filepath.Clean(p)
	var rest []string
	for {
		if _, err := os.Stat(p); err == nil {
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", fmt.Errorf("pairs: no existing ancestor for %q", p)
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
	u, _ := windows.UTF16PtrFromString(p)
	h, err := windows.CreateFile(u, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return "", err
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil {
		return "", err
	}
	final := windows.UTF16ToString(buf[:n])
	final = strings.TrimPrefix(final, `\?\UNC\`)
	final = strings.TrimPrefix(final, `\?\`)
	return filepath.Join(append([]string{final}, rest...)...), nil
}

func within(child, parent string) bool {
	c, p := strings.ToLower(filepath.Clean(child))+`\`, strings.ToLower(filepath.Clean(parent))+`\`
	return strings.HasPrefix(c, p)
}

func splitRemote(r string) (name, path string) {
	name, path, _ = strings.Cut(r, ":")
	return strings.ToLower(name), strings.Trim(strings.ToLower(strings.ReplaceAll(path, `\`, "/")), "/")
}

// remoteContains reports whether remote b is a, or inside a.
func remoteContains(a, b string) bool {
	an, ap := splitRemote(a)
	bn, bp := splitRemote(b)
	if an != bn {
		return false
	}
	return ap == "" || bp == ap || strings.HasPrefix(bp, ap+"/")
}

// remoteOverlapMsg explains a pCloud overlap and its fix: two syncs of the
// same files (one folder inside the other) are never allowed (ADR-0018).
func remoteOverlapMsg(remote string, other Pair) string {
	shown := func(r string) string {
		_, p, _ := strings.Cut(r, ":")
		return "/" + strings.Trim(strings.ReplaceAll(p, `\`, "/"), "/")
	}
	return fmt.Sprintf("the pCloud folder %s overlaps the sync %q (%s), so the same files would sync twice; stop %q on the Syncs page first (nothing is deleted)",
		shown(remote), other.Name, shown(other.Remote), other.Name)
}

// RemoteOverlaps reports whether two remote scopes are the same or nested.
func RemoteOverlaps(a, b string) bool { return remoteContains(a, b) || remoteContains(b, a) }

// Validate returns an error message per pair name for unsafe pairs.
func Validate(pairs []Pair, roots []RootScope) map[string]string {
	errs := map[string][]string{}
	add := func(n, m string) { errs[n] = append(errs[n], m) }
	canon := map[string]string{}
	seen := map[string]bool{}
	for _, p := range pairs {
		if seen[strings.ToLower(p.Name)] {
			add(p.Name, "another folder pair has the same name")
		}
		seen[strings.ToLower(p.Name)] = true
		switch p.Mode {
		case TwoWay, Upload, Download, Backup:
		case Mirror:
			if !p.ConfirmMirror {
				add(p.Name, "mirror mode deletes cloud files: set confirm_mirror")
			}
		default:
			add(p.Name, fmt.Sprintf("unknown mode %q", p.Mode))
		}
		if p.Name == "" || strings.ContainsAny(p.Name, `\/:*?"<>|`) {
			add(p.Name, "invalid name")
		}
		if !strings.Contains(p.Remote, ":") {
			add(p.Name, "remote must be <remote>:<path>")
		}
		c, err := Canonical(p.Local)
		if err != nil {
			add(p.Name, "local folder must be an absolute path: "+err.Error())
			continue
		}
		if filepath.Dir(c) == c {
			add(p.Name, "a drive root cannot be a pair folder")
		}
		canon[p.Name] = c
	}
	for i, a := range pairs {
		for j, b := range pairs {
			if i >= j {
				continue
			}
			ca, okA := canon[a.Name]
			cb, okB := canon[b.Name]
			if okA && okB && (within(ca, cb) || within(cb, ca)) {
				add(a.Name, fmt.Sprintf("local folder overlaps pair %q", b.Name))
				add(b.Name, fmt.Sprintf("local folder overlaps pair %q", a.Name))
			}
			if remoteContains(a.Remote, b.Remote) || remoteContains(b.Remote, a.Remote) {
				add(b.Name, remoteOverlapMsg(b.Remote, a))
				add(a.Name, remoteOverlapMsg(a.Remote, b))
			}
		}
	}
	for _, p := range pairs {
		for _, r := range roots {
			if c, ok := canon[p.Name]; ok {
				if rc, err := Canonical(r.Local); err == nil && (within(c, rc) || within(rc, c)) {
					add(p.Name, "local folder overlaps a hybrid sync root")
				}
			}
			if remoteContains(p.Remote, r.Remote) {
				add(p.Name, "remote contains a hybrid root's scope "+r.Remote)
			} else if remoteContains(r.Remote, p.Remote) {
				excluded := false
				for _, ex := range r.Excluded {
					if remoteContains(strings.TrimSuffix(r.Remote, "/")+"/"+strings.TrimLeft(filepath.ToSlash(ex), "/"), p.Remote) {
						excluded = true
					}
				}
				if !excluded {
					add(p.Name, "remote is owned by hybrid root "+r.Remote+"; exclude it there first")
				}
			}
		}
	}
	out := map[string]string{}
	for n, ms := range errs {
		out[n] = strings.Join(ms, "; ")
	}
	return out
}

// WritesLocal reports whether runs download into the local folder, so they
// need free space on this PC (the low-space guard, ADR-0016).
func (p Pair) WritesLocal() bool { return p.Mode == TwoWay || p.Mode == Download }
