package main

import (
	"encoding/binary"
	"testing"
)

func TestCloudIconIsValidICO(t *testing.T) {
	for state := range stateColor {
		b := cloudIcon(state)
		if binary.LittleEndian.Uint16(b[2:]) != 1 || binary.LittleEndian.Uint16(b[4:]) != 1 {
			t.Fatalf("%s: bad ICONDIR", state)
		}
		size := binary.LittleEndian.Uint32(b[14:])
		off := binary.LittleEndian.Uint32(b[18:])
		if int(off+size) != len(b) || b[6] != 32 || binary.LittleEndian.Uint16(b[12:]) != 32 {
			t.Fatalf("%s: inconsistent entry (len %d, off %d, size %d)", state, len(b), off, size)
		}
	}
	if string(cloudIcon("connected")) == string(cloudIcon("attention")) {
		t.Fatal("states are indistinguishable")
	}
}
