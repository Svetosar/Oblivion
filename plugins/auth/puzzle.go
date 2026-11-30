// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"sync"
	"time"
)

const (
	puzzleW      = 280
	puzzleH      = 140
	pieceSize    = 44
	puzzleTTL      = 2 * time.Minute
	maxPuzzles     = 256
	puzzleCooldown = 2 * time.Second
	maxPuzzleIPs   = 1024
	puzzleXTol     = 5
	minTrailPts  = 5
	maxTrailPts  = 500
	minTrailMS   = 250
	maxTrailMS   = 30000
)

type trailPoint struct {
	T int64 `json:"t"` // elapsed ms from drag start
	X int   `json:"x"`
	Y int   `json:"y"`
}

type puzzleAnswer struct {
	ID    string       `json:"id"`
	X     int          `json:"x"`
	Trail []trailPoint `json:"trail"`
}

type puzzleEntry struct {
	targetX int
	targetY int
	exp     time.Time
	bgPNG   []byte
	piece   []byte
}

type puzzleStore struct {
	mu     sync.Mutex
	items  map[string]*puzzleEntry
	lastIP map[string]time.Time
}

func (s *puzzleStore) allowIP(ip string, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lastIP == nil {
		s.lastIP = map[string]time.Time{}
	}
	if prev, ok := s.lastIP[ip]; ok && now.Sub(prev) < puzzleCooldown {
		return false
	}
	if len(s.lastIP) >= maxPuzzleIPs {
		for k, t := range s.lastIP {
			if now.Sub(t) >= puzzleCooldown {
				delete(s.lastIP, k)
			}
		}
		if len(s.lastIP) >= maxPuzzleIPs {
			for k := range s.lastIP {
				delete(s.lastIP, k)
				if len(s.lastIP) < maxPuzzleIPs*9/10 {
					break
				}
			}
		}
	}
	s.lastIP[ip] = now
	return true
}

func randInt(max int) int {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return int(binary.LittleEndian.Uint32(b[:]) % uint32(max))
}

func inPuzzlePiece(dx, dy int) bool {
	if dx < 0 || dy < 0 || dx >= pieceSize || dy >= pieceSize {
		return false
	}
	const margin = 7
	const r = 7
	// Right protruding tab
	if dx >= pieceSize-margin {
		cx, cy := pieceSize-margin, pieceSize/2
		return (dx-cx)*(dx-cx)+(dy-cy)*(dy-cy) <= r*r
	}
	// Top protruding tab
	if dy < margin {
		cx, cy := pieceSize/2, margin
		return (dx-cx)*(dx-cx)+(dy-cy)*(dy-cy) <= r*r
	}
	// Left notch cutout
	if dx >= margin && dx < margin+r {
		cx, cy := margin, pieceSize/2
		if (dx-cx)*(dx-cx)+(dy-cy)*(dy-cy) <= (r-1)*(r-1) {
			return false
		}
	}
	return dx >= margin && dx < pieceSize-margin && dy >= margin && dy < pieceSize-margin+2
}

func isPieceBorder(dx, dy int) bool {
	if !inPuzzlePiece(dx, dy) {
		return false
	}
	return !inPuzzlePiece(dx-1, dy) || !inPuzzlePiece(dx+1, dy) || !inPuzzlePiece(dx, dy-1) || !inPuzzlePiece(dx, dy+1)
}

func blendPixel(img *image.NRGBA, x, y int, c color.NRGBA) {
	if x < 0 || y < 0 || x >= puzzleW || y >= puzzleH {
		return
	}
	dst := img.NRGBAAt(x, y)
	a := uint16(c.A)
	inv := 255 - a
	img.SetNRGBA(x, y, color.NRGBA{
		R: uint8((uint16(c.R)*a + uint16(dst.R)*inv) / 255),
		G: uint8((uint16(c.G)*a + uint16(dst.G)*inv) / 255),
		B: uint8((uint16(c.B)*a + uint16(dst.B)*inv) / 255),
		A: 255,
	})
}

