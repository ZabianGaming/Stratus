package main

import (
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"
)

// Writes an enlarged preview of every state icon (16 and 32 px, light and dark
// taskbar) when PCS_ICON_PREVIEW is set.
func TestIconPreview(t *testing.T) {
	out := os.Getenv("PCS_ICON_PREVIEW")
	if out == "" {
		t.Skip("set PCS_ICON_PREVIEW=<file.png>")
	}
	states := []string{"connected", "syncing", "offline", "recovering", "attention"}
	const scale, cell = 4, 60
	img := image.NewNRGBA(image.Rect(0, 0, len(states)*cell*scale, 2*cell*scale))
	draw.Draw(img, image.Rect(0, 0, img.Bounds().Dx(), cell*scale), image.NewUniform(color.NRGBA{0xf3, 0xf3, 0xf3, 0xff}), image.Point{}, draw.Src)
	draw.Draw(img, image.Rect(0, cell*scale, img.Bounds().Dx(), 2*cell*scale), image.NewUniform(color.NRGBA{0x20, 0x20, 0x20, 0xff}), image.Point{}, draw.Src)
	for k, st := range states {
		for _, n := range []int{16, 32} {
			f := frame(n, stateLook[st])
			for band := 0; band < 2; band++ {
				ox, oy := k*cell*scale+4*scale, band*cell*scale+4*scale
				if n == 16 {
					ox += 38 * scale
				}
				for y := 0; y < n; y++ {
					for x := 0; x < n; x++ {
						c := f.NRGBAAt(x, y)
						for dy := 0; dy < scale; dy++ {
							for dx := 0; dx < scale; dx++ {
								blend(img, ox+x*scale+dx, oy+y*scale+dy, c)
							}
						}
					}
				}
			}
		}
	}
	fh, _ := os.Create(out)
	defer fh.Close()
	png.Encode(fh, img)
}
