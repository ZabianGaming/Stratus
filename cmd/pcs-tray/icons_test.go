package main

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

func TestCloudIconIsValidICO(t *testing.T) {
	for state := range stateLook {
		b := cloudIcon(state)
		if binary.LittleEndian.Uint16(b[2:]) != 1 || int(binary.LittleEndian.Uint16(b[4:])) != len(markSizes) {
			t.Fatalf("%s: bad ICONDIR", state)
		}
		end := 6 + 16*len(markSizes)
		for i, n := range markSizes {
			e := b[6+16*i:]
			size, off := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
			if int(e[0]) != n || int(off) != end || int(off+size) > len(b) {
				t.Fatalf("%s: entry %d inconsistent", state, n)
			}
			img, err := png.Decode(bytes.NewReader(b[off : off+size]))
			if err != nil || img.Bounds().Dx() != n {
				t.Fatalf("%s: frame %d: %v", state, n, err)
			}
			end += int(size)
		}
		if end != len(b) {
			t.Fatalf("%s: trailing bytes", state)
		}
	}
}

func TestStatesAreDistinguishable(t *testing.T) {
	seen := map[string]string{}
	for _, st := range []string{"connected", "syncing", "offline", "recovering", "attention"} {
		k := string(cloudIcon(st))
		if prev, dup := seen[k]; dup {
			t.Fatalf("%s looks like %s", st, prev)
		}
		seen[k] = st
	}
}
