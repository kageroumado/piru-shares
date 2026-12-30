package shares

import (
	"context"
	"math"
	"sync"
	"time"
)

// Clock is the server's source of time; tests replace it to drive expiry.
type Clock interface {
	Now() time.Time
}

// SystemClock reads the wall clock.
type SystemClock struct{}

// Now returns time.Now().
func (SystemClock) Now() time.Time { return time.Now() }

// limiter is a token bucket per key, held in memory only: a burst of burst tokens, refilled at
// rate tokens per minute.
type limiter struct {
	clock Clock
	burst float64
	rate  float64 // tokens per minute

	mu      sync.Mutex
	buckets map[string]*bucket
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(clock Clock, burst int, perMinute float64) *limiter {
	return &limiter{clock: clock, burst: float64(burst), rate: perMinute, buckets: map[string]*bucket{}}
}

// allow spends one token for key. When none is left it reports false and how long until one is.
func (l *limiter) allow(key string) (bool, time.Duration) {
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[key]
	if b == nil {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	if elapsed := now.Sub(b.last); elapsed > 0 {
		b.tokens = min(l.burst, b.tokens+elapsed.Minutes()*l.rate)
	}
	b.last = now
	if b.tokens < 1 {
		if l.rate <= 0 {
			return false, time.Hour
		}
		return false, time.Duration((1 - b.tokens) / l.rate * float64(time.Minute))
	}
	b.tokens--
	return true, 0
}

// sweep drops buckets that have refilled completely, which behave exactly like absent ones.
func (l *limiter) sweep() {
	now := l.clock.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, b := range l.buckets {
		if b.tokens+now.Sub(b.last).Minutes()*l.rate >= l.burst {
			delete(l.buckets, k)
		}
	}
}

func (l *limiter) size() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

// ipKeys are the rate-limit keys of one caller: narrow is the IPv4 address or the IPv6 /48,
// wide its network, the IPv4 /24 or the IPv6 /40. A provider that hands each customer an
// address or a /48 cannot multiply a narrow budget past what the network allows.
type ipKeys struct{ narrow, wide string }

// ipLimiter applies one budget to the narrow key and wideFactor times it to the wide key.
type ipLimiter struct{ narrow, wide *limiter }

// wideFactor is how many narrow budgets one network gets.
const wideFactor = 4

func newIPLimiter(clock Clock, burst int, perMinute float64) ipLimiter {
	return ipLimiter{
		narrow: newLimiter(clock, burst, perMinute),
		wide:   newLimiter(clock, burst*wideFactor, perMinute*wideFactor),
	}
}

func (l ipLimiter) allow(k ipKeys) (bool, time.Duration) {
	if ok, wait := l.narrow.allow(k.narrow); !ok {
		return false, wait
	}
	return l.wide.allow(k.wide)
}

func (l ipLimiter) sweep() {
	l.narrow.sweep()
	l.wide.sweep()
}

func (l ipLimiter) size() int { return l.narrow.size() + l.wide.size() }

// dailyBudget is a per-caller budget per UTC day, in memory only (a restart starts the day's
// count again). It counts whatever its user charges: creates, or stored bytes. The wide key gets
// wideFactor times the narrow budget.
type dailyBudget struct {
	clock Clock
	limit int64

	mu   sync.Mutex
	day  int64
	used map[string]int64
}

func newDailyBudget(clock Clock, limit int64) *dailyBudget {
	return &dailyBudget{clock: clock, limit: limit, used: map[string]int64{}}
}

// take charges n to k if both its keys have room. When they do not, it reports false and how
// long until the day turns.
func (d *dailyBudget) take(k ipKeys, n int64) (bool, time.Duration) {
	now := d.clock.Now().UTC()
	d.mu.Lock()
	defer d.mu.Unlock()
	if day := now.Unix() / 86400; day != d.day {
		d.day = day
		clear(d.used)
	}
	if d.used[k.narrow]+n > d.limit || d.used[k.wide]+n > d.limit*wideFactor {
		return false, time.Duration(86400-now.Unix()%86400) * time.Second
	}
	if n > 0 {
		d.used[k.narrow] += n
		d.used[k.wide] += n
	}
	return true, 0
}

// give returns n charged by take for a request that stored nothing. A charge from a day that
// has since turned is already forgotten.
func (d *dailyBudget) give(k ipKeys, n int64) {
	day := d.clock.Now().UTC().Unix() / 86400
	d.mu.Lock()
	defer d.mu.Unlock()
	if day != d.day {
		return
	}
	for _, key := range []string{k.narrow, k.wide} {
		if d.used[key] -= n; d.used[key] <= 0 {
			delete(d.used, key)
		}
	}
}

func (d *dailyBudget) size() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.used)
}

