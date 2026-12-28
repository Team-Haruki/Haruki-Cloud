// Package identity provides shared user identity resolution across all modules
// (pjsk, chunithm, etc.). It maps (im_platform, im_user_id) to a haruki_user_id,
// automatically creating a new user record when one does not yet exist.
package identity

import (
	"context"
	"crypto/rand"
	"errors"
	"math/big"

	usersdb "haruki-cloud/database/users"
	"haruki-cloud/database/users/user"
	"haruki-cloud/internal/cluster"
	"haruki-cloud/internal/core/chatapp"
)

// Resolver resolves an IM identity to a haruki_user_id.
// It is safe for concurrent use and can be shared across modules.
type Resolver struct {
	db       *usersdb.Client
	readOnly bool
}

// NewResolver creates a new Resolver backed by the given users DB client.
func NewResolver(db *usersdb.Client) *Resolver {
	return &Resolver{db: db}
}

func (r *Resolver) SetReadOnly(readOnly bool) {
	if r == nil {
		return
	}
	r.readOnly = readOnly
}

// ResolveOrCreate returns the haruki_user_id for (platform, userID).
// If no matching record exists, a new user is inserted with a generated
// 6-digit ID and the resolved ID is returned.
//
// Inside an official-bot request (chatapp.Scope) an identity of another app is
// refused with a user error, before anything is read or created.
func (r *Resolver) ResolveOrCreate(ctx context.Context, platform, userID string) (int, error) {
	u, err := r.ResolveOrCreateUser(ctx, platform, userID)
	if err != nil {
		return 0, err
	}
	return u.ID, nil
}

// ResolveOrCreateUser is ResolveOrCreate returning the whole users row, so a
// caller that also needs the ban fields reads the row once.
func (r *Resolver) ResolveOrCreateUser(ctx context.Context, platform, userID string) (*usersdb.User, error) {
	if err := chatapp.CheckIdentity(ctx, platform, userID); err != nil {
		return nil, err
	}
	existing, err := r.lookup(ctx, platform, userID)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	if err := cluster.EnsureWritable(r.readOnly); err != nil {
		return nil, err
	}

	// User not found — generate a random 6-digit ID and create a record.
	// A constraint error has two causes: a concurrent request created the
	// same (platform, user_id) first, or the random primary key collided.
	// Re-read the natural key to tell them apart; only a genuine ID collision
	// retries with a new ID.
	for range maxCreateAttempts {
		id, err := generateUserID()
		if err != nil {
			return nil, err
		}
		created, err := r.db.User.Create().
			SetID(id).
			SetPlatform(platform).
			SetUserID(userID).
			Save(ctx)
		if err == nil {
			return created, nil
		}
		if !usersdb.IsConstraintError(err) {
			return nil, err
		}
		existing, lookupErr := r.lookup(ctx, platform, userID)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if existing != nil {
			return existing, nil
		}
	}

	return nil, errors.New("identity: failed to generate a unique user ID after retries")
}

// maxCreateAttempts bounds random-ID retries on primary-key collisions.
const maxCreateAttempts = 5

// lookup reads the user row by its natural key. The row is nil (with a nil
// error) when none exists yet.
func (r *Resolver) lookup(ctx context.Context, platform, userID string) (*usersdb.User, error) {
	u, err := r.db.User.Query().
		Where(user.Platform(platform), user.UserID(userID)).
		Only(ctx)
	if err == nil {
		return u, nil
	}
	if usersdb.IsNotFound(err) {
		return nil, nil
	}
	return nil, err
}

// generateUserID returns a cryptographically random integer in [100000, 999999].
func generateUserID() (int, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(900000))
	if err != nil {
		return 0, err
	}
	return int(n.Int64()) + 100000, nil
}
