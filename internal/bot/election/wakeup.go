package election

import "sync"

// electionWakeups is the in-process wakeup bus of one Coordinator. Waiters of
// the same election (same state key) in this process subscribe while they
// poll the decide script; a local publish, a local decide that reaches a
// terminal outcome, and a local leave signal them so they re-run decide at
// once instead of at their next fallback poll. The bus only changes WHEN a
// waiter calls decide, never what decide does: candidates in other processes
// sharing the same Redis receive no signal and keep their fallback poll.
//
// Memory is bounded by the number of concurrent waiters: an entry exists only
// while at least one waiter is subscribed, and signaling a key nobody waits on
// is a no-op.
type electionWakeups struct {
	mu      sync.Mutex
	waiters map[string]*electionWakeup
}

type electionWakeup struct {
	// ch is closed (and replaced) on every signal, so each waiter observes a
	// signal that happens any time after it fetched the channel.
	ch   chan struct{}
	refs int
}

func newElectionWakeups() *electionWakeups {
	return &electionWakeups{waiters: make(map[string]*electionWakeup)}
}

// subscribe registers one waiter for key and returns its release function,
// which must be called exactly once.
func (w *electionWakeups) subscribe(key string) func() {
	if w == nil {
		return func() {}
	}
	w.mu.Lock()
	entry := w.waiters[key]
	if entry == nil {
		entry = &electionWakeup{ch: make(chan struct{})}
		w.waiters[key] = entry
	}
	entry.refs++
	w.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			w.mu.Lock()
			entry.refs--
			if entry.refs == 0 && w.waiters[key] == entry {
				delete(w.waiters, key)
			}
			w.mu.Unlock()
		})
	}
}

// signal returns the channel closed by the next notify of key. Fetch it
// BEFORE calling decide: a notify racing the decide then still wakes the
// waiter. A nil channel (no subscription) never fires.
func (w *electionWakeups) signal(key string) <-chan struct{} {
	if w == nil {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if entry := w.waiters[key]; entry != nil {
		return entry.ch
	}
	return nil
}

// notify wakes every waiter currently subscribed to key.
func (w *electionWakeups) notify(key string) {
	if w == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	entry := w.waiters[key]
	if entry == nil {
		return
	}
	close(entry.ch)
	entry.ch = make(chan struct{})
}
