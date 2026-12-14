package rclone

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// ErrBadPath rejects remote paths that could escape or alias a folder.
var ErrBadPath = errors.New("rclone: invalid pCloud folder path")

// CleanPath normalises a pCloud folder path to "a/b" ("" is the account
// root). It accepts "/" or "\" separators and rejects ".", "..", empty
// segments in the middle and control characters, so a path from the UI can
// only ever name a real folder below the remote root.
func CleanPath(p string) (string, error) {
	p = strings.ReplaceAll(p, `\`, "/")
	p = strings.Trim(p, "/")
	if p == "" {
		return "", nil
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.TrimSpace(seg) != seg {
			return "", ErrBadPath
		}
		for _, r := range seg {
			if r < 0x20 || r == 0x7f {
				return "", ErrBadPath
			}
		}
	}
	return p, nil
}

// Join returns "remote:path" for a cleaned path.
func Join(remote, path string) string { return remote + ":" + path }

// hidden are the agent's own names; the folder picker never offers them.
func hidden(name string) bool { return name == ".pcs" || strings.HasPrefix(name, ".pcs-") }

// parseDirs reads `rclone lsjson --dirs-only` output into sorted folder names.
func parseDirs(out []byte) ([]string, error) {
	var items []struct {
		Name  string
		IsDir bool
	}
	if err := json.Unmarshal(out, &items); err != nil {
		return nil, fmt.Errorf("rclone: unreadable folder listing: %w", err)
	}
	names := []string{}
	for _, it := range items {
		if it.IsDir && !hidden(it.Name) {
			names = append(names, it.Name)
		}
	}
	sort.Slice(names, func(i, j int) bool { return strings.ToLower(names[i]) < strings.ToLower(names[j]) })
	return names, nil
}

// quick are the flags for one interactive, read-or-touch request: no retry
// storms (pCloud blocks bursts) and a bounded wait.
var quick = []string{"--retries", "1", "--low-level-retries", "2", "--contimeout", "15s", "--timeout", "30s"}

func (r Runner) run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := r.Command(ctx, append(args, quick...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s", lastLine(stderr.String(), err))
	}
	return stdout.Bytes(), nil
}

// lastLine keeps the final rclone error line, which names the failure
// without request details.
func lastLine(stderr string, err error) string {
	lines := strings.Split(strings.TrimSpace(stderr), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if l == "" {
		return err.Error()
	}
	if i := strings.Index(l, "ERROR : "); i >= 0 {
		l = l[i+len("ERROR : "):]
	}
	if len(l) > 240 {
		l = l[:240]
	}
	return l
}

// ListDirs returns the subfolders of remote:path (one level, read only).
func (r Runner) ListDirs(ctx context.Context, remote, path string) ([]string, error) {
	path, err := CleanPath(path)
	if err != nil {
		return nil, err
	}
	out, err := r.run(ctx, "lsjson", Join(remote, path), "--dirs-only", "--no-modtime", "--no-mimetype")
	if err != nil {
		return nil, err
	}
	return parseDirs(out)
}

// PlaceMarker creates the empty root sentinel file in remote:path, which must
// already exist as a folder. It writes nothing else and never overwrites a
// non-empty file of that name.
func (r Runner) PlaceMarker(ctx context.Context, remote, path, sentinel string) error {
	path, err := CleanPath(path)
	if err != nil {
		return err
	}
	if sentinel == "" || strings.ContainsAny(sentinel, `/\`) {
		return ErrBadPath
	}
	out, err := r.run(ctx, "lsjson", Join(remote, path), "--files-only", "--no-mimetype", "--include", "/"+sentinel)
	if err != nil {
		return err
	}
	var items []struct {
		Name string
		Size int64
	}
	if err := json.Unmarshal(out, &items); err != nil {
		return fmt.Errorf("rclone: unreadable listing: %w", err)
	}
	for _, it := range items {
		if it.Name == sentinel {
			if it.Size != 0 {
				return fmt.Errorf("rclone: %s exists and is not an empty marker; leaving it alone", sentinel)
			}
			return nil // already marked
		}
	}
	target := sentinel
	if path != "" {
		target = path + "/" + sentinel
	}
	_, err = r.run(ctx, "touch", Join(remote, target))
	return err
}

// ErrFolderExists: MakeDir never reuses an existing folder (or one that
// differs only in case), so "Create New Folder" can't silently pick a folder
// that already holds files.
var ErrFolderExists = errors.New("a folder with that name already exists here")

// MakeDir creates one new, empty folder name inside remote:parent (the
// picker's "Create New Folder") and returns its path. name is a single
// folder name; the agent's own names are refused.
func (r Runner) MakeDir(ctx context.Context, remote, parent, name string) (string, error) {
	parent, err := CleanPath(parent)
	if err != nil {
		return "", err
	}
	clean, err := CleanPath(name)
	if err != nil || clean == "" || clean != name || strings.ContainsAny(name, `/\:*?"<>|`) || hidden(name) {
		return "", ErrBadPath
	}
	existing, err := r.ListDirs(ctx, remote, parent)
	if err != nil {
		return "", err
	}
	for _, d := range existing {
		if strings.EqualFold(d, name) {
			return "", ErrFolderExists
		}
	}
	path := name
	if parent != "" {
		path = parent + "/" + name
	}
	if _, err := r.run(ctx, "mkdir", Join(remote, path)); err != nil {
		return "", err
	}
	return path, nil
}

// Usage is the pCloud account's storage (rclone about).
type Usage struct {
	Total uint64 `json:"total"`
	Used  uint64 `json:"used"`
	Free  uint64 `json:"free"`
}

// About reads the account's storage quota: one read-only request.
func (r Runner) About(ctx context.Context, remote string) (Usage, error) {
	out, err := r.run(ctx, "about", remote+":", "--json")
	if err != nil {
		return Usage{}, err
	}
	var u Usage
	if err := json.Unmarshal(out, &u); err != nil {
		return Usage{}, fmt.Errorf("rclone: unreadable account usage: %w", err)
	}
	return u, nil
}

// Size totals the files in remote:path (read only). It lists the whole
// folder, paced by the caller's --tpslimit, so it can take minutes on a large
// library: callers run it once per question and cache the answer.
func (r Runner) Size(ctx context.Context, remote, path string, tps int) (total uint64, files int64, err error) {
	path, err = CleanPath(path)
	if err != nil {
		return 0, 0, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	cmd := r.Command(ctx, "size", Join(remote, path), "--json", "--fast-list", "--tpslimit", fmt.Sprint(tps),
		"--retries", "2", "--low-level-retries", "3", "--contimeout", "15s", "--timeout", "60s",
		"--exclude", "/.pcs/**")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return 0, 0, fmt.Errorf("%s", lastLine(stderr.String(), err))
	}
	var s struct {
		Count int64  `json:"count"`
		Bytes uint64 `json:"bytes"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &s); err != nil {
		return 0, 0, fmt.Errorf("rclone: unreadable size: %w", err)
	}
	return s.Bytes, s.Count, nil
}
