package main

import (
	"bytes"
	"encoding/binary"
)

// stateColor is the cloud colour per health state (R, G, B).
var stateColor = map[string][3]byte{
	"connected":              {0x6b, 0x5c, 0xd6}, // accent purple
	"syncing":                {0x3a, 0x6f, 0xd8},
	"offline":                {0x8a, 0x8f, 0x99},
	"recovering":             {0xd0, 0x92, 0x2a},
	"degraded":               {0xd0, 0x92, 0x2a},
	"attention":              {0xd0, 0x45, 0x45},
	"authorization-required": {0xd0, 0x45, 0x45},
	"unconfigured":           {0x8a, 0x8f, 0x99},
	"agent-down":             {0x8a, 0x8f, 0x99},
}

func inCloud(x, y float64) bool {
	in := func(cx, cy, r float64) bool { return (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r }
	return in(10.5, 19, 6.5) || in(17, 13.5, 8) || in(23.5, 18.5, 6) || (x >= 10 && x <= 24 && y >= 18 && y <= 25.5)
}

// cloudIcon renders a 32x32 ICO with an antialiased cloud in the state colour.
// A white bar marks states that need attention.
func cloudIcon(state string) []byte {
	c, ok := stateColor[state]
	if !ok {
		c = stateColor["offline"]
	}
	const n = 32
	pix := make([]byte, n*n*4)
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			hits := 0
			for sy := 0; sy < 4; sy++ {
				for sx := 0; sx < 4; sx++ {
					if inCloud(float64(x)+(float64(sx)+0.5)/4, float64(y)+(float64(sy)+0.5)/4) {
						hits++
					}
				}
			}
			if hits == 0 {
				continue
			}
			r, g, b := c[0], c[1], c[2]
			if (state == "attention" || state == "authorization-required") && x >= 16 && x <= 17 && (y >= 12 && y <= 19 || y >= 21 && y <= 22) {
				r, g, b = 255, 255, 255
			}
			row := n - 1 - y // DIB rows are bottom-up
			i := (row*n + x) * 4
			pix[i], pix[i+1], pix[i+2], pix[i+3] = b, g, r, byte(hits*255/16)
		}
	}
	var buf bytes.Buffer
	w := func(v any) { binary.Write(&buf, binary.LittleEndian, v) }
	mask := make([]byte, n*4) // 1-bit AND mask, all zero (alpha is used)
	size := uint32(40 + len(pix) + len(mask))
	w(uint16(0))
	w(uint16(1))
	w(uint16(1)) // ICONDIR
	w(uint8(n))
	w(uint8(n))
	w(uint8(0))
	w(uint8(0))
	w(uint16(1))
	w(uint16(32))
	w(size)
	w(uint32(22))
	w(uint32(40))
	w(int32(n))
	w(int32(n * 2))
	w(uint16(1))
	w(uint16(32))
	w(uint32(0))
	w(uint32(len(pix)))
	w(int32(0))
	w(int32(0))
	w(uint32(0))
	w(uint32(0))
	buf.Write(pix)
	buf.Write(mask)
	return buf.Bytes()
}
