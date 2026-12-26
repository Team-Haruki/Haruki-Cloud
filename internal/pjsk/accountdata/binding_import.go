package accountdata

import (
	"context"
	"errors"
	"slices"
	"strings"

	pjskdb "haruki-cloud/database/pjsk"
	"haruki-cloud/database/pjsk/userbinding"
	renderregion "haruki-cloud/internal/pjsk/region"
	sekaiapi "haruki-cloud/internal/pjsk/sekai"
	"haruki-cloud/utils/usererror"
)

// maxImportedBindings bounds the bindings one import creates.
const maxImportedBindings = 20

// ImportResult is the outcome of ImportConfirmed.
type ImportResult struct {
	// Eligible counts the accounts the identity confirmed, already bound ones
	// included.
	Eligible int
	// Added counts the new bindings.
	Added int
	// Banned counts accounts skipped because they are banned in Cloud.
	Banned int
	// Truncated reports that more accounts were left than one import takes.
	Truncated bool
}

// ImportConfirmed binds the game accounts the Toolbox lists for the identity
// and the identity itself confirmed (UserGameBinding.ConfirmedByIdentity). It
// only adds: an existing binding is at most marked verified, and nothing is
// unbound or made default over an existing default.
//
// The Toolbox verified region and UID, so the accounts are not looked up in the
// game. A banned account is skipped without counting as an attempt to bind it,
// because the user did not name it.
func (s *BindingService) ImportConfirmed(ctx context.Context, platform, platformUserID string) (ImportResult, error) {
	ctx, done := beginAccountWrite(ctx)
	defer done()
	if err := s.requireReady(platform, platformUserID); err != nil {
		return ImportResult{}, err
	}
	if err := s.requireWritable(); err != nil {
		return ImportResult{}, err
	}
	records, err := s.toolboxBindings(ctx, platform, platformUserID)
	if err != nil {
		return ImportResult{}, err
	}
	accounts := importableAccounts(records)
	if len(accounts) == 0 {
		return ImportResult{}, nil
	}
	harukiUserID, err := s.identity.ResolveOrCreate(ctx, platform, platformUserID)
	if err != nil {
		return ImportResult{}, err
	}
	result, err := s.importAccounts(ctx, harukiUserID, accounts)
	if pjskdb.IsConstraintError(err) {
		// Another request bound one of the accounts meanwhile; now it is found.
		result, err = s.importAccounts(ctx, harukiUserID, accounts)
	}
	return result, err
}

// toolboxBindings lists the accounts the Toolbox lets the identity verify.
func (s *BindingService) toolboxBindings(ctx context.Context, platform, platformUserID string) ([]sekaiapi.UserGameBinding, error) {
	if s.fastVerifier == nil {
		return nil, usererror.Misconfigured(errors.New("pjsk: fast verification provider is not configured"))
	}
	if contextual, ok := s.fastVerifier.(contextFastVerificationProvider); ok {
		return contextual.GetToolboxUserFastVerificationGameAccountBindingsContext(ctx, platform, platformUserID)
	}
	return s.fastVerifier.GetToolboxUserFastVerificationGameAccountBindings(platform, platformUserID)
}

// importableAccounts keeps the confirmed accounts of known regions, once each,
// with the Toolbox defaults first: the first account bound becomes the default
// of a user who has none.
func importableAccounts(records []sekaiapi.UserGameBinding) []sekaiapi.UserGameBinding {
	var defaults, others []sekaiapi.UserGameBinding
	seen := make(map[string]struct{}, len(records))
	for _, record := range records {
		region := renderregion.Normalize(record.Server)
		uid := strings.TrimSpace(record.GameUserID)
		if !record.ConfirmedByIdentity() || !slices.Contains(AllBindingServers, region) || !isNumericUID(uid) {
			continue
		}
		record.Server, record.GameUserID = region.String(), uid
		key := record.Server + "/" + uid
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		if record.IsDefault {
			defaults = append(defaults, record)
		} else {
			others = append(others, record)
		}
	}
	return append(defaults, others...)
}

func (s *BindingService) importAccounts(ctx context.Context, harukiUserID int, accounts []sekaiapi.UserGameBinding) (ImportResult, error) {
	tx, err := s.pjskDB.Tx(ctx)
	if err != nil {
		return ImportResult{}, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()
	result := ImportResult{Eligible: len(accounts)}
	for _, account := range accounts {
		if err := importAccountTx(ctx, tx, harukiUserID, account, &result); err != nil {
			return ImportResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return ImportResult{}, err
	}
	tx = nil
	return result, nil
}

func importAccountTx(ctx context.Context, tx *pjskdb.Tx, harukiUserID int, record sekaiapi.UserGameBinding, result *ImportResult) error {
	account, err := getOrCreateGameAccountTx(ctx, tx, record.Server, record.GameUserID)
	if err != nil {
		return err
	}
	existing, err := tx.UserBinding.Query().
		Where(userbinding.HarukiUserID(harukiUserID), userbinding.GameAccountIDEQ(account.ID)).
		Only(ctx)
	switch {
	case err == nil:
		if existing.Verified {
			return nil
		}
		return tx.UserBinding.UpdateOneID(existing.ID).SetVerified(true).Exec(ctx)
	case !pjskdb.IsNotFound(err):
		return err
	case account.IsBanned:
		result.Banned++
		return nil
	case result.Added >= maxImportedBindings:
		result.Truncated = true
		return nil
	}
	displayOrder, err := nextBindingDisplayOrderTx(ctx, tx, harukiUserID)
	if err != nil {
		return err
	}
	binding, err := createBindingVisibility(tx.UserBinding.Create().
		SetHarukiUserID(harukiUserID).
		SetGameAccountID(account.ID).
		SetVerified(true).
		SetDisplayOrder(displayOrder), NewBindingVisibility).
		Save(ctx)
	if err != nil {
		return err
	}
	for _, scope := range []string{GlobalDefaultBindingScope, record.Server} {
		if _, err := ensureDefaultBindingTx(ctx, tx, harukiUserID, scope, binding.ID); err != nil {
			return err
		}
	}
	result.Added++
	return nil
}
