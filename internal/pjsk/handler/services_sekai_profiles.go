package handler

import (
	"context"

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
// profile card, arrest, MySekai) use it.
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
	if f == nil || f.client == nil {
		return nil, sekaiapi.ErrClientNotConfigured
	}
	return f.cache.GetUserProfile(ctx, f.client, region, userID, sekaiapi.WithSoftDeadline(f.cache.SoftDeadline()))
}

// sekaiProfilePrefetch is a fetch started ahead of the step that consumes
// it, so it overlaps another upstream fetch.
type sekaiProfilePrefetch struct {
	done chan struct{}
	resp *sekaiapi.GetAnotherProfileResponse
	err  error
}

// prefetch starts fetch in the background.
func (f *sekaiProfileFetcher) prefetch(ctx context.Context, region, userID string) *sekaiProfilePrefetch {
	prefetch := &sekaiProfilePrefetch{done: make(chan struct{})}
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
