package handler

import (
	"context"
	"time"

	sekaiapi "haruki-cloud/internal/pjsk/sekai"
)

// sekaiProfileFetcher reads public SekaiAPI profiles through the shared
// profile cache. Both fields are nil-receiver safe: a nil client fails with
// sekaiapi.ErrClientNotConfigured and a nil cache fetches directly. A nil
// *sekaiProfileFetcher behaves like one without a client.
type sekaiProfileFetcher struct {
	client *sekaiapi.HarukiSekaiAPIClient
	cache  *sekaiapi.ProfileCache
}

// fetch reads the public profile of userID in region, waiting for an
// uncached profile as long as the fetch takes. Callers that show the
// profile itself and have nothing to fall back to (/profile, the custom
// profile card, arrest) use it. MySekai starts it with prefetch and decides
// there how long to wait.
func (f *sekaiProfileFetcher) fetch(ctx context.Context, region, userID string) (*sekaiapi.GetAnotherProfileResponse, error) {
	if f == nil || f.client == nil {
		return nil, sekaiapi.ErrClientNotConfigured
	}
	return f.cache.GetUserProfile(ctx, f.client, region, userID)
}

// fetchWithFallback is fetch for callers that fall back to the suite
// snapshot when the profile is missing: an uncached profile is waited for
// at most the cache's soft deadline, after which it fails with
// sekaiapi.ErrProfileSoftTimeout while the shared fetch fills the cache in
// the background.
func (f *sekaiProfileFetcher) fetchWithFallback(ctx context.Context, region, userID string) (*sekaiapi.GetAnotherProfileResponse, error) {
	return f.fetchWait(ctx, region, userID, profileWait{})
}

// profileSiblingGrace is how long a profile lookup running alongside the
// suite snapshot still waits after the snapshot is done.
const profileSiblingGrace = 200 * time.Millisecond

// profileWait picks how long a profile lookup waits for an uncached
// profile. The zero value is fetchWithFallback's soft deadline.
type profileWait struct {
	// full waits as long as the fetch takes, like fetch. Callers that need
	// what only the live profile has (the current deck) set it.
	full bool
	// sibling, when set, is closed once the fetch running concurrently with
	// this lookup (the suite snapshot) is done. The soft deadline then also
	// waits for it plus profileSiblingGrace: the caller waits for the
	// snapshot anyway, so giving up earlier saves nothing.
	sibling <-chan struct{}
}

// fetchWait is fetch or fetchWithFallback as wait picks.
func (f *sekaiProfileFetcher) fetchWait(ctx context.Context, region, userID string, wait profileWait) (*sekaiapi.GetAnotherProfileResponse, error) {
	if f == nil || f.client == nil {
		return nil, sekaiapi.ErrClientNotConfigured
	}
	if wait.full {
		return f.cache.GetUserProfile(ctx, f.client, region, userID)
	}
	opts := []sekaiapi.ProfileLookupOption{sekaiapi.WithSoftDeadline(f.cache.SoftDeadline())}
	if wait.sibling != nil {
		opts = append(opts, sekaiapi.WithSoftDeadlineAfterSibling(wait.sibling, profileSiblingGrace))
	}
	return f.cache.GetUserProfile(ctx, f.client, region, userID, opts...)
}

// sekaiProfilePrefetch is a fetch started ahead of the step that consumes
// it, so it overlaps another upstream fetch.
type sekaiProfilePrefetch struct {
	startedAt time.Time
	cancel    context.CancelFunc
	done      chan struct{}
	resp      *sekaiapi.GetAnotherProfileResponse
	err       error
}

// softDeadline is how long callers with a fallback wait for a profile; 0
// means as long as the fetch takes.
func (f *sekaiProfileFetcher) softDeadline() time.Duration {
	if f == nil {
		return 0
	}
	return f.cache.SoftDeadline()
}

// prefetch starts fetch in the background. The caller must release it.
func (f *sekaiProfileFetcher) prefetch(ctx context.Context, region, userID string) *sekaiProfilePrefetch {
	ctx, cancel := context.WithCancel(ctx)
	prefetch := &sekaiProfilePrefetch{startedAt: time.Now(), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(prefetch.done)
		prefetch.resp, prefetch.err = f.fetch(ctx, region, userID)
	}()
	return prefetch
}

// wait blocks until the fetch finishes. It is safe to call more than once.
func (p *sekaiProfilePrefetch) wait() (*sekaiapi.GetAnotherProfileResponse, error) {
	<-p.done
	return p.resp, p.err
}

// doneWithin waits for the fetch until d after its start and reports whether
// it finished; d <= 0 waits as long as the fetch takes. A nil prefetch is
// done.
func (p *sekaiProfilePrefetch) doneWithin(d time.Duration) bool {
	if p == nil {
		return true
	}
	if d <= 0 {
		<-p.done
		return true
	}
	timer := time.NewTimer(time.Until(p.startedAt.Add(d)))
	defer timer.Stop()
	select {
	case <-p.done:
		return true
	case <-timer.C:
		return p.finished()
	}
}

// finished reports whether the fetch is over, without waiting.
func (p *sekaiProfilePrefetch) finished() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// release stops waiting for the fetch and returns once its goroutine is
// done. A fetch shared through the profile cache goes on and fills the cache
// for the next command.
func (p *sekaiProfilePrefetch) release() {
	p.cancel()
	<-p.done
}
