package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/owners"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/signin"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/store"
	"github.com/gofiber/fiber/v3"
	"github.com/stretchr/testify/require"
)

// withOwnershipChallengeRoutes mounts the pages plus the admin API and the
// ownership-challenge routes in the same order runtime.go's Install actually
// wires them (see multiuser/runtime.go: web.MountAdminAPI is called right
// after the API-key/CSRF gate and before RefuseProvisioningScope, and
// MountOwnershipChallenge is wired immediately after it, same place, same
// ordering) - mirrors withAdminAPIRoutes in admin_api_test.go.
//
// sender, when non-nil, becomes e.d.SendWhatsApp BEFORE anything is mounted:
// Deps is a struct passed BY VALUE into Mount/MountOwnershipChallenge, so
// each mounted route closes over its own copy - setting e.d.SendWhatsApp
// after this returns would never reach the handlers (the same reason
// waitlistEnv in admin_waitlist_test.go sets it before its own remount).
func withOwnershipChallengeRoutes(t *testing.T, stub *devStub, sender *fakeSender) *env {
	t.Helper()
	e := newEnv(t)
	e.d.Devices = owners.NewScopedDevices(stub, e.st)
	if sender != nil {
		e.d.SendWhatsApp = sender.send
	}
	app := fiber.New(fiber.Config{ErrorHandler: ErrorHandler(e.d)})
	app.Use(e.d.Auth.Middleware())
	Mount(app, e.d)
	app.Use(e.d.Auth.APIKey(), e.d.Auth.RequireAPI())
	app.Use(e.d.Auth.RequireSameOriginAPI(), e.d.Auth.VerifyCSRF())
	MountAdminAPI(app, e.d)
	MountOwnershipChallenge(app, e.d)
	app.Use(e.d.Auth.RefuseProvisioningScope())
	MountDeviceLabelAPI(app, e.d)
	e.app = app
	return e
}

func postChallenge(t *testing.T, e *env, bearer, phone string) (*http.Response, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"phone": phone})
	req := httptest.NewRequest(http.MethodPost, "/admin/api/users/challenge", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return e.do(t, req)
}

func postChallengeVerify(t *testing.T, e *env, bearer, challengeID, code string) (*http.Response, string) {
	t.Helper()
	b, _ := json.Marshal(map[string]string{"challenge_id": challengeID, "code": code})
	req := httptest.NewRequest(http.MethodPost, "/admin/api/users/challenge/verify", strings.NewReader(string(b)))
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	return e.do(t, req)
}

// fakeSender is a Deps.SendWhatsApp stand-in that records every call: the
// phone it was asked to text and the text itself, so a test can assert a
// code was sent without coupling to the store's own code generation.
type fakeSender struct {
	calls []struct{ phone, text string }
	err   error
}

func (f *fakeSender) send(_ context.Context, phone, text string) error {
	f.calls = append(f.calls, struct{ phone, text string }{phone, text})
	return f.err
}

// sixDigitCode pulls the first run of exactly 6 consecutive digits out of
// text - the shape of the code the store generates - without asserting the
// literal value, which would couple this test to Task 1's internal
// generation.
func sixDigitCode(t *testing.T, text string) string {
	t.Helper()
	for i := 0; i+6 <= len(text); i++ {
		run := text[i : i+6]
		allDigits := true
		for _, r := range run {
			if r < '0' || r > '9' {
				allDigits = false
				break
			}
		}
		if !allDigits {
			continue
		}
		// Must not be part of a longer digit run (e.g. a phone number).
		if i > 0 && text[i-1] >= '0' && text[i-1] <= '9' {
			continue
		}
		if i+6 < len(text) && text[i+6] >= '0' && text[i+6] <= '9' {
			continue
		}
		return run
	}
	t.Fatalf("no 6-digit code found in sent text: %q", text)
	return ""
}

// Review Focus 3: a caller requests a challenge for a number that does NOT
// have an existing account (the ordinary create_user case) - this endpoint
// must refuse outright, never silently text a number with nothing to
// reclaim.
func TestRequestingAChallengeForAPhoneWithNoAccountRefuses(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)

	resp, body := postChallenge(t, e, provKey, "+15555550900")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	require.Empty(t, sender.calls, "nothing to reclaim: never texted")
}

