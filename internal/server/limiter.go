package server

import (
	"sync"
	"time"
)

type createLimiter struct {
	mu           sync.Mutex
	now          func() time.Time
	perIPLimit   int
	perIPWindow  time.Duration
	globalLimit  int
	globalWindow time.Duration

	global []time.Time
	byIP   map[string][]time.Time // HMAC-hashed normalized IP -> timestamps
}

func newCreateLimiter(perIPLimit int, perIPWindow time.Duration, globalLimit int, globalWindow time.Duration) *createLimiter {
	return &createLimiter{
		now:          time.Now,
		perIPLimit:   perIPLimit,
		perIPWindow:  perIPWindow,
		globalLimit:  globalLimit,
		globalWindow: globalWindow,
		byIP:         make(map[string][]time.Time),
	}
}

func (l *createLimiter) take(ipHash string) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	l.prune(now)

	var wait time.Duration
	if l.globalLimit > 0 && len(l.global) >= l.globalLimit {
		if w := l.global[0].Add(l.globalWindow).Sub(now); w > wait {
			wait = w
		}
	}
	if l.perIPLimit > 0 && len(l.byIP[ipHash]) >= l.perIPLimit {
		if w := l.byIP[ipHash][0].Add(l.perIPWindow).Sub(now); w > wait {
			wait = w
		}
	}

	if wait > 0 {
		return wait, false
	}

	if l.globalLimit > 0 {
		l.global = append(l.global, now)
	}
	if l.perIPLimit > 0 {
		l.byIP[ipHash] = append(l.byIP[ipHash], now)
	}
	return 0, true
}

func (l *createLimiter) prune(now time.Time) {
	l.global = pruneTimestamps(l.global, now.Add(-l.globalWindow))
	cutoff := now.Add(-l.perIPWindow)
	for ipHash, hits := range l.byIP {
		pruned := pruneTimestamps(hits, cutoff)
		if len(pruned) == 0 {
			delete(l.byIP, ipHash)
		} else {
			l.byIP[ipHash] = pruned
		}
	}
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	i := 0
	for i < len(ts) && !ts[i].After(cutoff) {
		i++
	}
	if i == 0 {
		return ts
	}
	return append(ts[:0], ts[i:]...)
}
