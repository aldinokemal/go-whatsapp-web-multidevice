package web

import (
	"errors"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/auth"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/signin"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/store"
	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
)

// challengeTTL is how long a code stays good: short enough for "typed while
// watching a screen, not clicked later from a notification" - shorter than
// login_tokens' 15-minute window, since this is read off a phone and typed
// back in right away.
const challengeTTL = 5 * time.Minute

// Sending is rate-limited per destination phone (OwnershipChallengeLimiter,
// mainly for tests) and globally, the same two-tier shape signin.Handler
// already uses to defend the WhatsApp-based sign-in flow against the same
// abuse: a trusted-but-bounded caller (a provisioning-scoped key) can name an
// arbitrary destination phone. 3 codes per 15 minutes is plenty for a real
// retry or two without leaving the window open to a flood against one
// number; 20 a minute globally mirrors signin's own default global cap.
const (
	challengeSendMaxPerPhone = 3
	challengeSendWindow      = 15 * time.Minute
	challengeSendGlobalMax   = 20
	challengeSendGlobalWin   = time.Minute
)

const challengeGlobalKey = "*"

// challengeNotRequestableMessage is the ONE message request-challenge ever
// gives for "nothing will be sent for that number", whatever the real reason
// is (no account at all, or an account a provisioning-scoped caller may not
// touch) - see the discipline note at its two call sites in
// refuseChallengeNotRequestable.
const challengeNotRequestableMessage = "This number can't be used to request a challenge."

// refuseChallengeNotRequestable is the one place both of request-challenge's
// "nothing to send here" refusals come from, so they can never drift apart
// into two different strings.
func refuseChallengeNotRequestable(c fiber.Ctx) error {
	return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
		"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR",
		"message": challengeNotRequestableMessage,
	})
}

