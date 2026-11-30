package web

import (
	"errors"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/auth"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/store"
	"github.com/gofiber/fiber/v3"
)

// MountAdminAPI registers POST /admin/api/users: it creates a new WTF user
// and mints that user's own, ordinary (full-scope) API key, in one call,
// handing both back in one response. There is no way to name an existing
// user id here - the key returned is always for the user this same call
// just created - because that was the real escalation hole in an earlier
// design: a second, separate "mint a key for a user id" endpoint would have
// let a leaked provisioning key mint itself a fresh key for anybody,
// including a superadmin's own account.
//
// The body may also carry an optional "company_id": when present and
// non-empty, the new user is assigned to that company in the same call,
// through AdminAssignToCompany with the SAME caller already resolved above
// - never re-resolved - which is accepted there exactly as it is by
// AdminAddUser, since a provisioning-scoped key's caller is the superadmin
// who minted it. Omitted or empty, nothing changes: no assignment is
// attempted and this never becomes a required field. If the assignment
// fails after the user and its key already exist (a bad or unknown
// company_id being the only realistic case), the response still succeeds
// with 201 and the working user_id/api_key - an internal endpoint with
// exactly one real caller should not orphan a working account over a bad
// company_id - and carries "company_assignment_error" naming what went
// wrong, so the caller can see and retry the assignment separately.
//
// Reachable by either kind of caller: a provisioning-scoped key, made for
// exactly this, or a superadmin's own ordinary key, since a superadmin can
// already do everything this does anyway. Nobody else - mount this right
// after the API gate (APIKey(), RequireAPI()) and before
// RefuseProvisioningScope, which is what stops a provisioning-scoped key
// from reaching anything registered after it (see runtime.go: that
// ordering is the actual enforcement, not a scope check in this handler).
func MountAdminAPI(app *fiber.App, d Deps) {
	app.Post("/admin/api/users", func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		scope, _ := auth.KeyScopeFrom(c.Context())
		if scope != store.ScopeProvisioning && d.CheckSuperadmin(caller) != nil {
			return forbiddenAdminAPI(c)
		}

		var body struct {
			Phone     string `json:"phone"`
			CompanyID string `json:"company_id"`
		}
		if err := c.Bind().JSON(&body); err != nil || strings.TrimSpace(body.Phone) == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR", "message": `send {"phone": "+..."}`,
			})
		}

		phone, _, userID, err := d.AdminAddUser(c.Context(), caller, body.Phone, c.IP())
		var r *Refusal
		switch {
		case errors.As(err, &r):
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{
				"status": fiber.StatusBadRequest, "code": "VALIDATION_ERROR", "message": r.Msg,
			})
		case errors.Is(err, ErrNotSuperadmin):
			return forbiddenAdminAPI(c)
		case err != nil:
			return err
		}

		// A user with no key is useless to the caller either way (there is
		// no other way today to mint one for it), so a failure here fails
		// the whole request rather than leaving a keyless user behind.
		raw, _, err := d.Store.CreateAPIKey(c.Context(), userID, "chatter-provisioned")
		if err != nil {
			return err
		}

		results := fiber.Map{"user_id": userID, "phone": phone, "api_key": raw}
		if companyID := strings.TrimSpace(body.CompanyID); companyID != "" {
			if _, assignErr := d.AdminAssignToCompany(c.Context(), caller, companyID, userID, c.IP()); assignErr != nil {
				results["company_assignment_error"] = companyAssignmentErrorMessage(assignErr)
			}
		}
		return c.Status(fiber.StatusCreated).JSON(fiber.Map{
			"code": "SUCCESS", "message": "User created",
			"results": results,
		})
	})
}

// companyAssignmentErrorMessage turns an AdminAssignToCompany failure into
// the plain message carried in "company_assignment_error" - a *Refusal's own
// words, store.ErrNotFound as "no such company", or a generic message for
// anything else, never a raw internal error leaking into a JSON response
// that otherwise reports success.
func companyAssignmentErrorMessage(err error) string {
	var r *Refusal
	if errors.As(err, &r) {
		return r.Msg
	}
	if errors.Is(err, store.ErrNotFound) {
		return "no company with that id"
	}
	return "could not assign the new user to that company"
}

func forbiddenAdminAPI(c fiber.Ctx) error {
	return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
		"status": fiber.StatusForbidden, "code": "FORBIDDEN",
		"message": "this needs a provisioning key or a superadmin's own key",
	})
}
