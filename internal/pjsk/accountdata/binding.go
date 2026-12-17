// Package accountdata provides PJSK-specific data access helpers, including
// resolving a user's active game account binding from their haruki_user_id.
package accountdata

import (
	"errors"

	"haruki-cloud/internal/pjsk/drawing"
)

// ErrNoBinding is returned when no PJSK game account is bound for the
// given (haruki_user_id, server) pair.
var ErrNoBinding = errors.New("pjsk: no binding found for user on this server")

// ResolvedBinding holds the result of a successful binding lookup.
type ResolvedBinding struct {
	BindingID  int
	PJSKUserID string
	Server     string
	// Visibility is the owner's per-exposure settings (UID, ranking,
	// profile, arrest).
	Visibility     Visibility
	SuiteVisible   bool
	MySekaiVisible bool
	Verified       bool
	Bg             *drawing.ProfileBgSettings
}

func cloneProfileBGSettings(bg *drawing.ProfileBgSettings) *drawing.ProfileBgSettings {
	if bg == nil {
		return nil
	}
	cloned := *bg
	if bg.ImgPath != nil {
		path := *bg.ImgPath
		cloned.ImgPath = &path
	}
	return &cloned
}
