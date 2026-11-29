// SPDX-License-Identifier: AGPL-3.0-or-later

package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"strconv"
)

// variantWidths lists generated widths in descending order so smaller copies are
// scaled from the already-oriented largest variant rather than the full 24 MP source.
var variantWidths = []int{1600, 960, 480}

type variantFile struct {
	suffix string // e.g. "480.jpg" -> stored as "<base>-480.jpg"
	data   []byte
}

// readOrientation reads the EXIF orientation tag (2..8) preserved by stripJPEG.
func readOrientation(k imgKind, clean []byte) int {
	if k != kJPEG || len(clean) < 12 || clean[2] != 0xFF || clean[3] != 0xE1 {
		return 0
	}
	l := int(binary.BigEndian.Uint16(clean[4:6]))
	if l < 2 || 4+l > len(clean) {
		return 0
	}
	return exifOrientation(clean[6 : 4+l])
}

// displayDims returns (width, height) after applying EXIF orientation (5..8 swap axes).
func displayDims(w, h, orient int) (int, int) {
	if orient >= 5 && orient <= 8 {
		return h, w
	}
	return w, h
}

func isAnimated(k imgKind, clean []byte) bool {
	switch k {
	case kGIF:
		return isAnimatedGIF(clean)
	case kWEBP:
		return isAnimatedWebP(clean)
	case kPNG:
		return isAnimatedPNG(clean)
	default:
		return false
	}
}

func isAnimatedPNG(b []byte) bool {
	i := 8 // after PNG signature
	for i+12 <= len(b) {
		n := int(binary.BigEndian.Uint32(b[i:]))
		if n < 0 || i+12+n > len(b) {
			return false
		}
		typ := string(b[i+4 : i+8])
		if typ == "acTL" {
			return true
		}
		if typ == "IEND" {
			return false
		}
		i += 12 + n
	}
	return false
}

func isAnimatedWebP(b []byte) bool {
	if len(b) < 12 {
		return false
	}
	riffEnd := min(len(b), 8+int(binary.LittleEndian.Uint32(b[4:])))
	for i := 12; i+8 <= riffEnd; {
		n := int(binary.LittleEndian.Uint32(b[i+4:]))
		end := i + 8 + n + n&1
		if n < 0 || end > riffEnd {
			return false
		}
		tag := string(b[i : i+4])
		if tag == "ANMF" {
			return true
		}
		if tag == "VP8X" && n >= 10 && b[i+8]&0x02 != 0 {
			return true
		}
		i = end
	}
	return false
}

func isAnimatedGIF(b []byte) bool {
	if len(b) < 13 {
		return false
	}
	i := 13
	if b[10]&0x80 != 0 {
		i += 3 * (1 << (int(b[10]&7) + 1))
	}
	subBlocks := func(pos int) (int, bool) {
		for {
			if pos >= len(b) {
				return 0, false
			}
			n := int(b[pos])
			pos += 1 + n
			if n == 0 {
				return pos, true
			}
		}
	}
	frames := 0
	for i < len(b) {
		switch b[i] {
		case 0x3B:
			return false
		case 0x21:
			if i+2 > len(b) {
				return false
			}
			next, ok := subBlocks(i + 2)
			if !ok {
				return false
			}
			i = next
		case 0x2C:
			if i+10 > len(b) {
				return false
			}
			frames++
			if frames > 1 {
				return true
			}
			j := i + 10
			if b[i+9]&0x80 != 0 {
				j += 3 * (1 << (int(b[i+9]&7) + 1))
			}
			next, ok := subBlocks(j + 1)
			if !ok {
				return false
			}
			i = next
		default:
			return false
		}
	}
	return false
}

