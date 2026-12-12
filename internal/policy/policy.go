//go:build windows

// Package policy maps per-folder storage policies of a hybrid root onto Cloud
// Files pin states and reports desired versus actual state (P2-3, ADR-0007):
//
//	keep        pinned ("Always keep on this device"); fully downloaded
//	on-demand   default; files download when opened
//	online-only unpinned; clean files are freed (dirty/open files never are)
//	exclude     not synced at all (engine --exclude filter)
//
// Pin changes go through attrib.exe, the same CfSetPinState path as Explorer.
// Policies never delete remote data. Before pinning, the space needed to
// download the folder (plus a 5% and 256 MiB reserve) must be free.
package policy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

type Policy string

const (
	Keep       Policy = "keep"
	OnDemand   Policy = "on-demand"
	OnlineOnly Policy = "online-only"
	Exclude    Policy = "exclude"
)

type Rule struct {
	Path   string `json:"path"` // relative to the root, '/' or '\' separators
	Policy Policy `json:"policy"`
}

var ErrInsufficientSpace = errors.New("policy: not enough free space to keep this folder on the device")

const (
	attrPinned   = 0x00080000
	attrUnpinned = 0x00100000
	attrRecall   = 0x00400000
	attrOffline  = 0x00001000
)

func norm(p string) string {
	return strings.Trim(filepath.ToSlash(filepath.Clean(filepath.FromSlash(p))), "/")
}

// Validate requires unique, relative, non-escaping paths and known policies.
func Validate(rules []Rule) error {
	seen := map[string]bool{}
	for _, r := range rules {
		p := norm(r.Path)
		switch {
		case r.Path == "" || p == "." || p == "":
			return errors.New("policy: empty path (the root itself is the root's mode)")
		case filepath.IsAbs(r.Path) || filepath.VolumeName(r.Path) != "":
			return fmt.Errorf("policy: %q must be relative to the root", r.Path)
		case p == ".." || strings.HasPrefix(p, "../"):
			return fmt.Errorf("policy: %q escapes the root", r.Path)
		}
		switch r.Policy {
		case Keep, OnDemand, OnlineOnly, Exclude:
		default:
			return fmt.Errorf("policy: unknown policy %q", r.Policy)
		}
		k := strings.ToLower(p)
		if seen[k] {
			return fmt.Errorf("policy: %q listed twice", r.Path)
		}
		seen[k] = true
	}
	return nil
}

// ExcludeArgs returns engine filter flags for excluded folders.
func ExcludeArgs(rules []Rule) []string {
	var out []string
	for _, r := range rules {
		if r.Policy == Exclude {
			out = append(out, "--exclude", "/"+norm(r.Path)+"/**")
		}
	}
	return out
}

type Item struct {
	Path            string `json:"path"`
	Policy          Policy `json:"policy"`
	Missing         bool   `json:"missing,omitempty"`
	Pinned          bool   `json:"pinned"`
	Files           int    `json:"files"`
	Hydrated        int    `json:"hydrated"`
	Dehydrated      int    `json:"dehydrated"`
	HydratedBytes   int64  `json:"hydrated_bytes"`
	DehydratedBytes int64  `json:"dehydrated_bytes"`
	Satisfied       bool   `json:"satisfied"`
}

func attrs(fi os.FileInfo) uint32 {
	if d, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok {
		return d.FileAttributes
	}
	return 0
}

// Report walks each rule's folder (excluding more specific rules' folders)
// without hydrating anything: attributes come from directory enumeration.
func Report(root string, rules []Rule) ([]Item, error) {
	if err := Validate(rules); err != nil {
		return nil, err
	}
	inner := map[string]bool{}
	for _, r := range rules {
		inner[strings.ToLower(norm(r.Path))] = true
	}
	out := make([]Item, len(rules))
	for i, r := range rules {
		it := Item{Path: norm(r.Path), Policy: r.Policy}
		dir := filepath.Join(root, filepath.FromSlash(it.Path))
		fi, err := os.Stat(dir)
		if err != nil || !fi.IsDir() {
			it.Missing = true
			out[i] = it
			continue
		}
		it.Pinned = attrs(fi)&attrPinned != 0
		self := strings.ToLower(it.Path)
		err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			if d.IsDir() {
				if k := strings.ToLower(filepath.ToSlash(rel)); k != self && inner[k] {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			it.Files++
			if attrs(info)&(attrRecall|attrOffline) != 0 {
				it.Dehydrated++
				it.DehydratedBytes += info.Size()
			} else {
				it.Hydrated++
				it.HydratedBytes += info.Size()
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
		switch r.Policy {
		case Keep:
			it.Satisfied = it.Dehydrated == 0
		case OnlineOnly:
			it.Satisfied = it.Hydrated == 0
		default:
			it.Satisfied = true
		}
		out[i] = it
	}
	return out, nil
}

func attrib(ctx context.Context, args ...string) error {
	cmd := exec.CommandContext(ctx, filepath.Join(os.Getenv("SystemRoot"), "System32", "attrib.exe"), args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("attrib %v: %v: %s", args, err, out)
	}
	return nil
}

// FreeBytes returns the bytes available to the caller on root's volume.
func FreeBytes(root string) uint64 {
	p, _ := windows.UTF16PtrFromString(root)
	var avail, total, free uint64
	if windows.GetDiskFreeSpaceEx(p, &avail, &total, &free) != nil {
		return 0
	}
	return avail
}

// Apply sets pin states, parents before children, so the most specific rule
// wins. Keep rules are checked against free space first and refused whole.
func Apply(ctx context.Context, root string, rules []Rule, freeBytes func() uint64) error {
	if err := Validate(rules); err != nil {
		return err
	}
	sorted := append([]Rule(nil), rules...)
	sort.SliceStable(sorted, func(i, j int) bool {
		return strings.Count(norm(sorted[i].Path), "/") < strings.Count(norm(sorted[j].Path), "/")
	})
	rep, err := Report(root, sorted)
	if err != nil {
		return err
	}
	var need int64
	for _, it := range rep {
		if it.Policy == Keep {
			need += it.DehydratedBytes
		}
	}
	if need > 0 && uint64(need+need/20+256<<20) > freeBytes() {
		return fmt.Errorf("%w: need %d MiB", ErrInsufficientSpace, (need+need/20)>>20)
	}
	for i, r := range sorted {
		if rep[i].Missing || r.Policy == Exclude {
			continue
		}
		dir := filepath.Join(root, filepath.FromSlash(norm(r.Path)))
		var flags []string
		switch r.Policy {
		case Keep:
			flags = []string{"-U", "+P"}
		case OnlineOnly:
			flags = []string{"-P", "+U"}
		case OnDemand:
			flags = []string{"-P", "-U"}
		}
		if err := attrib(ctx, append(flags, dir)...); err != nil {
			return err
		}
		if err := attrib(ctx, append(flags, filepath.Join(dir, "*"), "/S", "/D")...); err != nil {
			return err
		}
	}
	return nil
}