// Behaviour: a colliding phone (an existing account) succeeds, sends exactly
// one WhatsApp message carrying a 6-digit code, and hands back a
// challenge_id to pass to verify.
func TestRequestingAChallengeForACollidingPhoneSendsACode(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, _ = signedIn(t, e, "+27825550101")

	resp, body := postChallenge(t, e, provKey, "+27825550101")
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	require.Len(t, sender.calls, 1, "exactly one send")
	require.Equal(t, "+27825550101", sender.calls[0].phone)
	code := sixDigitCode(t, sender.calls[0].text)
	require.Len(t, code, 6)

	var parsed struct {
		Results struct {
			ChallengeID string `json:"challenge_id"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &parsed))
	require.NotEmpty(t, parsed.Results.ChallengeID)
}

// Behaviour: a nil Deps.SendWhatsApp is a send FAILURE here, never a silent
// 201 - there is no human reading this response the way AdminAdmit's own
// waitlist caller can fall back to a copyable link; a provisioning API
// caller told "Code sent" when nothing was ever sent has no recourse at all.
func TestRequestingAChallengeFailsCleanlyWhenSendWhatsAppIsNil(t *testing.T) {
	e := withOwnershipChallengeRoutes(t, &devStub{}, nil) // nil sender: Deps.SendWhatsApp stays nil
	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, _ = signedIn(t, e, "+27825550101")

	resp, body := postChallenge(t, e, provKey, "+27825550101")
	require.Equal(t, http.StatusBadGateway, resp.StatusCode, body)

	var parsed struct {
		Code string `json:"code"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &parsed))
	require.Equal(t, "SEND_FAILED", parsed.Code)
}

// Behaviour: verifying with the right code returns the EXISTING account's
// real user_id/api_key - never a new account - in the same shape
// MountAdminAPI's own success response uses.
func TestVerifyingWithTheRightCodeReturnsTheExistingAccount(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, existingID := signedIn(t, e, "+27825550101")

	resp, body := postChallenge(t, e, provKey, "+27825550101")
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	var reqParsed struct {
		Results struct {
			ChallengeID string `json:"challenge_id"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &reqParsed))
	code := sixDigitCode(t, sender.calls[0].text)

	resp, body = postChallengeVerify(t, e, provKey, reqParsed.Results.ChallengeID, code)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)

	var parsed struct {
		Code    string `json:"code"`
		Results struct {
			UserID string `json:"user_id"`
			Phone  string `json:"phone"`
			APIKey string `json:"api_key"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &parsed))
	require.Equal(t, "SUCCESS", parsed.Code)
	require.Equal(t, existingID, parsed.Results.UserID, "the EXISTING account, never a new one")
	require.Equal(t, "+27825550101", parsed.Results.Phone)
	require.True(t, strings.HasPrefix(parsed.Results.APIKey, store.APIKeyPrefix))

	newUser, _, scope, err := e.st.UserByAPIKey(context.Background(), parsed.Results.APIKey)
	require.NoError(t, err)
	require.Equal(t, existingID, newUser.ID)
	require.Equal(t, store.ScopeFull, scope, "a usable, ordinary key for the existing account")
}

// Behaviour: a wrong code refuses with the same {status, code, message}
// shape every other refusal in this file uses, and never hands back a key.
func TestVerifyingWithAWrongCodeRefuses(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, _ = signedIn(t, e, "+27825550101")

	resp, body := postChallenge(t, e, provKey, "+27825550101")
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	var reqParsed struct {
		Results struct {
			ChallengeID string `json:"challenge_id"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &reqParsed))

	resp, body = postChallengeVerify(t, e, provKey, reqParsed.Results.ChallengeID, "000000")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)

	var parsed struct {
		Status  int    `json:"status"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &parsed))
	require.Equal(t, http.StatusBadRequest, parsed.Status)
	require.NotEmpty(t, parsed.Code)
	require.NotEmpty(t, parsed.Message)
}

// Security: neither route is reachable without a provisioning-scoped key or
// a superadmin's own key - the same gate MountAdminAPI already has, proven
// against an ordinary (non-superadmin, full-scope) user's own key.
func TestOwnershipChallengeRoutesNeedAProvisioningKeyOrSuperadmin(t *testing.T) {
	e := withOwnershipChallengeRoutes(t, &devStub{}, nil)
	_, plainID := signedIn(t, e, "+27825550101")
	key, _, err := e.st.CreateAPIKey(context.Background(), plainID, "script")
	require.NoError(t, err)

	resp, body := postChallenge(t, e, key, "+27825550101")
	require.Equal(t, http.StatusForbidden, resp.StatusCode, body)

	resp, body = postChallengeVerify(t, e, key, "oc_whatever", "123456")
	require.Equal(t, http.StatusForbidden, resp.StatusCode, body)
}