// makeVariants produces adaptive copies for static images wider than 480 px.
// On 1 GB hosts, downscaling happens BEFORE EXIF orientation so only a <=1600 px
// buffer is ever rotated/flipped, keeping peak RSS far below GOMEMLIMIT=256MiB.
// Variants are returned in ascending width order (480, 960, 1600).
func makeVariants(k imgKind, clean []byte, rawW, rawH, orient int) ([]variantFile, error) {
	if isAnimated(k, clean) {
		return nil, nil
	}
	dispW, dispH := displayDims(rawW, rawH, orient)
	var need []int
	for _, w := range variantWidths {
		if w < dispW {
			need = append(need, w)
		}
	}
	if len(need) == 0 {
		return nil, nil
	}

	src, _, err := image.Decode(bytes.NewReader(clean))
	if err != nil {
		return nil, err
	}

	topW := need[0]
	topH := max(1, (dispH*topW+dispW/2)/dispW)
	scaleW, scaleH := displayDims(topW, topH, orient)
	top := image.NewRGBA(image.Rect(0, 0, scaleW, scaleH))
	scaleArea(top, src)
	src = nil // release the full-resolution decoded buffer before orienting/encoding

	upright := applyOrientation(top, orient)
	top = nil

	out := make([]variantFile, len(need))
	for i, w := range need {
		var img *image.RGBA
		if i == 0 {
			img = upright
		} else {
			h := max(1, (dispH*w+dispW/2)/dispW)
			img = image.NewRGBA(image.Rect(0, 0, w, h))
			scaleArea(img, upright)
		}
		suffix, data, err := encodeVariant(k, w, img)
		if err != nil {
			return nil, err
		}
		// Store in ascending order (480, 960, 1600).
		out[len(need)-1-i] = variantFile{suffix: suffix, data: data}
	}
	return out, nil
}

func encodeVariant(k imgKind, width int, img image.Image) (string, []byte, error) {
	var buf bytes.Buffer
	ext := ".jpg"
	var err error
	if k == kPNG {
		ext = ".png"
		err = png.Encode(&buf, img)
	} else {
		err = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 82})
	}
	if err != nil {
		return "", nil, err
	}
	return strconv.Itoa(width) + ext, buf.Bytes(), nil
}

// applyOrientation transforms src according to EXIF orientation 2..8.
func applyOrientation(src *image.RGBA, orient int) *image.RGBA {
	if orient < 2 || orient > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dstW, dstH := displayDims(w, h, orient)
	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orient {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			so := y*src.Stride + x*4
			do := dy*dst.Stride + dx*4
			copy(dst.Pix[do:do+4], src.Pix[so:so+4])
		}
	}
	return dst
}

func areaSpan(pos, dstLen, srcLen int) (v0, v1 int64, i0, i1 int) {
	v0 = (int64(pos) * int64(srcLen) << 8) / int64(dstLen)
	v1 = (int64(pos+1) * int64(srcLen) << 8) / int64(dstLen)
	if v1 <= v0 {
		v1 = v0 + 256
	}
	i0 = int(v0 >> 8)
	i1 = min(srcLen-1, int((v1-1)>>8))
	return v0, v1, i0, i1
}

func axisWeight(i int, v0, v1 int64) uint64 {
	lo := max(v0, int64(i)<<8)
	hi := min(v1, int64(i+1)<<8)
	if hi <= lo {
		return 0
	}
	return uint64(hi - lo)
}

// scaleArea downscales src into dst using a zero-allocation fixed-point area filter.
func scaleArea(dst *image.RGBA, src image.Image) {
	sb := src.Bounds()
	db := dst.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	dw, dh := db.Dx(), db.Dy()
	if sw <= 0 || sh <= 0 || dw <= 0 || dh <= 0 {
		return
	}
	switch s := src.(type) {
	case *image.YCbCr:
		scaleAreaYCbCr(dst, db, dw, dh, s, sb, sw, sh)
	case *image.RGBA:
		scaleAreaRGBA(dst, db, dw, dh, s, sb, sw, sh)
	case *image.NRGBA:
		scaleAreaNRGBA(dst, db, dw, dh, s, sb, sw, sh)
	case *image.Gray:
		scaleAreaGray(dst, db, dw, dh, s, sb, sw, sh)
	default:
		scaleAreaGeneric(dst, db, dw, dh, src, sb, sw, sh)
	}
}

