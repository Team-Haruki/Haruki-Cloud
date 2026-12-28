package server

import (
	"context"
	"errors"
	"strings"

	botAuth "haruki-cloud/api/bot/auth"
	harukiConfig "haruki-cloud/config"
	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/buildproof"
	harukiLogger "haruki-cloud/utils/logger"
)

// initBuildProof builds the check of build proofs at login.
func initBuildProof(ctx context.Context, mainLogger *harukiLogger.Logger, policy *buildpolicy.Store) botAuth.BuildProofOptions {
	opts, err := buildProofOptions(ctx, harukiConfig.Cfg.HarukiBotDB)
	if err != nil {
		fatalStartup(mainLogger, err.Error())
	}
	loadProofModules(ctx, mainLogger, policy, opts.Modules)
	return opts
}

func buildProofOptions(ctx context.Context, cfg harukiConfig.HarukiBotDBConfig) (botAuth.BuildProofOptions, error) {
	opts := botAuth.BuildProofOptions{TamperedAlertLimit: cfg.BuildProofTamperedAlertLimit}
	switch strings.ToLower(strings.TrimSpace(cfg.BuildProofFailureAction)) {
	case "", "alert":
	case "reject":
		opts.Reject = true
	default:
		return opts, errors.New("invalid build_proof_failure_action; want alert or reject")
	}
	opts.Modules = buildproof.New(ctx, strings.TrimSpace(cfg.BuildProofModuleDir))
	return opts, nil
}

// loadProofModules loads what the current policy needs, so that a missing module
// is seen in the startup log. A later policy loads its modules at the first login.
func loadProofModules(ctx context.Context, mainLogger *harukiLogger.Logger, policy *buildpolicy.Store, modules *buildproof.Verifier) {
	doc, err := policy.Document()
	if err != nil {
		return
	}
	hashes := doc.ProofModules()
	if len(hashes) == 0 {
		return
	}
	ready := 0
	for _, hash := range hashes {
		if err := modules.Load(ctx, hash); err != nil {
			mainLogger.Warn("build proof module is not available; logins of its build are admitted without a check",
				"module_sha256", hash, "reason", err.Error())
			continue
		}
		ready++
	}
	mainLogger.Info("build proof modules loaded", "ready", ready, "needed", len(hashes))
}
