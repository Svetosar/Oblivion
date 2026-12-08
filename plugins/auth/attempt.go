// SPDX-License-Identifier: AGPL-3.0-or-later

package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"oblivion/sdk"
)

// perNetHashes is how many password checks one client network may have in
// flight. It is below hashSlots on purpose: a single client must not be able to
// occupy every slot and starve everybody else.
const perNetHashes = 1

// flights counts in-flight password checks per limiter key. Entries exist only
// while a check runs, so the map is bounded by the number of live requests.
type flights struct {
	mu sync.Mutex
	n  map[string]int
}

func (f *flights) enter(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n == nil {
		f.n = map[string]int{}
	}
	if f.n[key] >= perNetHashes {
		return false
	}
	f.n[key]++
	return true
}

func (f *flights) leave(key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n[key]--; f.n[key] <= 0 {
		delete(f.n, key)
	}
}

// attempt is one credential check guarded by both limiters. begin reserves the
// try before any hashing; finish settles it. The default outcome is "refund"
// (early return, 503, client gone) so only real failures are counted.
type attempt struct {
	p      *Plugin
	ik, uk string
	state  int // 0 aborted, 1 failed, 2 succeeded
}

type rateLimitErr struct {
	retryAfter time.Duration
	msg        string
}

func (e rateLimitErr) Error() string { return e.msg }
func (e rateLimitErr) Unwrap() error { return sdk.ErrRateLimited }

func (p *Plugin) beginAttempt(r *http.Request, ik, uk string) (*attempt, error) {
	if d, first := p.ipLimit.reserve(ik); d > 0 {
		if first {
			p.h.Log().Warn("sign-in blocked", "kind", "network", "client", p.clientIP(r), "retry_after", d.Round(time.Second).String())
		}
		return nil, rateLimitErr{retryAfter: d, msg: "too many attempts, try again later"}
	}
	if d, first := p.userLimit.reserve(uk); d > 0 {
		p.ipLimit.refund(ik)
		if first {
			p.h.Log().Warn("sign-in blocked", "kind", "username", "retry_after", d.Round(time.Second).String())
		}
		return nil, rateLimitErr{retryAfter: d, msg: "too many attempts, try again later"}
	}
	if !p.inflight.enter(ik) {
		p.ipLimit.refund(ik)
		p.userLimit.refund(uk)
		return nil, rateLimitErr{retryAfter: time.Second, msg: "another sign-in from this network is still being checked"}
	}
	return &attempt{p: p, ik: ik, uk: uk}, nil
}

// begin answers 429 and returns nil when the attempt must not run.
//
// A block is logged once, when it first refuses somebody: the client address for
// a network block (what fail2ban needs) and no address and no username for a
// throttled username, which nobody in particular is to blame for.
func (p *Plugin) begin(w http.ResponseWriter, r *http.Request, ik, uk string) *attempt {
	att, err := p.beginAttempt(r, ik, uk)
	if err != nil {
		var rl rateLimitErr
		if errors.As(err, &rl) {
			if rl.retryAfter == time.Second {
				w.Header().Set("Retry-After", "1")
				writeErr(w, http.StatusTooManyRequests, rl.msg)
			} else {
				tooMany(w, rl.retryAfter)
			}
		} else {
			writeErr(w, http.StatusTooManyRequests, err.Error())
		}
		return nil
	}
	return att
}

// VerifyPassword implements sdk.PasswordVerifier using the rate-limited attempt pipeline.
func (p *Plugin) VerifyPassword(ctx context.Context, r *http.Request, userID int64, password string) error {
	var username, hash string
	if err := p.db.QueryRowContext(ctx,
		`SELECT username, password_hash FROM auth_users WHERE id = ? AND disabled = 0`, userID,
	).Scan(&username, &hash); err != nil {
		return fmt.Errorf("load user credentials: %w", err)
	}
	ik, uk := ipKey(p.clientIP(r)), userKey(username)
	att, err := p.beginAttempt(r, ik, uk)
	if err != nil {
		return err
	}
	defer att.finish()

	ok := false
	if len(password) <= maxPasswordLen {
		var verr error
		if ok, verr = verifyPassword(ctx, password, hash); verr != nil {
			if errors.Is(verr, errBusy) {
				return sdk.ErrTooBusy
			}
			return verr
		}
	}
	if !ok {
		att.failed()
		return sdk.ErrInvalidPassword
	}
	att.succeeded()
	return nil
}

func (a *attempt) failed()    { a.state = 1 }
func (a *attempt) succeeded() { a.state = 2 }

func (a *attempt) finish() {
	a.p.inflight.leave(a.ik)
	switch a.state {
	case 0:
		a.p.ipLimit.refund(a.ik)
		a.p.userLimit.refund(a.uk)
	case 2:
		a.p.ipLimit.refund(a.ik) // success is not a failure, but it does not forgive earlier ones
		a.p.userLimit.reset(a.uk)
	}
}
