package accountdata

import (
	"context"
	"errors"

	pjskdb "haruki-cloud/database/pjsk"
	"haruki-cloud/database/pjsk/userpreference"
	pjskschema "haruki-cloud/ent/pjsk/schema"
)

// ErrUserSettingsNotFound is returned when no UserSettings row exists for the user.
var ErrUserSettingsNotFound = errors.New("pjsk: user settings not found")

// UserSettingsStore reads per-user settings from the pjsk database. It lets
// callers depend on a settings reader instead of the raw ent client.
type UserSettingsStore struct {
	db *pjskdb.Client
}

// NewUserSettingsStore returns a store over db. A nil db yields a store whose
// reads fail with the "client is not configured" error.
func NewUserSettingsStore(db *pjskdb.Client) *UserSettingsStore {
	return &UserSettingsStore{db: db}
}

// Get has the semantics of GetUserSettings. A nil store behaves like a nil db.
// Inside a request account scope (WithRequestAccounts) the row is read once
// per request; the result is always the caller's own copy.
func (s *UserSettingsStore) Get(ctx context.Context, harukiUserID int) (*pjskschema.UserSettings, error) {
	if s == nil {
		return GetUserSettings(ctx, nil, harukiUserID)
	}
	return requestUserSettings(ctx, s.db, harukiUserID)
}

// GetUserSettings returns the UserSettings JSONB for the given haruki user.
// Returns ErrUserSettingsNotFound when no row exists yet.
func GetUserSettings(ctx context.Context, db *pjskdb.Client, harukiUserID int) (*pjskschema.UserSettings, error) {
	if db == nil {
		return nil, errors.New("pjsk: client is not configured")
	}
	if harukiUserID <= 0 {
		return nil, errors.New("pjsk: invalid haruki_user_id")
	}

	row, err := db.UserPreference.
		Query().
		Where(userpreference.HarukiUserIDEQ(harukiUserID)).
		Only(ctx)
	if err != nil {
		if pjskdb.IsNotFound(err) {
			return nil, ErrUserSettingsNotFound
		}
		return nil, err
	}
	if row.Settings == nil {
		return &pjskschema.UserSettings{}, nil
	}
	return row.Settings, nil
}

// UpsertUserSettings writes settings for a user, creating the preference row
// if it does not yet exist.
func UpsertUserSettings(ctx context.Context, db *pjskdb.Client, harukiUserID int, settings *pjskschema.UserSettings) error {
	if db == nil {
		return errors.New("pjsk: client is not configured")
	}
	if harukiUserID <= 0 {
		return errors.New("pjsk: invalid haruki_user_id")
	}
	if settings == nil {
		return nil
	}
	defer invalidateRequestAccounts(ctx)

	existing, err := db.UserPreference.
		Query().
		Where(userpreference.HarukiUserIDEQ(harukiUserID)).
		Only(ctx)
	if err != nil {
		if !pjskdb.IsNotFound(err) {
			return err
		}
		_, err = db.UserPreference.
			Create().
			SetHarukiUserID(harukiUserID).
			SetSettings(settings).
			Save(ctx)
		return err
	}
	_, err = db.UserPreference.
		UpdateOneID(existing.ID).
		SetSettings(settings).
		Save(ctx)
	return err
}

// IncrNoncompliantBGCount increments the user-level BG noncompliance counter by 1
// and returns the new count. Missing rows are treated as count=0.
func IncrNoncompliantBGCount(ctx context.Context, db *pjskdb.Client, harukiUserID int) (int, error) {
	if db == nil {
		return 0, errors.New("pjsk: client is not configured")
	}
	if harukiUserID <= 0 {
		return 0, errors.New("pjsk: invalid haruki_user_id")
	}

	defer invalidateRequestAccounts(ctx)
	settings := &pjskschema.UserSettings{}
	if existing, err := GetUserSettings(ctx, db, harukiUserID); err == nil && existing != nil {
		settings = existing
	}

	settings.NoncompliantBGCount++
	newCount := settings.NoncompliantBGCount
	if upsertErr := UpsertUserSettings(ctx, db, harukiUserID, settings); upsertErr != nil {
		return newCount, upsertErr
	}
	return newCount, nil
}

func (s *BindingService) GetUserSettings(ctx context.Context, platform, platformUserID string) (*pjskschema.UserSettings, int, error) {
	if s == nil || s.pjskDB == nil || s.identity == nil {
		return nil, 0, ErrBindingServiceUnavailable
	}
	harukiUserID, err := s.identity.ResolveOrCreate(ctx, platform, platformUserID)
	if err != nil {
		return nil, 0, err
	}
	settings, err := GetUserSettings(ctx, s.pjskDB, harukiUserID)
	if err != nil {
		return nil, harukiUserID, err
	}
	return settings, harukiUserID, nil
}

func (s *BindingService) UpsertUserSettings(ctx context.Context, platform, platformUserID string, settings *pjskschema.UserSettings) (int, error) {
	ctx, done := beginAccountWrite(ctx)
	defer done()
	if s == nil || s.pjskDB == nil || s.identity == nil {
		return 0, ErrBindingServiceUnavailable
	}
	if err := s.requireWritable(); err != nil {
		return 0, err
	}
	harukiUserID, err := s.identity.ResolveOrCreate(ctx, platform, platformUserID)
	if err != nil {
		return 0, err
	}
	return harukiUserID, UpsertUserSettings(ctx, s.pjskDB, harukiUserID, settings)
}