// Security (Review Focus 5): enough requests in a short window for the same
// phone refuse cleanly rather than silently succeeding past the limit.
// e.d.OwnershipChallengeLimiter overrides the default to a small window so
// the test is fast, the same technique TestPasskeyLoginBeginIsRateLimitedPerIP
// already uses for PasskeyLoginLimiter.
func TestRequestingAChallengeIsRateLimitedPerPhone(t *testing.T) {
	sender := &fakeSender{}
	e := newEnv(t)
	e.d.OwnershipChallengeLimiter = signin.NewLimiter(2, time.Minute)
	e.d.Devices = owners.NewScopedDevices(&devStub{}, e.st)
	e.d.SendWhatsApp = sender.send
	app := fiber.New(fiber.Config{ErrorHandler: ErrorHandler(e.d)})
	app.Use(e.d.Auth.Middleware())
	Mount(app, e.d)
	app.Use(e.d.Auth.APIKey(), e.d.Auth.RequireAPI())
	app.Use(e.d.Auth.RequireSameOriginAPI(), e.d.Auth.VerifyCSRF())
	MountAdminAPI(app, e.d)
	MountOwnershipChallenge(app, e.d)
	e.app = app

	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, _ = signedIn(t, e, "+27825550101")

	for i := 0; i < 2; i++ {
		resp, body := postChallenge(t, e, provKey, "+27825550101")
		require.Equal(t, http.StatusCreated, resp.StatusCode, body, "attempt %d within the limit", i+1)
	}
	resp, body := postChallenge(t, e, provKey, "+27825550101")
	require.NotEqual(t, http.StatusCreated, resp.StatusCode, body, "a third request for the same phone is refused, not sent")
	require.Len(t, sender.calls, 2, "the refused attempt never sent")

	var parsed struct {
		Status  int    `json:"status"`
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &parsed))
	require.NotEmpty(t, parsed.Code)
	require.NotEmpty(t, parsed.Message)
}

// makeCompanyAdmin creates a company and promotes userID into a company
// admin of it (CompanyID set, CompanyAdmin true), the same two-step shape
// AdminAssignToCompany/SetCompanyAdmin perform in production.
func makeCompanyAdmin(t *testing.T, e *env, userID string) {
	t.Helper()
	co, err := e.st.CreateCompany(context.Background(), "Acme")
	require.NoError(t, err)
	_, err = e.st.SetUserCompany(context.Background(), userID, &co.ID)
	require.NoError(t, err)
	_, err = e.st.SetCompanyAdmin(context.Background(), userID, true)
	require.NoError(t, err)
}

// ---------------------------------------------------------- privileged targets
//
// Security: a provisioning-scoped caller (ChattER's own key) must never be
// able to request or verify an ownership challenge for a superadmin's own
// number or a company admin's - the plan's actual use case is only ever an
// ordinary recruiter account that abandoned a prior linking attempt, and
// there is no reason this mechanism should be able to touch either kind of
// privileged account. A superadmin's own ORDINARY key is unaffected: it
// already bypasses every other restriction this endpoint has.

// Request-time: a provisioning-scoped caller requesting a challenge for a
// superadmin's own number is refused outright, before anything is sent.
func TestRequestingAChallengeForASuperadminsNumberWithProvisioningKeyRefuses(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	// "+27825550100" is the one superadmin phone newEnv configures.
	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)

	resp, body := postChallenge(t, e, provKey, "+27825550100")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	require.Empty(t, sender.calls, "a superadmin's number is never texted this way")
}

// Request-time: the same, for a company admin's number.
func TestRequestingAChallengeForACompanyAdminsNumberWithProvisioningKeyRefuses(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100")
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, companyAdminID := signedIn(t, e, "+27825550101")
	makeCompanyAdmin(t, e, companyAdminID)

	resp, body := postChallenge(t, e, provKey, "+27825550101")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	require.Empty(t, sender.calls, "a company admin's number is never texted this way")
}

