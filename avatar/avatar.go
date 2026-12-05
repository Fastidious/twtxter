// Package avatar draws the avatar of a feed without one, and derives the
// number a feed's colors come from, so that twtxter and the programs built
// on it give a feed the same color and the same picture.
package avatar

import (
	"hash/fnv"
	"image"
	"image/color"
	"strings"

	"github.com/lucasb-eyer/go-colorful"
)

// Seed is the number a feed's color comes from: the 32-bit FNV-1a hash of
// its URL, lowercased and without a trailing slash.
func Seed(url string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(strings.ToLower(strings.TrimSuffix(url, "/"))))
	return h.Sum32()
}

// silhouette is an 8x8 "no photo" figure: a head and shoulders.
var silhouette = [8]string{
	"........",
	"...##...",
	"..####..",
	"..####..",
	"...##...",
	"........",
	".######.",
	"########",
}

// DefaultAvatar draws the avatar of a feed without one: a pixel-art
// silhouette on a gradient in the author's color, with a little per-feed
// texture so it reads like the (pixelated) photo avatars around it. The
// design is 8x8 pixels scaled up to 64x64 with hard edges, so half-block
// and Kitty renderings both look pixelated.
func DefaultAvatar(seed string, base color.Color) *image.RGBA {
	b, ok := colorful.MakeColor(base)
	if !ok {
		b = colorful.Color{R: 0.5, G: 0.5, B: 0.5}
	}
	l, c, h := b.OkLch()
	h32 := fnv.New32a()
	h32.Write([]byte(seed))
	bits := h32.Sum32()
	// Background: from a deeper tone of the author's hue to a neighbouring
	// hue; the figure is a light tint of the base.
	shift := float64(int(bits%41) - 20) // ±20° of hue variety
	from := colorful.OkLch(l*0.72, c, h).Clamped()
	to := colorful.OkLch(l*0.52, c*0.9, h+shift).Clamped()
	figure := colorful.OkLch(min(l*1.12+0.08, 0.96), c*0.45, h).Clamped()

	const cell, n = 8, 8
	img := image.NewRGBA(image.Rect(0, 0, n*cell, n*cell))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			col := from.BlendOkLab(to, float64(x+y)/float64(2*n-2))
			if silhouette[y][x] == '#' {
				col = figure
			}
			// Gentle texture, stable per feed.
			bits = bits*1664525 + 1013904223
			jitter := (float64(bits>>24)/255 - 0.5) * 0.06
			pl, pc, ph := col.OkLch()
			col = colorful.OkLch(pl+jitter, pc, ph).Clamped()
			r, g, bb := col.RGB255()
			px := color.RGBA{r, g, bb, 255}
			for dy := 0; dy < cell; dy++ {
				for dx := 0; dx < cell; dx++ {
					img.SetRGBA(x*cell+dx, y*cell+dy, px)
				}
			}
		}
	}
	return img
}
