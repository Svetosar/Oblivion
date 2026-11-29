// SPDX-License-Identifier: AGPL-3.0-or-later

package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeJPEG(t *testing.T, w, h, orient int) []byte {
	t.Helper()
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	// Paint the top-left quadrant red and the rest blue so EXIF rotation is verifiable.
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 && y < h/2 {
				im.SetRGBA(x, y, color.RGBA{220, 20, 20, 255})
			} else {
				im.SetRGBA(x, y, color.RGBA{20, 40, 220, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, im, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatal(err)
	}
	raw := b.Bytes()
	if orient < 2 || orient > 8 {
		return raw
	}
	out := append([]byte{0xFF, 0xD8}, exifSegment(orient)...)
	return append(out, raw[2:]...)
}

func makeAlphaPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	im := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if x < w/2 {
				im.SetNRGBA(x, y, color.NRGBA{30, 180, 90, 255})
			} else {
				im.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, im); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPixelLimit24MP(t *testing.T) {
	e := newEnv(t)
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 4, 4)))
	bomb := b.Bytes()
	// 5000 x 5000 = 25 MP > 24 MP
	binary.BigEndian.PutUint32(bomb[16:], 5000)
	binary.BigEndian.PutUint32(bomb[20:], 5000)
	w := e.upload("author:3", "25mp.png", bomb)
	want(t, w, 400)
	if !strings.Contains(w.Body.String(), "24 megapixels") {
		t.Fatalf("unexpected 25MP error: %s", w.Body.String())
	}
}