// Verify-time: proves the check at verify is a genuinely INDEPENDENT
// re-check, not a restatement of request's own check. The challenge here is
// requested through the SUPERADMIN'S OWN ordinary key (unrestricted, so the
// request succeeds for an ordinary account), the target account is THEN
// promoted to company admin, and a DIFFERENT caller - this time holding the
// provisioning-scoped key - tries to verify the still-valid code. Verify
// must refuse even though request never had a reason to.
func TestVerifyingForAnAccountPromotedToCompanyAdminAfterSendRefuses(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100")
	ownKey, _, err := e.st.CreateAPIKey(context.Background(), adminID, "admin's own")
	require.NoError(t, err)
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, targetID := signedIn(t, e, "+27825550101")

	// Request with the superadmin's OWN key: unrestricted, succeeds for an
	// ordinary account.
	resp, body := postChallenge(t, e, ownKey, "+27825550101")
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	var reqParsed struct {
		Results struct {
			ChallengeID string `json:"challenge_id"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &reqParsed))
	require.Len(t, sender.calls, 1)
	code := sixDigitCode(t, sender.calls[0].text)

	// The account is promoted to company admin AFTER the code was sent.
	makeCompanyAdmin(t, e, targetID)

	// A provisioning-scoped caller now tries to verify the still-valid code.
	resp, body = postChallengeVerify(t, e, provKey, reqParsed.Results.ChallengeID, code)
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body, "verify re-checks independently of request")
}

// Behaviour: a superadmin's OWN ordinary key is unaffected by any of this -
// it can request and verify a challenge for a company admin's number too,
// the same way it can already do everything else MountAdminAPI offers.
func TestASuperadminsOwnKeyCanReclaimAnEvenPrivilegedAccount(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100")
	ownKey, _, err := e.st.CreateAPIKey(context.Background(), adminID, "admin's own")
	require.NoError(t, err)
	_, companyAdminID := signedIn(t, e, "+27825550101")
	makeCompanyAdmin(t, e, companyAdminID)

	resp, body := postChallenge(t, e, ownKey, "+27825550101")
	require.Equal(t, http.StatusCreated, resp.StatusCode, body)
	var reqParsed struct {
		Results struct {
			ChallengeID string `json:"challenge_id"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &reqParsed))
	require.Len(t, sender.calls, 1)
	code := sixDigitCode(t, sender.calls[0].text)

	resp, body = postChallengeVerify(t, e, ownKey, reqParsed.Results.ChallengeID, code)
	require.Equal(t, http.StatusOK, resp.StatusCode, body)

	var parsed struct {
		Results struct {
			UserID string `json:"user_id"`
			APIKey string `json:"api_key"`
		} `json:"results"`
	}
	require.NoError(t, json.Unmarshal([]byte(body), &parsed))
	require.Equal(t, companyAdminID, parsed.Results.UserID)
	require.NotEmpty(t, parsed.Results.APIKey)
}

// Security: request-challenge's refusal for "no account at all" and its
// refusal for "exists but is privileged" must be the SAME message, word for
// word - this check runs BEFORE the rate limiter and sends no code either
// way, so if the two cases read differently a provisioning-scoped caller
// could silently probe arbitrary phone numbers and learn which ones are
// superadmin or company-admin accounts purely from the message text, with
// no code ever sent and no limit ever touched.
func TestRequestChallengeRefusalMessageIsIdenticalForMissingAndPrivilegedAccounts(t *testing.T) {
	sender := &fakeSender{}
	e := withOwnershipChallengeRoutes(t, &devStub{}, sender)
	_, adminID := signedIn(t, e, "+27825550100") // the one superadmin number
	provKey, _, err := e.st.CreateProvisioningAPIKey(context.Background(), adminID, "chatter")
	require.NoError(t, err)
	_, companyAdminID := signedIn(t, e, "+27825550101")
	makeCompanyAdmin(t, e, companyAdminID)

	type refusal struct {
		Message string `json:"message"`
	}

	// Case 1: no account at all for this number.
	resp, body := postChallenge(t, e, provKey, "+15555550999")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	var noAccount refusal
	require.NoError(t, json.Unmarshal([]byte(body), &noAccount))

	// Case 2: the number belongs to a superadmin.
	resp, body = postChallenge(t, e, provKey, "+27825550100")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	var superadmin refusal
	require.NoError(t, json.Unmarshal([]byte(body), &superadmin))

	// Case 3: the number belongs to a company admin.
	resp, body = postChallenge(t, e, provKey, "+27825550101")
	require.Equal(t, http.StatusBadRequest, resp.StatusCode, body)
	var companyAdmin refusal
	require.NoError(t, json.Unmarshal([]byte(body), &companyAdmin))

	require.NotEmpty(t, noAccount.Message)
	require.Equal(t, noAccount.Message, superadmin.Message, "missing vs superadmin must read identically")
	require.Equal(t, noAccount.Message, companyAdmin.Message, "missing vs company admin must read identically")
	require.Empty(t, sender.calls, "none of these three cases ever sends a code")
}
