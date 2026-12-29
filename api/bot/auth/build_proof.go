package auth

import (
	"context"

	"haruki-cloud/internal/core/buildpolicy"
	"haruki-cloud/internal/core/buildproof"
	"haruki-cloud/internal/core/secevent"
	"haruki-cloud/internal/middleware/secure"

	"github.com/gofiber/fiber/v3"
)

// BuildProofOptions is how logins of builds with a proof in the policy are
// checked.
type BuildProofOptions struct {
	// Modules runs the modules; nil has none, so every proof is unavailable.
	Modules *buildproof.Verifier
	// Reject refuses a login that fails a required proof. Otherwise it goes
	// through and only the alert tells.
	Reject bool
	// TamperedAlertLimit is how many bots of one build raise a proof_tampered
	// alert of their own in a day. More than a few at once are rather a fault of
	// the build than so many changed clients. It counts proof_flagged alerts too,
	// apart from the others.
	TamperedAlertLimit int
}

// buildProofUnchecked is the logged result of a build without a proof.
const buildProofUnchecked buildproof.Verdict = "off"

var proofKinds = map[buildproof.Verdict]secevent.Kind{
	buildproof.Missing:     secevent.KindProofMissing,
	buildproof.Invalid:     secevent.KindProofInvalid,
	buildproof.Tampered:    secevent.KindProofTampered,
	buildproof.Flagged:     secevent.KindProofFlagged,
	buildproof.Unavailable: secevent.KindProofUnavailable,
}

// checkBuildProof checks the build proof of a login whose credential is right.
// Before that the bot ID is only a claim, and a bad proof would be held against
// a bot that did not send it.
//
// The result goes to the log and the alerts only. No part of the response may
// tell it: whoever changes a client would learn what gave them away.
func (h *UserHandler) checkBuildProof(ctx context.Context, c fiber.Ctx, proof buildpolicy.Proof, payload AuthPayloadV3) (buildproof.Verdict, *authResponseError) {
	if !proof.Checked() {
		return buildProofUnchecked, nil
	}
	serverKey, _ := c.Locals(secure.LocalNoiseServerKey).([]byte)
	verdict, err := h.svc.buildProof.Modules.Verify(ctx, proof.ModuleSHA256, buildproof.Login{
		BotID: payload.BotID, Timestamp: payload.Timestamp, Nonce: payload.Nonce,
		ClientVersion: payload.ClientVersion, BuildID: payload.BuildID, Target: payload.Target,
		Method: payload.Method, Path: payload.Path, ServerKey: serverKey,
	}, payload.BuildProof)
	if err == nil {
		return verdict, nil
	}

	// A module that is out of order says nothing about the client, and a flagged
	// proof is a right one.
	failed := verdict != buildproof.Unavailable && verdict != buildproof.Flagged
	reject := failed && h.svc.buildProof.Reject && proof.Mode == buildpolicy.ProofRequire
	daily := &secevent.DailyAlert{Subject: payload.BotID}
	switch verdict {
	case buildproof.Unavailable:
		daily.Subject = payload.BuildID
	case buildproof.Tampered, buildproof.Flagged:
		daily.Group, daily.GroupLimit = payload.BuildID, h.svc.buildProof.TamperedAlertLimit
	}
	h.reportSecurity(ctx, secevent.Event{
		Kind: proofKinds[verdict], BotID: payload.BotID, BuildID: payload.BuildID, ClientVersion: payload.ClientVersion,
		SourceIP: c.IP(), Reason: err.Error(), Enforced: reject, Daily: daily,
	})
	if reject {
		return verdict, &authResponseError{status: fiber.StatusForbidden, message: ErrClientNotAuthorized}
	}
	return verdict, nil
}