// retryAfter is a wait as a Retry-After value: whole seconds, rounded up, at least one.
func retryAfter(wait time.Duration) int64 {
	return max(1, int64(math.Ceil(wait.Seconds())))
}

// slots bounds a scarce resource: total units held at once in all (a holder takes a weight of
// them: 1 for a slot, a body's length for upload bytes), and per key what each slotCap allows.
// Waiters are served in arrival order, except that one blocked by its own keys' caps lets those
// behind it pass.
type slots struct {
	total int64

	mu    sync.Mutex
	held  int64
	keys  map[string]int64
	queue []*slotWaiter
}

// slotCap is one key a caller is counted under and the most holders that key may have.
type slotCap struct {
	key string
	cap int64
}

type slotWaiter struct {
	weight int64
	keys   []slotCap
	ready  chan func()
}

func newSlots(total int64) *slots {
	return &slots{total: total, keys: map[string]int64{}}
}

// maxQueuedPerKey is how many waiters one key (an address, a network) may have queued at once;
// past it acquire fails at once.
const maxQueuedPerKey = 4

// acquire waits up to wait for weight units, or until ctx ends.
func (s *slots) acquire(ctx context.Context, wait time.Duration, weight int64, keys ...slotCap) (func(), bool) {
	w := &slotWaiter{weight: weight, keys: keys, ready: make(chan func(), 1)}
	s.mu.Lock()
	if s.queuedLocked(keys) >= maxQueuedPerKey {
		s.mu.Unlock()
		return nil, false
	}
	s.queue = append(s.queue, w)
	s.dispatchLocked()
	s.mu.Unlock()
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case release := <-w.ready:
		return release, true
	case <-t.C:
	case <-ctx.Done():
	}
	s.mu.Lock()
	for i, q := range s.queue {
		if q == w {
			s.queue = append(s.queue[:i], s.queue[i+1:]...)
			// Waiters behind this one may fit now that it has left.
			s.dispatchLocked()
			s.mu.Unlock()
			return nil, false
		}
	}
	s.mu.Unlock()
	// Granted as the wait ended.
	return <-w.ready, true
}

// queuedLocked is the most waiters any of keys already has queued.
func (s *slots) queuedLocked(keys []slotCap) int {
	most := 0
	for _, k := range keys {
		n := 0
		for _, q := range s.queue {
			for _, qk := range q.keys {
				if qk.key == k.key {
					n++
				}
			}
		}
		most = max(most, n)
	}
	return most
}

// capsAllowLocked reports whether every key of a new holder is under its cap.
func (s *slots) capsAllowLocked(keys []slotCap) bool {
	for _, k := range keys {
		if s.keys[k.key] >= k.cap {
			return false
		}
	}
	return true
}

// dispatchLocked grants waiters in order. One blocked by its own caps is passed over; one
// blocked only by the pool's total stops the rest, so a large body is not starved by smaller
// ones arriving after it.
func (s *slots) dispatchLocked() {
	for i := 0; i < len(s.queue); {
		w := s.queue[i]
		if !s.capsAllowLocked(w.keys) {
			i++
			continue
		}
		if s.held+w.weight > s.total {
			return
		}
		s.queue = append(s.queue[:i], s.queue[i+1:]...)
		w.ready <- s.grantLocked(w.weight, w.keys)
	}
}

func (s *slots) grantLocked(weight int64, keys []slotCap) func() {
	s.held += weight
	for _, k := range keys {
		s.keys[k.key]++
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.held -= weight
			for _, k := range keys {
				if s.keys[k.key]--; s.keys[k.key] <= 0 {
					delete(s.keys, k.key)
				}
			}
			s.dispatchLocked()
		})
	}
}

// holding is the units held now.
func (s *slots) holding() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.held
}
