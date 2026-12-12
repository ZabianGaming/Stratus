package main

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"
)

// Writes an enlarged preview of every state icon when PCS_ICON_PREVIEW is set.
func TestIconPreview(t *testing.T) {
	out := os.Getenv("PCS_ICON_PREVIEW")
	if out == "" {
		t.Skip("set PCS_ICON_PREVIEW=<file.png>")
	}
	states := []string{"connected", "syncing", "offline", "recovering", "attention"}
	const scale = 4
	img := image.NewRGBA(image.Rect(0, 0, len(states)*40*scale, 40*scale))
	for i := range img.Pix {
		img.Pix[i] = 0xF0
	}
	for k, st := range states {
		b := cloudIcon(st)
		off := int(binary.LittleEndian.Uint32(b[18:])) + 40
		for y := 0; y < 32; y++ {
			for x := 0; x < 32; x++ {
				i := off + ((31-y)*32+x)*4
				a := b[i+3]
				if a == 0 {
					continue
				}
				for dy := 0; dy < scale; dy++ {
					for dx := 0; dx < scale; dx++ {
						img.Set((k*40+4+x)*scale+dx, (4+y)*scale+dy, color.NRGBA{b[i+2], b[i+1], b[i], a})
					}
				}
			}
		}
	}
	f, _ := os.Create(out)
	defer f.Close()
	png.Encode(f, img)
}