func TestVariantsJPEGAndPNGAndSmallImage(t *testing.T) {
	e := newEnv(t)

	// 2000x1200 JPEG -> 480.jpg, 960.jpg, 1600.jpg
	j := decodeItem(t, e.upload("author:3", "wide.jpg", makeJPEG(t, 2000, 1200, 0)))
	if j.Width != 2000 || j.Height != 1200 {
		t.Fatalf("jpeg dims = %dx%d", j.Width, j.Height)
	}
	jBase := strings.TrimSuffix(j.URL, ".jpg")
	for _, tc := range []struct{ w, h int }{
		{480, 288}, {960, 576}, {1600, 960},
	} {
		resp := e.req("", "GET", fmt.Sprintf("%s-%d.jpg", jBase, tc.w), nil, "")
		want(t, resp, 200)
		if cc := resp.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Errorf("%d.jpg cache-control: %q", tc.w, cc)
		}
		if corp := resp.Header().Get("Cross-Origin-Resource-Policy"); corp != "cross-origin" {
			t.Errorf("%d.jpg CORP: %q", tc.w, corp)
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(resp.Body.Bytes()))
		if err != nil || cfg.Width != tc.w || cfg.Height != tc.h {
			t.Errorf("%d.jpg decoded = %dx%d err=%v", tc.w, cfg.Width, cfg.Height, err)
		}
	}

	// 1000x600 PNG -> 480.png, 960.png (no 1600.png), preserves alpha
	p := decodeItem(t, e.upload("author:3", "alpha.png", makeAlphaPNG(t, 1000, 600)))
	pBase := strings.TrimSuffix(p.URL, ".png")
	want(t, e.req("", "GET", pBase+"-1600.png", nil, ""), 404)
	r480 := e.req("", "GET", pBase+"-480.png", nil, "")
	want(t, r480, 200)
	im, err := png.Decode(bytes.NewReader(r480.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if im.Bounds().Dx() != 480 || im.Bounds().Dy() != 288 {
		t.Fatalf("png 480 dims: %v", im.Bounds())
	}
	_, _, _, aRight := im.At(460, 144).RGBA()
	if aRight != 0 {
		t.Fatalf("png variant lost transparency: alpha=%d", aRight)
	}

	// Small 400x300 JPEG -> 0 variants
	s := decodeItem(t, e.upload("author:3", "small.jpg", makeJPEG(t, 400, 300, 0)))
	sBase := strings.TrimSuffix(s.URL, ".jpg")
	want(t, e.req("", "GET", sBase+"-480.jpg", nil, ""), 404)

	// filterHTML emits srcset + sizes for images with variants and stays idempotent.
	in := `<p>hi</p><img src="` + j.URL + `" alt="w"><img src="` + s.URL + `" alt="s">`
	outAny, err := e.plugin.filterHTML(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	out := outAny.(string)
	wantSrcset := fmt.Sprintf(`srcset="%s-480.jpg 480w, %s-960.jpg 960w, %s-1600.jpg 1600w, %s 2000w"`, jBase, jBase, jBase, j.URL)
	if !strings.Contains(out, wantSrcset) || !strings.Contains(out, `sizes="(max-width: 800px) 100vw, 896px"`) {
		t.Fatalf("filterHTML missing srcset/sizes: %s", out)
	}
	if strings.Contains(out, sBase+"-480.jpg") {
		t.Fatalf("small image got variant in srcset: %s", out)
	}
	again, _ := e.plugin.filterHTML(context.Background(), out)
	if again.(string) != out {
		t.Fatalf("filterHTML not idempotent: %s", again)
	}
}

func TestEXIFOrientation6StoresUprightDimsAndRotatesVariants(t *testing.T) {
	e := newEnv(t)
	// Raw 1200x800 with orientation=6 (90° CW): top-left red quadrant becomes top-right.
	// Displayed upright size must be 800x1200, and 480 variant must be 480x720.
	it := decodeItem(t, e.upload("author:3", "portrait.jpg", makeJPEG(t, 1200, 800, 6)))
	if it.Width != 800 || it.Height != 1200 {
		t.Fatalf("upright dims = %dx%d, want 800x1200", it.Width, it.Height)
	}
	base := strings.TrimSuffix(it.URL, ".jpg")
	r480 := e.req("", "GET", base+"-480.jpg", nil, "")
	want(t, r480, 200)
	im, err := jpeg.Decode(bytes.NewReader(r480.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if im.Bounds().Dx() != 480 || im.Bounds().Dy() != 720 {
		t.Fatalf("rotated variant dims = %v, want 480x720", im.Bounds())
	}
	// After 90° CW rotation, top-right (360, 120) must be red (R >> B), and top-left (120, 120) must be blue (B >> R).
	rr, _, rb, _ := im.At(360, 120).RGBA()
	lr, _, lb, _ := im.At(120, 120).RGBA()
	if rr <= rb || lb <= lr {
		t.Fatalf("orientation 6 rotation wrong: top-right=(%d,%d) top-left=(%d,%d)", rr, rb, lr, lb)
	}
}

func TestAnimatedImagesSkipVariants(t *testing.T) {
	e := newEnv(t)

	// 2-frame GIF 600x400
	pal := color.Palette{color.Black, color.White}
	f1 := image.NewPaletted(image.Rect(0, 0, 600, 400), pal)
	f2 := image.NewPaletted(image.Rect(0, 0, 600, 400), pal)
	var gb bytes.Buffer
	if err := gif.EncodeAll(&gb, &gif.GIF{Image: []*image.Paletted{f1, f2}, Delay: []int{10, 10}}); err != nil {
		t.Fatal(err)
	}
	g := decodeItem(t, e.upload("author:3", "anim.gif", gb.Bytes()))
	gBase := strings.TrimSuffix(g.URL, ".gif")
	want(t, e.req("", "GET", gBase+"-480.jpg", nil, ""), 404)

	// Animated WebP with ANMF chunk (synthetic header with VP8X anim flag + ANMF + VP8L)
	vp8l, _ := hexDecode("2f00000010071011118888fe0700")
	chunk := func(tag string, data []byte) []byte {
		c := append([]byte(tag), 0, 0, 0, 0)
		binary.LittleEndian.PutUint32(c[4:], uint32(len(data)))
		c = append(c, data...)
		if len(data)&1 == 1 {
			c = append(c, 0)
		}
		return c
	}
	vp8x := []byte{0x02, 0, 0, 0, 0, 0, 0, 0, 0, 0} // anim flag
	anmf := make([]byte, 16)
	anmf = append(anmf, chunk("VP8L", vp8l)...)
	body := []byte("WEBP")
	body = append(body, chunk("VP8X", vp8x)...)
	body = append(body, chunk("ANMF", anmf)...)
	webpBytes := append([]byte("RIFF"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(webpBytes[4:], uint32(len(body)))
	webpBytes = append(webpBytes, body...)
	if !isAnimated(kWEBP, webpBytes) {
		t.Fatal("expected animated WebP to be detected")
	}
}

func TestVariantsQuotaAndDeleteCleanup(t *testing.T) {
	// Measure exact stored size of one 1000x600 JPEG upload + its variants, then cap quota to < 2x.
	probe := newEnv(t)
	raw := makeJPEG(t, 1000, 600, 0)
	it0 := decodeItem(t, probe.upload("author:3", "one.jpg", raw))
	var vSize int64
	if err := probe.plugin.db.QueryRow(`SELECT variants_size FROM media_items WHERE id = ?`, it0.ID).Scan(&vSize); err != nil || vSize == 0 {
		t.Fatalf("variants_size=%d err=%v", vSize, err)
	}
	totalOne := it0.Size + vSize

	e := newEnvWith(t, func(p *Plugin) { p.quota = totalOne + totalOne/2 })
	w := e.upload("author:3", "first.jpg", raw)
	want(t, w, 201)
	var first itemView
	_ = json.Unmarshal(w.Body.Bytes(), &first)
	// Second upload would exceed quota once variants are counted -> 413 and leaves no extra files.
	want(t, e.upload("author:3", "second.jpg", raw), 413)

	// Deleting the first removes original AND all variants from disk and frees quota.
	want(t, e.req("author:3", "DELETE", fmt.Sprintf("/api/v1/media/items/%d", first.ID), nil, ""), 204)
	files, _ := os.ReadDir(filepath.Join(e.dir, "plugins", "media"))
	if len(files) != 0 {
		t.Fatalf("leftover files after delete: %d", len(files))
	}
	want(t, e.upload("author:3", "third.jpg", raw), 201)
}

func TestScaleAreaSubImageAndNRGBANoHalo(t *testing.T) {
	// Non-zero Bounds().Min sub-image should scale cleanly without out-of-bounds or offset bugs.
	full := image.NewRGBA(image.Rect(0, 0, 80, 80))
	for y := 10; y < 50; y++ {
		for x := 10; x < 50; x++ {
			full.SetRGBA(x, y, color.RGBA{12, 140, 200, 255})
		}
	}
	sub := full.SubImage(image.Rect(10, 10, 50, 50))
	dstSub := image.NewRGBA(image.Rect(0, 0, 10, 10))
	scaleArea(dstSub, sub)
	r, g, b, a := dstSub.RGBAAt(5, 5).R, dstSub.RGBAAt(5, 5).G, dstSub.RGBAAt(5, 5).B, dstSub.RGBAAt(5, 5).A
	if r != 12 || g != 140 || b != 200 || a != 255 {
		t.Fatalf("subimage pixel = (%d,%d,%d,%d), want (12,140,200,255)", r, g, b, a)
	}

	// NRGBA with opaque red left half and transparent green right half must not bleed green.
	src := image.NewNRGBA(image.Rect(0, 0, 100, 20))
	for y := 0; y < 20; y++ {
		for x := 0; x < 100; x++ {
			if x < 50 {
				src.SetNRGBA(x, y, color.NRGBA{255, 0, 0, 255})
			} else {
				src.SetNRGBA(x, y, color.NRGBA{0, 255, 0, 0})
			}
		}
	}
	dst := image.NewRGBA(image.Rect(0, 0, 5, 2))
	scaleArea(dst, src)
	// Middle pixel (x=2) spans source x=[40..60), half opaque red and half transparent green.
	mid := dst.RGBAAt(2, 0)
	if mid.G != 0 {
		t.Fatalf("transparent green bled into boundary pixel: %+v", mid)
	}
	if mid.R > mid.A || mid.A == 0 || mid.A == 255 {
		t.Fatalf("unexpected premultiplied boundary pixel: %+v", mid)
	}
}