func scaleAreaYCbCr(dst *image.RGBA, db image.Rectangle, dw, dh int, s *image.YCbCr, sb image.Rectangle, sw, sh int) {
	for dy := 0; dy < dh; dy++ {
		y0, y1, iy0, iy1 := areaSpan(dy, dh, sh)
		for dx := 0; dx < dw; dx++ {
			x0, x1, ix0, ix1 := areaSpan(dx, dw, sw)
			var sumR, sumG, sumB, sumW uint64
			for iy := iy0; iy <= iy1; iy++ {
				wy := axisWeight(iy, y0, y1)
				sy := sb.Min.Y + iy
				for ix := ix0; ix <= ix1; ix++ {
					w := axisWeight(ix, x0, x1) * wy
					sx := sb.Min.X + ix
					r, g, b := color.YCbCrToRGB(s.Y[s.YOffset(sx, sy)], s.Cb[s.COffset(sx, sy)], s.Cr[s.COffset(sx, sy)])
					sumR += uint64(r) * w
					sumG += uint64(g) * w
					sumB += uint64(b) * w
					sumW += w
				}
			}
			off := dst.PixOffset(db.Min.X+dx, db.Min.Y+dy)
			dst.Pix[off+0] = uint8((sumR + sumW/2) / sumW)
			dst.Pix[off+1] = uint8((sumG + sumW/2) / sumW)
			dst.Pix[off+2] = uint8((sumB + sumW/2) / sumW)
			dst.Pix[off+3] = 255
		}
	}
}

func scaleAreaRGBA(dst *image.RGBA, db image.Rectangle, dw, dh int, s *image.RGBA, sb image.Rectangle, sw, sh int) {
	for dy := 0; dy < dh; dy++ {
		y0, y1, iy0, iy1 := areaSpan(dy, dh, sh)
		for dx := 0; dx < dw; dx++ {
			x0, x1, ix0, ix1 := areaSpan(dx, dw, sw)
			var sumR, sumG, sumB, sumA, sumW uint64
			for iy := iy0; iy <= iy1; iy++ {
				wy := axisWeight(iy, y0, y1)
				sy := sb.Min.Y + iy
				for ix := ix0; ix <= ix1; ix++ {
					w := axisWeight(ix, x0, x1) * wy
					soff := s.PixOffset(sb.Min.X+ix, sy)
					sumR += uint64(s.Pix[soff+0]) * w
					sumG += uint64(s.Pix[soff+1]) * w
					sumB += uint64(s.Pix[soff+2]) * w
					sumA += uint64(s.Pix[soff+3]) * w
					sumW += w
				}
			}
			off := dst.PixOffset(db.Min.X+dx, db.Min.Y+dy)
			dst.Pix[off+0] = uint8((sumR + sumW/2) / sumW)
			dst.Pix[off+1] = uint8((sumG + sumW/2) / sumW)
			dst.Pix[off+2] = uint8((sumB + sumW/2) / sumW)
			dst.Pix[off+3] = uint8((sumA + sumW/2) / sumW)
		}
	}
}