// MountOwnershipChallenge registers the two routes that let a caller who
// already holds a provisioning-scoped key or a superadmin's own key prove -
// by WhatsApp code sent from the service number - that whoever is asking
// actually controls a phone that already has an account, and get back that
// EXISTING account's real user_id/api_key on success. Never a new account,
// never a mutation beyond ordinary audit bookkeeping and (on success) a
// freshly minted API key.
//
// Mounted exactly like MountAdminAPI: reachable by a provisioning-scoped key
// or a superadmin's own key, nobody else, and registered at the same place
// in multiuser/runtime.go's Install - right after MountAdminAPI, before
// RefuseProvisioningScope, which is what actually stops a provisioning-scoped
// key from reaching anything registered after it.
//
// POST /admin/api/users/challenge takes {"phone": "+..."} and, only when
// that number already has an account (never for the ordinary create_user
// case - nothing to reclaim), sends it a 6-digit code over WhatsApp and
// returns a challenge_id to pass to verify. This never fires on its own: it
// is the caller's own explicit, separate call, never a side effect of
// POST /admin/api/users.
//
// POST /admin/api/users/challenge/verify takes {"challenge_id": "...",
// "code": "..."} and, on a correct code, re-checks the account is still
// active (it may have been disabled or deleted between send and verify),
// mints a fresh API key for it, and returns the same {user_id, phone,
// api_key} shape a fresh create_user already returns.
func MountOwnershipChallenge(app *fiber.App, d Deps) {
	phoneLimiter := d.OwnershipChallengeLimiter
	if phoneLimiter == nil {
		phoneLimiter = signin.NewLimiter(challengeSendMaxPerPhone, challengeSendWindow)
	}
	globalLimiter := signin.NewLimiter(challengeSendGlobalMax, challengeSendGlobalWin)

	app.Post("/admin/api/users/challenge", func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		scope, _ := auth.KeyScopeFrom(c.Context())
		if scope != store.ScopeProvisioning && d.CheckSuperadmin(caller) != nil {
			return forbiddenAdminAPI(c)
		}

		var body struct {
			Phone string `json:"phone"`
		}
		if err := c.Bind().JSON(&body); err != nil || strings.TrimSpace(body.Phone) == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR", "message": `send {"phone": "+..."}`,
			})
		}
		phone, err := store.NormalizePhone(body.Phone)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR",
				"message": "Enter a full number with its country code, like +27 82 555 0100.",
			})
		}

		// Review Focus 3: refuse outright for a number with no existing
		// account - this is the ordinary create_user case, and there is
		// nothing here to reclaim. Never silently create, never text it.
		//
		// Security: this refusal and the privileged-account refusal just
		// below it MUST carry the identical message (challengeNotRequestable),
		// never two different strings for "doesn't exist" versus "exists but
		// is privileged" - this check runs BEFORE the rate limiter and sends
		// no code either way, so a provisioning-scoped caller could otherwise
		// silently probe arbitrary phone numbers, learning which ones are
		// superadmin or company-admin accounts purely from the message text,
		// with no code ever sent and no rate limit ever touched. Task 1's own
		// VerifyOwnershipChallenge doc comment states the same discipline for
		// the same reason: "the caller cannot and must not distinguish"
		// between different reasons a request is refused.
		u, err := d.Store.UserByPhone(c.Context(), phone)
		if errors.Is(err, store.ErrNotFound) {
			return refuseChallengeNotRequestable(c)
		} else if err != nil {
			return err
		}
		if provisioningMayNotReclaim(d, scope, u) {
			return refuseChallengeNotRequestable(c)
		}

		now := timeNow()
		if !phoneLimiter.Allow(phone, now) || !globalLimiter.Allow(challengeGlobalKey, now) {
			return c.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
				"status": fiber.StatusTooManyRequests, "code": "RATE_LIMITED",
				"message": "Too many codes requested for this number. Try again later.",
			})
		}

		challengeID, code, err := d.Store.CreateOwnershipChallenge(c.Context(), phone, challengeTTL)
		if err != nil {
			return err
		}
		text := "A " + d.ProductName + " sign-in attempt needs to confirm you control this number. Your code is " +
			code + ". It works once, for 5 minutes. If you didn't ask for this, ignore this message."
		// A nil SendWhatsApp is a send failure here, not a silent success:
		// the waitlist's own AdminAdmit flow treats a nil SendWhatsApp the
		// same way (falls back to "sent-failed" rather than claiming it
		// sent), and there is no human reading this response the way
		// AdminAdmit's own caller can fall back to a link - a provisioning
		// API caller told "Code sent" when nothing was ever sent has no
		// recourse at all.
		if d.SendWhatsApp == nil {
			return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
				"status": fiber.StatusBadGateway, "code": "SEND_FAILED",
				"message": "Could not send the code. Try again.",
			})
		}
		if err := d.SendWhatsApp(c.Context(), phone, text); err != nil {
			logrus.WithError(err).Warn("[WTF] ownership challenge: could not send the code")
			return c.Status(fiber.StatusBadGateway).JSON(fiber.Map{
				"status": fiber.StatusBadGateway, "code": "SEND_FAILED",
				"message": "Could not send the code. Try again.",
			})
		}
		_ = d.Store.Audit(c.Context(), store.AuditEvent{UserID: u.ID, ActorID: callerID(caller), Action: "ownership_challenge_sent", IP: c.IP()})

		return c.Status(fiber.StatusCreated).JSON(fiber.Map{
			"code": "SUCCESS", "message": "Code sent",
			"results": fiber.Map{"challenge_id": challengeID, "phone": phone},
		})
	})

	app.Post("/admin/api/users/challenge/verify", func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		scope, _ := auth.KeyScopeFrom(c.Context())
		if scope != store.ScopeProvisioning && d.CheckSuperadmin(caller) != nil {
			return forbiddenAdminAPI(c)
		}

		var body struct {
			ChallengeID string `json:"challenge_id"`
			Code        string `json:"code"`
		}
		if err := c.Bind().JSON(&body); err != nil || strings.TrimSpace(body.ChallengeID) == "" || strings.TrimSpace(body.Code) == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR",
				"message": `send {"challenge_id": "...", "code": "..."}`,
			})
		}

		phone, err := d.Store.VerifyOwnershipChallenge(c.Context(), body.ChallengeID, body.Code)
		if errors.Is(err, store.ErrNotFound) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR",
				"message": "That code is wrong, expired, or already used.",
			})
		} else if err != nil {
			return err
		}

		// Review Focus 1: the code matched, but the account backing it may no
		// longer be what it was when the code was sent (disabled or deleted
		// in between) - re-check it here, not just that the code matches.
		u, err := d.Store.UserByPhone(c.Context(), phone)
		if errors.Is(err, store.ErrNotFound) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR",
				"message": "This account no longer exists.",
			})
		} else if err != nil {
			return err
		}
		if u.Status != store.StatusActive {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR",
				"message": "This account is no longer active.",
			})
		}
		// Security: re-check independently of request-challenge's own check -
		// the account's privilege level (company admin, in practice - a
		// superadmin's number is a fixed env setting and can't change this
		// way) may have changed between send and verify, and the code could
		// have been requested by a DIFFERENT caller (a superadmin's own key,
		// which is unrestricted) than whoever is now verifying it.
		if provisioningMayNotReclaim(d, scope, u) {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR",
				"message": "This account can't be reclaimed this way.",
			})
		}

		// A key's raw value is never stored and never retrievable once
		// minted (store.APIKey keeps only a hash - see apikeys.go), so
		// "reclaim" can only ever mean a FRESH key for the existing account,
		// never reusing one issued earlier.
		raw, _, err := d.Store.CreateAPIKey(c.Context(), u.ID, "chatter-provisioned")
		if err != nil {
			return err
		}
		_ = d.Store.Audit(c.Context(), store.AuditEvent{UserID: u.ID, ActorID: callerID(caller), Action: "ownership_challenge_verified", IP: c.IP()})

		return c.Status(fiber.StatusOK).JSON(fiber.Map{
			"code": "SUCCESS", "message": "Ownership confirmed",
			"results": fiber.Map{"user_id": u.ID, "phone": u.Phone, "api_key": raw},
		})
	})
}

