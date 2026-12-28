// Run from the project root with go run ./cmd/resources before building Windows.
package main

import (
	"bytes"
	"image"
	"image/color"
	"log"
	"math"
	"os"

	"github.com/tc-hib/winres"
)

func main() {
	var images []image.Image
	for _, size := range []int{256, 128, 64, 48, 40, 32, 24, 20, 16} {
		images = append(images, terminalIcon(size))
	}
	icon, err := winres.NewIconFromImages(images)
	if err != nil {
		log.Fatal(err)
	}
	var rs winres.ResourceSet
	// The Windows frontend in Wails v2 loads its window icon from group 3.
	if err := rs.SetIcon(winres.ID(3), icon); err != nil {
		log.Fatal(err)
	}
	rs.SetManifest(winres.AppManifest{
		Description:         "Codex Gateway",
		ExecutionLevel:      winres.AsInvoker,
		DPIAwareness:        winres.DPIPerMonitorV2,
		Compatibility:       winres.Win10AndAbove,
		LongPathAware:       true,
		UseCommonControlsV6: true,
	})
	var out bytes.Buffer
	if err := rs.WriteObject(&out, winres.ArchAMD64); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("app_windows_amd64.syso", out.Bytes(), 0644); err != nil {
		log.Fatal(err)
	}
}

// Supersample each size independently so even the tray icon has smooth edges.
func terminalIcon(size int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	const n = 4
	scale := 24.0 / float64(size*n)
	for py := range size {
		for px := range size {
			blue, white := 0, 0
			for sy := range n {
				for sx := range n {
					x := (float64(px*n+sx) + .5) * scale
					y := (float64(py*n+sy) + .5) * scale
					if math.Hypot(max(0, math.Abs(x-12)-6), max(0, math.Abs(y-12)-6)) > 6 {
						continue
					}
					if stroke(x, y, 5, 7, 10, 12) || stroke(x, y, 10, 12, 5, 17) || stroke(x, y, 12, 17, 18, 17) {
						white++
					} else {
						blue++
					}
				}
			}
			channel := func(bg int) uint8 {
				return uint8((bg*blue + 255*white + n*n/2) / (n * n))
			}
			img.SetRGBA(px, py, color.RGBA{channel(0x39), channel(0x59), channel(0xdc), channel(255)})
		}
	}
	return img
}

// Clamping to the segment gives the 2.2-unit stroke round caps and joins.
func stroke(x, y, x1, y1, x2, y2 float64) bool {
	dx, dy := x2-x1, y2-y1
	t := min(1, max(0, ((x-x1)*dx+(y-y1)*dy)/(dx*dx+dy*dy)))
	return math.Hypot(x-x1-t*dx, y-y1-t*dy) <= 1.1
}