func renderPuzzleImages(targetX, targetY, decoyX, decoyY int) (bgPNG, piecePNG []byte, err error) {
	bg := image.NewNRGBA(image.Rect(0, 0, puzzleW, puzzleH))
	r1, g1, b1 := uint8(30+randInt(80)), uint8(40+randInt(90)), uint8(70+randInt(110))
	r2, g2, b2 := uint8(120+randInt(100)), uint8(100+randInt(100)), uint8(90+randInt(120))
	for y := 0; y < puzzleH; y++ {
		ty := float64(y) / float64(puzzleH)
		for x := 0; x < puzzleW; x++ {
			tx := float64(x) / float64(puzzleW)
			w := 0.5*tx + 0.5*ty + 0.08*math.Sin(float64(x)/17.0)*math.Cos(float64(y)/13.0)
			if w < 0 {
				w = 0
			} else if w > 1 {
				w = 1
			}
			bg.SetNRGBA(x, y, color.NRGBA{
				R: uint8(float64(r1)*(1-w) + float64(r2)*w),
				G: uint8(float64(g1)*(1-w) + float64(g2)*w),
				B: uint8(float64(b1)*(1-w) + float64(b2)*w),
				A: 255,
			})
		}
	}

	// Procedural geometric shapes to defeat trivial edge/brightness thresholding.
	for i := 0; i < 10; i++ {
		cx, cy := randInt(puzzleW), randInt(puzzleH)
		rad := 12 + randInt(28)
		col := color.NRGBA{R: uint8(40 + randInt(200)), G: uint8(40 + randInt(200)), B: uint8(40 + randInt(200)), A: 75}
		for dy := -rad; dy <= rad; dy++ {
			for dx := -rad; dx <= rad; dx++ {
				if dx*dx+dy*dy <= rad*rad {
					blendPixel(bg, cx+dx, cy+dy, col)
				}
			}
		}
	}

	// Extract puzzle piece before darkening the cutouts.
	piece := image.NewNRGBA(image.Rect(0, 0, pieceSize, pieceSize))
	for dy := 0; dy < pieceSize; dy++ {
		for dx := 0; dx < pieceSize; dx++ {
			if !inPuzzlePiece(dx, dy) {
				continue
			}
			if isPieceBorder(dx, dy) {
				piece.SetNRGBA(dx, dy, color.NRGBA{R: 255, G: 255, B: 255, A: 240})
			} else {
				piece.SetNRGBA(dx, dy, bg.NRGBAAt(targetX+dx, targetY+dy))
			}
		}
	}

	// Draw real cutout + decoy cutout on background.
	drawCutout := func(ox, oy int, shade uint8) {
		for dy := 0; dy < pieceSize; dy++ {
			for dx := 0; dx < pieceSize; dx++ {
				if !inPuzzlePiece(dx, dy) {
					continue
				}
				if isPieceBorder(dx, dy) {
					blendPixel(bg, ox+dx, oy+dy, color.NRGBA{R: 255, G: 255, B: 255, A: 180})
				} else {
					blendPixel(bg, ox+dx, oy+dy, color.NRGBA{R: 12, G: 14, B: 18, A: shade})
				}
			}
		}
	}
	drawCutout(decoyX, decoyY, 130)
	drawCutout(targetX, targetY, 165)

	var bgBuf, pcBuf bytes.Buffer
	if err := png.Encode(&bgBuf, bg); err != nil {
		return nil, nil, err
	}
	if err := png.Encode(&pcBuf, piece); err != nil {
		return nil, nil, err
	}
	return bgBuf.Bytes(), pcBuf.Bytes(), nil
}

func (s *puzzleStore) create(now time.Time) (string, int, error) {
	targetX := 85 + randInt(puzzleW-pieceSize-100)
	targetY := 14 + randInt(puzzleH-pieceSize-28)
	decoyX := 60 + randInt(puzzleW-pieceSize-75)
	if decoyX >= targetX-52 && decoyX <= targetX+52 {
		if targetX > puzzleW/2 {
			decoyX = 50 + randInt(30)
		} else {
			decoyX = puzzleW - pieceSize - 20 - randInt(25)
		}
	}
	decoyY := 14 + randInt(puzzleH-pieceSize-28)

	bgPNG, piecePNG, err := renderPuzzleImages(targetX, targetY, decoyX, decoyY)
	if err != nil {
		return "", 0, err
	}
	var idBuf [16]byte
	if _, err := rand.Read(idBuf[:]); err != nil {
		return "", 0, err
	}
	id := hex.EncodeToString(idBuf[:])

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.items == nil {
		s.items = map[string]*puzzleEntry{}
	}
	if len(s.items) >= maxPuzzles {
		for k, e := range s.items {
			if now.After(e.exp) {
				delete(s.items, k)
			}
		}
		if len(s.items) >= maxPuzzles {
			for k := range s.items {
				delete(s.items, k)
				if len(s.items) < maxPuzzles*9/10 {
					break
				}
			}
		}
	}
	s.items[id] = &puzzleEntry{
		targetX: targetX,
		targetY: targetY,
		exp:     now.Add(puzzleTTL),
		bgPNG:   bgPNG,
		piece:   piecePNG,
	}
	return id, targetY, nil
}

func (s *puzzleStore) getImage(id string, piece bool, now time.Time) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e := s.items[id]
	if e == nil || now.After(e.exp) {
		return nil, false
	}
	if piece {
		return e.piece, true
	}
	return e.bgPNG, true
}

func (s *puzzleStore) verify(id string, x int, trail []trailPoint, now time.Time) bool {
	s.mu.Lock()
	e := s.items[id]
	delete(s.items, id) // single-use: consume immediately
	s.mu.Unlock()
	if e == nil || now.After(e.exp) {
		return false
	}
	dx := x - e.targetX
	if dx < -puzzleXTol || dx > puzzleXTol {
		return false
	}
	return validTrail(x, trail)
}

func validTrail(finalX int, trail []trailPoint) bool {
	if len(trail) < minTrailPts || len(trail) > maxTrailPts {
		return false
	}
	first, last := trail[0], trail[len(trail)-1]
	dur := last.T - first.T
	if dur < minTrailMS || dur > maxTrailMS {
		return false
	}
	if first.X > 12 {
		return false
	}
	if diff := last.X - finalX; diff < -6 || diff > 6 {
		return false
	}
	hasStepVariation := false
	prevDX := 0
	for i := 1; i < len(trail); i++ {
		if trail[i].T < trail[i-1].T {
			return false
		}
		step := trail[i].X - trail[i-1].X
		if i > 1 && step != prevDX {
			hasStepVariation = true
		}
		prevDX = step
	}
	return hasStepVariation
}

func (p *Plugin) handleCaptchaBG(w http.ResponseWriter, r *http.Request) {
	p.serveCaptchaPNG(w, r, false)
}

func (p *Plugin) handleCaptchaPiece(w http.ResponseWriter, r *http.Request) {
	p.serveCaptchaPNG(w, r, true)
}

func (p *Plugin) serveCaptchaPNG(w http.ResponseWriter, r *http.Request, piece bool) {
	id := r.PathValue("id")
	if len(id) != 32 {
		http.NotFound(w, r)
		return
	}
	b, ok := p.puzzles.getImage(id, piece, p.now())
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(b)
}