// provisioningMayNotReclaim reports whether target is an account a
// provisioning-scoped caller (ChattER's own key) must never be able to
// request or verify an ownership challenge for: a superadmin's own number
// (checked by phone via IsSuperadminPhone, the same status-independent check
// AdminChangePhone already uses for "an admin's number is set in the
// server's settings" - a superadmin's membership is a fixed env setting, not
// a database flag, so it does not matter whether the account is currently
// active) or a company admin (CompanyID set and CompanyAdmin true, also
// checked regardless of Status - the plan's actual use case is only ever an
// ordinary recruiter account that abandoned a prior linking attempt, and
// there is no reason this mechanism should be able to touch either kind of
// privileged account at all).
//
// Never applies to a superadmin's own ordinary key: that key's scope is
// store.ScopeFull, not store.ScopeProvisioning, and a superadmin can already
// do everything this endpoint does anyway (MountAdminAPI's own gate treats
// it the same way). The check is keyed purely on the SCOPE of the credential
// actually used for this call, never on who the resolved caller happens to
// be - a provisioning key's caller is typically the superadmin who minted
// it, but using it is still using a bounded, provisioning-scoped credential.
func provisioningMayNotReclaim(d Deps, scope string, target *store.User) bool {
	if scope != store.ScopeProvisioning || target == nil {
		return false
	}
	if d.Auth.IsSuperadminPhone(target.Phone) {
		return true
	}
	return target.CompanyID != nil && target.CompanyAdmin
}

// callerID is the acting admin's own id for the audit row, or "" when the
// call came in on a provisioning-scoped key with no caller user resolved
// (userOf reads the session/key-owner user; a provisioning key's owner is
// always resolved the same way MountAdminAPI's own caller is, but this stays
// defensive rather than risking a nil dereference on CheckSuperadmin's own
// nil-safe path).
func callerID(caller *store.User) string {
	if caller == nil {
		return ""
	}
	return caller.ID
}

// timeNow is time.Now, kept as its own function so the rate limiter's clock
// reads the same way the rest of this file could stub it in a future test,
// mirroring signin.Handler's own now() indirection.
func timeNow() time.Time { return time.Now() }
