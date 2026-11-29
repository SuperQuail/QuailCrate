package winui

import (
	"image"
	"testing"
)

func TestFadeGhostFrameScalesPremultipliedPixels(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1, 1))
	img.Pix[0], img.Pix[1], img.Pix[2], img.Pix[3] = 200, 100, 50, 255
	fadeGhostFrame(img, 205)
	want := [4]uint8{160, 80, 40, 205}
	for i, v := range want {
		if img.Pix[i] != v {
			t.Fatalf("pixel = %v, want %v", img.Pix[:4], want)
		}
	}
	fadeGhostFrame(img, 255)
	if img.Pix[3] != 205 {
		t.Fatalf("opaque fade changed the frame: %v", img.Pix[:4])
	}
}
