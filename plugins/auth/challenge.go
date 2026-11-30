// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

const (
	challengeTTL     = 2 * time.Minute
	basePoWBits      = 18
	sprayWindow      = 5 * time.Minute
	sprayWarnThresh  = 20
	sprayHighThresh  = 60
	maxUsedSaltCount = 10000
	puzzleFailThresh = 3
)

type powSubmission struct {
	Salt       string `json:"salt"`
	Nonce      uint64 `json:"nonce"`
	Exp        int64  `json:"exp"`
	Difficulty int    `json:"difficulty"`
	Sig        string `json:"sig"`
}

type challengeResponse struct {
	Salt           string `json:"salt"`
	Difficulty     int    `json:"difficulty"`
	Exp            int64  `json:"exp"`
	Sig            string `json:"sig"`
	PuzzleRequired bool   `json:"puzzle_required"`
	PuzzleID       string `json:"puzzle_id,omitempty"`
	PuzzleY        int    `json:"puzzle_y,omitempty"`
}

// sprayTracker counts global failed sign-ins in a sliding window to detect
// distributed password spraying and adaptively raise challenge difficulty.
type sprayTracker struct {
	mu       sync.Mutex
	times    []time.Time
	warnedAt time.Time
}

func (s *sprayTracker) pruneLocked(now time.Time) {
	cutoff := now.Add(-sprayWindow)
	i := 0
	for i < len(s.times) && s.times[i].Before(cutoff) {
		i++
	}
	if i > 0 {
		copy(s.times, s.times[i:])
		s.times = s.times[:len(s.times)-i]
	}
}

func (s *sprayTracker) recordFail(now time.Time) (count int, firstSpike bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	if len(s.times) < 1024 {
		s.times = append(s.times, now)
	}
	count = len(s.times)
	if count >= sprayWarnThresh && now.Sub(s.warnedAt) > sprayWindow {
		s.warnedAt = now
		firstSpike = true
	}
	return count, firstSpike
}

func (s *sprayTracker) count(now time.Time) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(now)
	return len(s.times)
}

func (s *sprayTracker) difficulty(now time.Time) int {
	n := s.count(now)
	switch {
	case n >= sprayHighThresh:
		return 22
	case n >= sprayWarnThresh:
		return 20
	default:
		return basePoWBits
	}
}

// challengeStore remembers used PoW salts until expiry to block replay attacks.
type challengeStore struct {
	mu   sync.Mutex
	used map[string]int64
}

func (c *challengeStore) markUsed(salt string, exp int64, now int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.used == nil {
		c.used = map[string]int64{}
	}
	if _, exists := c.used[salt]; exists {
		return false
	}
	if len(c.used) >= maxUsedSaltCount {
		for k, v := range c.used {
			if v < now {
				delete(c.used, k)
			}
		}
		if len(c.used) >= maxUsedSaltCount {
			for k := range c.used {
				delete(c.used, k)
				if len(c.used) < maxUsedSaltCount*9/10 {
					break
				}
			}
		}
	}
	c.used[salt] = exp
	return true
}

func newPoWSecret() ([]byte, error) {
	b := make([]byte, 32)
	_, err := rand.Read(b)
	return b, err
}

func signChallenge(secret []byte, salt string, diff int, exp int64) string {
	mac := hmac.New(sha256.New, secret)
	_, _ = fmt.Fprintf(mac, "%s:%d:%d", salt, diff, exp)
	return hex.EncodeToString(mac.Sum(nil))
}

func leadingZeroBits(sum [32]byte) int {
	n := 0
	for _, b := range sum {
		if b == 0 {
			n += 8
			continue
		}
		for bit := 7; bit >= 0; bit-- {
			if b&(1<<bit) != 0 {
				return n
			}
			n++
		}
	}
	return n
}

func (p *Plugin) puzzleRequired(ik string, now time.Time) bool {
	return p.ipLimit.failsCount(ik) >= puzzleFailThresh || p.spray.count(now) >= sprayWarnThresh
}

func (p *Plugin) handleChallenge(w http.ResponseWriter, r *http.Request) {
	now := p.now()
	ik := ipKey(p.clientIP(r))
	var saltBuf [16]byte
	if _, err := rand.Read(saltBuf[:]); err != nil {
		p.internalErr(w, "generate challenge", err)
		return
	}
	salt := hex.EncodeToString(saltBuf[:])
	diff := p.spray.difficulty(now)
	exp := now.Add(challengeTTL).Unix()
	sig := signChallenge(p.powSecret, salt, diff, exp)

	resp := challengeResponse{
		Salt:           salt,
		Difficulty:     diff,
		Exp:            exp,
		Sig:            sig,
		PuzzleRequired: p.puzzleRequired(ik, now),
	}
	if resp.PuzzleRequired {
		if !p.puzzles.allowIP(ik, now) {
			w.Header().Set("Retry-After", "2")
			writeErr(w, http.StatusTooManyRequests, "too many puzzle requests")
			return
		}
		id, y, err := p.puzzles.create(now)
		if err != nil {
			p.internalErr(w, "generate puzzle", err)
			return
		}
		resp.PuzzleID = id
		resp.PuzzleY = y
	}
	writeJSON(w, http.StatusOK, resp)
}

func (p *Plugin) verifyPoW(sub *powSubmission, now time.Time) bool {
	if sub == nil || len(sub.Salt) != 32 {
		return false
	}
	nowSec := now.Unix()
	if sub.Exp < nowSec || sub.Exp > now.Add(challengeTTL+time.Minute).Unix() {
		return false
	}
	if sub.Difficulty < p.spray.difficulty(now) || sub.Difficulty > 26 {
		return false
	}
	wantSig, err := hex.DecodeString(signChallenge(p.powSecret, sub.Salt, sub.Difficulty, sub.Exp))
	if err != nil {
		return false
	}
	gotSig, err := hex.DecodeString(sub.Sig)
	if err != nil || !hmac.Equal(gotSig, wantSig) {
		return false
	}
	sum := sha256.Sum256([]byte(sub.Salt + ":" + strconv.FormatUint(sub.Nonce, 10)))
	if leadingZeroBits(sum) < sub.Difficulty {
		return false
	}
	return p.challenges.markUsed(sub.Salt, sub.Exp, nowSec)
}