func scaleAreaNRGBA(dst *image.RGBA, db image.Rectangle, dw, dh int, s *image.NRGBA, sb image.Rectangle, sw, sh int) {
	for dy := 0; dy < dh; dy++ {
		y0, y1, iy0, iy1 := areaSpan(dy, dh, sh)
		for dx := 0; dx < dw; dx++ {
			x0, x1, ix0, ix1 := areaSpan(dx, dw, sw)
			var sumR, sumG, sumB, sumA, sumW uint64
			for iy := iy0; iy <= iy1; iy++ {
				wy := axisWeight(iy, y0, y1)
				sy := sb.Min.Y + iy
				for ix := ix0; ix <= ix1; ix++ {
					w := axisWeight(ix, x0, x1) * wy
					soff := s.PixOffset(sb.Min.X+ix, sy)
					a := uint64(s.Pix[soff+3])
					wa := w * a
					sumR += uint64(s.Pix[soff+0]) * wa
					sumG += uint64(s.Pix[soff+1]) * wa
					sumB += uint64(s.Pix[soff+2]) * wa
					sumA += wa
					sumW += w
				}
			}
			da := uint8((sumA + sumW/2) / sumW)
			denom := 255 * sumW
			dr := uint8((sumR + denom/2) / denom)
			dg := uint8((sumG + denom/2) / denom)
			dbv := uint8((sumB + denom/2) / denom)
			off := dst.PixOffset(db.Min.X+dx, db.Min.Y+dy)
			dst.Pix[off+0] = min(dr, da)
			dst.Pix[off+1] = min(dg, da)
			dst.Pix[off+2] = min(dbv, da)
			dst.Pix[off+3] = da
		}
	}
}

func scaleAreaGray(dst *image.RGBA, db image.Rectangle, dw, dh int, s *image.Gray, sb image.Rectangle, sw, sh int) {
	for dy := 0; dy < dh; dy++ {
		y0, y1, iy0, iy1 := areaSpan(dy, dh, sh)
		for dx := 0; dx < dw; dx++ {
			x0, x1, ix0, ix1 := areaSpan(dx, dw, sw)
			var sumY, sumW uint64
			for iy := iy0; iy <= iy1; iy++ {
				wy := axisWeight(iy, y0, y1)
				sy := sb.Min.Y + iy
				for ix := ix0; ix <= ix1; ix++ {
					w := axisWeight(ix, x0, x1) * wy
					sumY += uint64(s.Pix[s.PixOffset(sb.Min.X+ix, sy)]) * w
					sumW += w
				}
			}
			v := uint8((sumY + sumW/2) / sumW)
			off := dst.PixOffset(db.Min.X+dx, db.Min.Y+dy)
			dst.Pix[off+0] = v
			dst.Pix[off+1] = v
			dst.Pix[off+2] = v
			dst.Pix[off+3] = 255
		}
	}
}

func scaleAreaGeneric(dst *image.RGBA, db image.Rectangle, dw, dh int, src image.Image, sb image.Rectangle, sw, sh int) {
	for dy := 0; dy < dh; dy++ {
		y0, y1, iy0, iy1 := areaSpan(dy, dh, sh)
		for dx := 0; dx < dw; dx++ {
			x0, x1, ix0, ix1 := areaSpan(dx, dw, sw)
			var sumR, sumG, sumB, sumA, sumW uint64
			for iy := iy0; iy <= iy1; iy++ {
				wy := axisWeight(iy, y0, y1)
				sy := sb.Min.Y + iy
				for ix := ix0; ix <= ix1; ix++ {
					w := axisWeight(ix, x0, x1) * wy
					r, g, b, a := src.At(sb.Min.X+ix, sy).RGBA()
					sumR += uint64(r) * w
					sumG += uint64(g) * w
					sumB += uint64(b) * w
					sumA += uint64(a) * w
					sumW += w
				}
			}
			denom := 257 * sumW
			da := uint8((sumA + denom/2) / denom)
			dr := uint8((sumR + denom/2) / denom)
			dg := uint8((sumG + denom/2) / denom)
			dbv := uint8((sumB + denom/2) / denom)
			off := dst.PixOffset(db.Min.X+dx, db.Min.Y+dy)
			dst.Pix[off+0] = min(dr, da)
			dst.Pix[off+1] = min(dg, da)
			dst.Pix[off+2] = min(dbv, da)
			dst.Pix[off+3] = da
		}
	}
}
