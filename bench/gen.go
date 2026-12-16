// Generates deterministic JPEG test images for the blackandwhite
// benchmarks: smooth gradient backgrounds with dark text-like blobs.
// Usage: go run gen.go   (writes small.jpg, medium.jpg, large.jpg, huge.jpg)
package main

import (
	"image"
	"image/color"
	"image/jpeg"
	"math/rand"
	"os"
)

func gen(w, h int, quality int, path string) {
	rng := rand.New(rand.NewSource(42))
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := uint8((x*255/w + y*255/h) / 2)
			img.Set(x, y, color.RGBA{v, v, uint8(255 - v), 255})
		}
	}
	for i := 0; i < w*h/30000; i++ {
		x0, y0 := rng.Intn(w), rng.Intn(h)
		rw, rh := rng.Intn(w/8)+8, rng.Intn(h/40)+4
		for y := y0; y < min(y0+rh, h); y++ {
			for x := x0; x < min(x0+rw, w); x++ {
				img.Set(x, y, color.RGBA{20, 20, 30, 255})
			}
		}
	}
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	if err := jpeg.Encode(f, img, &jpeg.Options{Quality: quality}); err != nil {
		panic(err)
	}
	f.Close()
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func main() {
	gen(500, 375, 90, "small.jpg")    // ~0.2 MP
	gen(1600, 1200, 90, "medium.jpg") // ~2 MP
	gen(3264, 2448, 90, "large.jpg")  // ~8 MP
	gen(4000, 3000, 85, "huge.jpg")   // ~12 MP (memory test)
}
