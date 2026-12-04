// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"bytes"
	"encoding/json"
	"image/png"
	"strings"
	"testing"
	"time"
)

func TestPoWChallengeValidationAndReplay(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	c := e.client("198.51.100.10")

	// Missing challenge -> 400.
	want(t, c.do("POST", "/login", map[string]any{
		"username": "admin", "password": adminPW, "form_ms": 1000,
	}), 400)

	// Valid challenge works once, replay is rejected.
	cw := c.do("GET", "/challenge", nil)
	want(t, cw, 200)
	var ch challengeResponse
	if err := json.Unmarshal(cw.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	if ch.PuzzleRequired {
		t.Fatal("first attempt must not require interactive puzzle")
	}
	sub := powSubmission{
		Salt: ch.Salt, Nonce: solvePoWChallenge(ch.Salt, ch.Difficulty),
		Exp: ch.Exp, Difficulty: ch.Difficulty, Sig: ch.Sig,
	}
	// Wrong nonce fails.
	badSub := sub
	badSub.Nonce ^= 1
	want(t, c.do("POST", "/login", map[string]any{
		"username": "admin", "password": adminPW, "form_ms": 1000, "challenge": badSub,
	}), 400)

	// Valid nonce succeeds.
	want(t, c.do("POST", "/login", map[string]any{
		"username": "admin", "password": adminPW, "form_ms": 1000, "challenge": sub,
	}), 200)

	// Replay with same salt is rejected.
	want(t, c.do("POST", "/login", map[string]any{
		"username": "admin", "password": adminPW, "form_ms": 1000, "challenge": sub,
	}), 400)
}

func TestPuzzleEscalationImagesAndTrajectory(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	c := e.client("198.51.100.20")

	// First 3 attempts fail with wrong password; first 3 challenges do not require puzzle.
	for i := 0; i < 3; i++ {
		want(t, c.login("admin", "wrong-password-attempt"), 401)
	}

	// 4th attempt: /challenge now requires puzzle and serves valid PNGs with no-store.
	cw := c.do("GET", "/challenge", nil)
	want(t, cw, 200)
	var ch challengeResponse
	if err := json.Unmarshal(cw.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	if !ch.PuzzleRequired || ch.PuzzleID == "" {
		t.Fatalf("expected puzzle_required after 3 failures: %+v", ch)
	}

	bg := c.do("GET", "/captcha/"+ch.PuzzleID+"/bg.png", nil)
	want(t, bg, 200)
	if bg.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("bg.png Cache-Control = %q", bg.Header().Get("Cache-Control"))
	}
	if _, err := png.Decode(bytes.NewReader(bg.Body.Bytes())); err != nil {
		t.Fatalf("bg.png invalid PNG: %v", err)
	}
	pc := c.do("GET", "/captcha/"+ch.PuzzleID+"/piece.png", nil)
	want(t, pc, 200)
	if _, err := png.Decode(bytes.NewReader(pc.Body.Bytes())); err != nil {
		t.Fatalf("piece.png invalid PNG: %v", err)
	}

	e.p.puzzles.mu.Lock()
	ent := e.p.puzzles.items[ch.PuzzleID]
	e.p.puzzles.mu.Unlock()
	if ent == nil {
		t.Fatal("puzzle missing from store")
	}
	tx, ty := ent.targetX, ent.targetY

	// Robotic linear trail is rejected and consumes the puzzle.
	sub1 := powSubmission{
		Salt: ch.Salt, Nonce: solvePoWChallenge(ch.Salt, ch.Difficulty),
		Exp: ch.Exp, Difficulty: ch.Difficulty, Sig: ch.Sig,
	}
	step := tx / 4
	robotTrail := []trailPoint{
		{T: 0, X: 0, Y: ty},
		{T: 100, X: step, Y: ty},
		{T: 200, X: step * 2, Y: ty},
		{T: 300, X: step * 3, Y: ty},
		{T: 400, X: step * 4, Y: ty},
	}
	want(t, c.do("POST", "/login", map[string]any{
		"username": "admin", "password": adminPW, "form_ms": 1000,
		"challenge": sub1,
		"puzzle":    puzzleAnswer{ID: ch.PuzzleID, X: step * 4, Trail: robotTrail},
	}), 403)

	// New challenge + valid human trajectory passes (after puzzle cooldown).
	e.now = e.now.Add(3 * time.Second)
	want(t, c.login("admin", adminPW), 200)
}

func TestHoneypotAndFastSubmitTriggerPuzzle(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	c := e.client("198.51.100.30")

	body := c.loginBody("admin", adminPW)
	body["website"] = "https://spam.example"
	want(t, c.do("POST", "/login", body), 403)

	body2 := c.loginBody("admin", adminPW)
	body2["form_ms"] = 120
	w := c.do("POST", "/login", body2)
	want(t, w, 403)
	if !strings.Contains(w.Body.String(), "puzzle_required") {
		t.Fatalf("expected puzzle_required, got %s", w.Body.String())
	}

	body3 := c.loginBody("admin", adminPW)
	delete(body3, "form_ms")
	w3 := c.do("POST", "/login", body3)
	want(t, w3, 403)
	if !strings.Contains(w3.Body.String(), "puzzle_required") {
		t.Fatalf("expected puzzle_required when form_ms omitted, got %s", w3.Body.String())
	}
}

func TestPasswordSprayingRaisesDifficultyAndTriggersPuzzle(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()

	for i := 0; i < sprayWarnThresh; i++ {
		c := e.client("198.51.101." + string(rune('1'+i%9)) + string(rune('0'+i/9)))
		// Use unique IPv4s
		ip := "198.51.102." + func(n int) string { return string(rune('0'+n/10)) + string(rune('0'+n%10)) }(i+10)
		c = e.client(ip)
		want(t, c.login("user"+string(rune('a'+i)), "wrong-password-123"), 401)
	}
	fresh := e.client("198.51.105.1")
	cw := fresh.do("GET", "/challenge", nil)
	want(t, cw, 200)
	var ch challengeResponse
	if err := json.Unmarshal(cw.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	if ch.Difficulty < 20 || !ch.PuzzleRequired {
		t.Fatalf("expected escalated difficulty >=20 and puzzle_required=true, got %+v", ch)
	}
	if !strings.Contains(e.logs.String(), "high sign-in failure rate") {
		t.Fatalf("expected spray warning in logs:\n%s", e.logs.String())
	}
	// After spray window passes, difficulty returns to baseline.
	e.now = e.now.Add(sprayWindow + time.Second)
	cw2 := fresh.do("GET", "/challenge", nil)
	var ch2 challengeResponse
	_ = json.Unmarshal(cw2.Body.Bytes(), &ch2)
	if ch2.Difficulty != basePoWBits || ch2.PuzzleRequired {
		t.Fatalf("expected baseline after window, got %+v", ch2)
	}
}

func TestPuzzleGenerationRateLimit(t *testing.T) {
	e := newEnv(t)
	e.setupAdmin()
	c := e.client("198.51.100.40")

	for i := 0; i < puzzleFailThresh; i++ {
		want(t, c.login("admin", "wrong-password-attempt"), 401)
	}
	want(t, c.do("GET", "/challenge", nil), 200)

	// Immediate second puzzle request from the same IP is rate-limited.
	w := c.do("GET", "/challenge", nil)
	want(t, w, 429)
	if w.Header().Get("Retry-After") != "2" {
		t.Fatalf("Retry-After = %q, want 2", w.Header().Get("Retry-After"))
	}

	// Another IP is not affected.
	other := e.client("198.51.100.41")
	for i := 0; i < puzzleFailThresh; i++ {
		want(t, other.login("admin", "wrong-password-attempt"), 401)
	}
	want(t, other.do("GET", "/challenge", nil), 200)

	// After 2s cooldown, the first IP can request a puzzle again.
	e.now = e.now.Add(puzzleCooldown)
	want(t, c.do("GET", "/challenge", nil), 200)
}
