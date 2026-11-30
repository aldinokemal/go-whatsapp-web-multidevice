package web

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/owners"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/store"
	"github.com/gofiber/fiber/v3"
)

// mountCompanies registers Superadmin's own "create a company" admin page
// (GET/POST /admin/companies) and the assign action
// (POST /admin/companies/:id/assign). Removing a user from a company sits
// alongside the rest of the per-user admin actions in admin_manage.go
// instead, next to AdminUnlinkNumber/AdminSetLimit/AdminChangePhone. Every
// route here is page-gated, Superadmin-only (404 to anyone else, company
// admins included - see CheckCompanyAdmin's own doc comment on why these
// routes never call it) and CSRF-checked, mirroring mountAdmin's own shape.
func mountCompanies(app *fiber.App, d Deps) {
	page := d.Auth.RequirePage()
	admin := d.Auth.RequireSuperadmin()
	csrf := d.Auth.VerifyCSRF()

	app.Get("/admin/companies", page, admin, func(c fiber.Ctx) error {
		return renderCompanies(c, d, "")
	})

	// Create a company and designate its first admin in one action - either
	// an existing user (found by phone) or a brand-new one created directly
	// into it (mirrors mountAdmin's own "Add user" page for its htmx-modal
	// response shape: the form again with its error, or a success summary).
	app.Post("/admin/companies", page, admin, csrf, func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		name := strings.Clone(c.FormValue("name"))
		phone := strings.Clone(c.FormValue("admin_phone"))
		co, link, id, err := d.AdminCreateCompany(c.Context(), caller, name, phone, c.IP())
		var r *Refusal
		if errors.As(err, &r) {
			return d.render(c, fiber.StatusOK, "add_company.html", "", map[string]any{"Name": name, "Phone": phone, "Error": r.Msg})
		}
		if err != nil {
			return err
		}
		return d.render(c, fiber.StatusOK, "add_company.html", "", map[string]any{"Company": co, "Link": link, "UserID": id})
	})

	app.Post("/admin/companies/:id/assign", page, admin, csrf, func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		_, err := d.AdminAssignToCompany(c.Context(), caller, c.Params("id"), c.FormValue("identifier"), c.IP())
		var r *Refusal
		if errors.As(err, &r) {
			return renderCompanies(c, d, r.Msg)
		}
		if errors.Is(err, store.ErrNotFound) {
			return fiber.ErrNotFound
		}
		if err != nil {
			return err
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To("/admin/companies")
	})
}

func renderCompanies(c fiber.Ctx, d Deps, errMsg string) error {
	caller, _ := userOf(c)
	list, err := d.AdminListCompanies(c.Context(), caller)
	if err != nil {
		return err
	}
	status := fiber.StatusOK
	if errMsg != "" {
		status = fiber.StatusBadRequest
	}
	return d.render(c, status, "admin_companies.html", "Companies", map[string]any{"Companies": list, "Error": errMsg})
}

// CompanyInfo is one company as Admin > Companies lists it.
type CompanyInfo struct {
	ID        string
	Name      string
	CreatedAt time.Time
}

// AdminListCompanies lists every company, Superadmin-only.
func (d Deps) AdminListCompanies(ctx context.Context, caller *store.User) ([]CompanyInfo, error) {
	if err := d.CheckSuperadmin(caller); err != nil {
		return nil, err
	}
	list, err := d.Store.ListCompanies(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]CompanyInfo, 0, len(list))
	for _, co := range list {
		out = append(out, CompanyInfo{ID: co.ID, Name: co.Name, CreatedAt: co.CreatedAt})
	}
	return out, nil
}

// AdminCreateCompany creates a company and designates its first admin in one
// action (Superadmin-only): an existing account found by adminPhone is moved
// into the new company and promoted (refused if it already belongs to
// another company - moving a company admin's own admin rights across
// companies silently is exactly the surprising, cross-company effect this
// design exists to prevent); with no such account, a brand-new one is
// created directly into the company (mirrors AdminAddUser's own shape,
// actions.go) and handed a one-time sign-in link, same as Add user.
func (d Deps) AdminCreateCompany(ctx context.Context, caller *store.User, name, adminPhone, ip string) (co *store.Company, link, userID string, err error) {
	if err := d.CheckSuperadmin(caller); err != nil {
		return nil, "", "", err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", "", refuse("Enter a name for the company.")
	}
	phone, err := store.NormalizePhone(adminPhone)
	if err != nil {
		return nil, "", "", refuse("Enter a full number with its country code, like +27 82 555 0100.")
	}
	// A superadmin's identity stays cleanly outside the company structure
	// entirely, never a member of one - checked here, before the company is
	// even created, so a refusal never leaves an orphan company with no
	// admin behind it.
	if d.Auth.IsSuperadminPhone(phone) {
		return nil, "", "", refuse("That number belongs to an admin.")
	}
	co, err = d.Store.CreateCompany(ctx, name)
	if err != nil {
		return nil, "", "", err
	}
	var u *store.User
	existing, lookErr := d.Store.UserByPhone(ctx, phone)
	switch {
	case lookErr == nil:
		if existing.CompanyID != nil {
			return nil, "", "", refuse("That number already belongs to a company. Remove them from it first.")
		}
		u, err = d.Store.SetUserCompany(ctx, existing.ID, &co.ID)
		if err != nil {
			return nil, "", "", err
		}
	case errors.Is(lookErr, store.ErrNotFound):
		limit := d.DefaultMaxDevices
		if limit < 1 {
			limit = 2
		}
		u, err = d.Store.CreateUserInCompany(ctx, phone, co.ID, limit)
		if err != nil {
			return nil, "", "", err
		}
		link, err = d.signinLink(ctx, phone)
		if err != nil {
			return nil, "", "", err
		}
	default:
		return nil, "", "", lookErr
	}
	u, err = d.Store.SetCompanyAdmin(ctx, u.ID, true)
	if err != nil {
		return nil, "", "", err
	}
	_ = d.Store.Audit(ctx, store.AuditEvent{UserID: u.ID, ActorID: caller.ID, Action: "company_created", Detail: co.ID, IP: ip})
	return co, link, u.ID, nil
}

// AdminAssignToCompany moves an existing user (found by id or phone) into
// companyID (Superadmin-only). CompanyAdmin is left exactly as it stood -
// false for a personal account joining for the first time, as Task 2's own
// addendum calls for. Refused if the account already belongs to a (possibly
// different) company: moving them would silently strip their old company's
// membership/admin rights without anyone there being told; removing them
// from it first (AdminRemoveFromCompany) makes that an explicit, separate
// act instead of a side effect of assigning them elsewhere.
func (d Deps) AdminAssignToCompany(ctx context.Context, caller *store.User, companyID, typed, ip string) (*store.User, error) {
	if err := d.CheckSuperadmin(caller); err != nil {
		return nil, err
	}
	if _, err := d.Store.CompanyByID(ctx, companyID); err != nil {
		return nil, err
	}
	target, err := resolveUserByIDOrPhone(ctx, d, typed)
	if err != nil {
		return nil, err
	}
	// Same reasoning as AdminCreateCompany: a superadmin's identity never
	// becomes a member of any company, even by Superadmin's own hand.
	if d.Auth.IsSuperadminPhone(target.Phone) {
		return nil, refuse("That number belongs to an admin.")
	}
	if target.CompanyID != nil {
		return nil, refuse("This account already belongs to a company. Remove them from it first.")
	}
	u, err := d.Store.SetUserCompany(ctx, target.ID, &companyID)
	if err != nil {
		return nil, err
	}
	_ = d.Store.Audit(ctx, store.AuditEvent{UserID: u.ID, ActorID: caller.ID, Action: "company_assigned", Detail: companyID, IP: ip})
	return u, nil
}

// AdminRemoveFromCompany clears a user's company membership entirely
// (Superadmin-only): both CompanyID and CompanyAdmin, in the same action,
// through Store.SetUserCompany(ctx, id, nil) - never delegated to a company
// admin, even for their own company's own user.
func (d Deps) AdminRemoveFromCompany(ctx context.Context, caller *store.User, targetID, ip string) (*store.User, error) {
	if err := d.CheckSuperadmin(caller); err != nil {
		return nil, err
	}
	u, err := d.Store.SetUserCompany(ctx, targetID, nil)
	if err != nil {
		return nil, err
	}
	_ = d.Store.Audit(ctx, store.AuditEvent{UserID: u.ID, ActorID: caller.ID, Action: "company_removed", IP: ip})
	return u, nil
}

// --------------------------------------------- a company admin's own pages

// mountCompanyUsers registers a company admin's own user-management pages:
// GET /company/users (list, their own company only), POST /company/users
// (create, into their own company only), POST /company/users/:id/status
// (deactivate/reactivate) and POST /company/users/:id/admin
// (promote/demote another company admin). Gated page, d.Auth.RequireCompanyAdmin()
// - signed in AND an active company admin of some company - never
// RequireSuperadmin, and deliberately with no Superadmin bypass composed in
// at all.
//
// Design decision (this task): CheckCompanyAdmin's own doc comment
// (actions.go) says this codebase composes a Superadmin bypass AT THE CALL
// SITE rather than inside the check being bypassed, and names this file as
// "where that composition would actually happen" for a route Superadmin
// must also reach. Having read every such call site in this repo (admin_api.go,
// mcpauth's ToolFilter), the call here is that THESE routes are not one of
// those - no route in this file composes "CheckSuperadmin first, fall back
// to CheckCompanyAdmin". Reasons: (1) Superadmin already has a complete,
// separate surface for every one of these actions - /admin/users already
// creates any user, sets any user's status, and (via AdminCreateCompany's
// first-admin step) promotes a company's first admin; a second way for
// Superadmin to do the same things through a company-shaped URL is not
// something this task, or Global Constraints' "this plan adds a new,
// separate surface, it does not change what Superadmin already sees or can
// do", asked for. (2) Superadmin accounts in this codebase are not expected
// to carry a CompanyID at all (they are the one tier above every company),
// so CheckCompanyAdmin already refuses them exactly as it refuses anyone
// else's personal account - no special-casing is even needed to keep them
// out. (3) House rule ("repair without asking, add only when asked"): if a
// later, explicit request wants Superadmin to administer a SPECIFIC
// company's users through this page (support/impersonation), that is a new
// capability to ask for, not something to invent silently here.
func mountCompanyUsers(app *fiber.App, d Deps) {
	page := d.Auth.RequirePage()
	companyAdmin := d.Auth.RequireCompanyAdmin()
	csrf := d.Auth.VerifyCSRF()

	app.Get("/company/users", page, companyAdmin, func(c fiber.Ctx) error {
		return renderCompanyUsers(c, d, "")
	})

	// Create a user directly into the caller's own company. The company is
	// never read from the request in any form - CompanyAddUser takes only
	// caller (its CompanyID comes from the signed-in session) - so a posted
	// "company_id" field, however crafted, is simply never looked at.
	app.Post("/company/users", page, companyAdmin, csrf, func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		typed := strings.Clone(c.FormValue("phone"))
		phone, link, id, err := d.CompanyAddUser(c.Context(), caller, typed, c.IP())
		var r *Refusal
		if errors.As(err, &r) {
			return d.render(c, fiber.StatusOK, "company_add_user.html", "", map[string]any{"Phone": typed, "Error": r.Msg})
		}
		if err != nil {
			return err
		}
		return d.render(c, fiber.StatusOK, "company_add_user.html", "", map[string]any{"Link": link, "Phone": phone, "ID": id})
	})

	app.Post("/company/users/:id/status", page, companyAdmin, csrf, func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		target, err := companyTargetUser(c, d)
		if err != nil {
			return err
		}
		err = d.CompanySetStatus(c.Context(), caller, target, c.FormValue("status"), c.FormValue("unlink") == "on", c.IP())
		var r *Refusal
		if errors.As(err, &r) {
			return renderCompanyUsers(c, d, r.Msg)
		}
		if errors.Is(err, ErrNotCompanyAdmin) {
			return fiber.ErrNotFound
		}
		if err != nil {
			return err
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To("/company/users")
	})

	app.Post("/company/users/:id/admin", page, companyAdmin, csrf, func(c fiber.Ctx) error {
		caller, _ := userOf(c)
		target, err := companyTargetUser(c, d)
		if err != nil {
			return err
		}
		err = d.CompanySetCompanyAdmin(c.Context(), caller, target, c.FormValue("admin") == "true", c.IP())
		var r *Refusal
		if errors.As(err, &r) {
			return renderCompanyUsers(c, d, r.Msg)
		}
		if errors.Is(err, ErrNotCompanyAdmin) {
			return fiber.ErrNotFound
		}
		if err != nil {
			return err
		}
		return c.Redirect().Status(fiber.StatusSeeOther).To("/company/users")
	})
}

// companyTargetUser loads the :id user, answering 404 for an unknown id -
// the same shape as admin_manage.go's targetUser, kept as its own function
// because this file must never import that one's Superadmin-only meaning
// into a company admin's page by accident.
func companyTargetUser(c fiber.Ctx, d Deps) (*store.User, error) {
	u, err := d.Store.UserByID(c.Context(), c.Params("id"))
	if errors.Is(err, store.ErrNotFound) {
		return nil, fiber.ErrNotFound
	}
	return u, err
}

// CompanyUserRow is one user as a company admin's own Users page shows it.
type CompanyUserRow struct {
	ID           string
	Phone        string
	Active       bool
	CompanyAdmin bool
	Self         bool
	Added        time.Time
}

func renderCompanyUsers(c fiber.Ctx, d Deps, errMsg string) error {
	caller, _ := userOf(c)
	rows, err := d.CompanyListUsers(c.Context(), caller)
	if err != nil {
		return err
	}
	status := fiber.StatusOK
	if errMsg != "" {
		status = fiber.StatusBadRequest
	}
	return d.render(c, status, "company_users.html", "Users", map[string]any{"Rows": rows, "Error": errMsg, "Total": len(rows)})
}

// CompanyListUsers lists only users who belong to caller's OWN company
// (never Superadmin's /admin/users, a separate surface). Refused for
// anyone who is not themselves an active company admin, the same check
// RequireCompanyAdmin already makes at the page gate - kept here too,
// following this codebase's "every admin action checks this itself,
// whatever gate sits in front of it" discipline (actions.go).
func (d Deps) CompanyListUsers(ctx context.Context, caller *store.User) ([]CompanyUserRow, error) {
	if caller == nil || caller.Status != store.StatusActive || caller.CompanyID == nil || !caller.CompanyAdmin {
		return nil, ErrNotCompanyAdmin
	}
	users, err := d.Store.ListUsersInCompany(ctx, *caller.CompanyID)
	if err != nil {
		return nil, err
	}
	out := make([]CompanyUserRow, 0, len(users))
	for _, u := range users {
		out = append(out, CompanyUserRow{ID: u.ID, Phone: u.Phone, Active: u.Status == store.StatusActive,
			CompanyAdmin: u.CompanyAdmin, Self: u.ID == caller.ID, Added: u.CreatedAt})
	}
	return out, nil
}

// CompanyAddUser creates a user directly into the CALLER's own company -
// never a company read from the request in any form; the only company this
// can ever create into is *caller.CompanyID, resolved from their own
// session. Mirrors AdminAddUser's own shape (actions.go).
func (d Deps) CompanyAddUser(ctx context.Context, caller *store.User, typed, ip string) (phone, link, userID string, err error) {
	if caller == nil || caller.Status != store.StatusActive || caller.CompanyID == nil || !caller.CompanyAdmin {
		return "", "", "", ErrNotCompanyAdmin
	}
	phone, err = store.NormalizePhone(typed)
	if err != nil {
		return "", "", "", refuse("Enter a full number with its country code, like +27 82 555 0100.")
	}
	// Superadmin status is a pure phone match against the server's own
	// allowlist (auth.Manager.IsSuperadmin), completely independent of any
	// User row - so an allowlisted-but-unclaimed phone has no account yet
	// and nothing stops a company admin creating one for it otherwise.
	// Minting that account's one-time sign-in link (below) would hand a
	// company admin a way to sign in AS that phone and become a superadmin
	// outright. Refused before anything is created or any link minted.
	if d.Auth.IsSuperadminPhone(phone) {
		return "", "", "", refuse("That number belongs to an admin.")
	}
	if _, err := d.Store.UserByPhone(ctx, phone); err == nil {
		return "", "", "", refuse("That number already has an account.")
	} else if !errors.Is(err, store.ErrNotFound) {
		return "", "", "", err
	}
	limit := d.DefaultMaxDevices
	if limit < 1 {
		limit = 2
	}
	u, err := d.Store.CreateUserInCompany(ctx, phone, *caller.CompanyID, limit)
	if err != nil {
		return "", "", "", err
	}
	_ = d.Store.Audit(ctx, store.AuditEvent{UserID: u.ID, ActorID: caller.ID, Action: "company_user_added", IP: ip})
	link, err = d.signinLink(ctx, phone)
	if err != nil {
		return "", "", "", err
	}
	return phone, link, u.ID, nil
}

// CompanySetStatus enables or disables target, refused unless CheckCompanyAdmin
// allows it - caller must be an active company admin and target must belong
// to that SAME company (never a different company, never a personal
// account with CompanyID == nil). Mirrors AdminSetStatus's own shape
// (actions.go), scoped.
//
// Two further refusals, both defense in depth beyond CheckCompanyAdmin's
// own company-equality check:
//
//   - target's phone is never allowed to be superadmin-allowlisted, whatever
//     CompanyID the row happens to carry. Superadmin status is a pure phone
//     match (auth.Manager.IsSuperadmin), independent of the row's own data,
//     so a row that somehow ended up with company membership pointing at a
//     superadmin's own phone (through some other path) must still be
//     protected here, not only at the paths that assign company membership.
//   - EVERY status-changing attempt on this target - disable as much as
//     enable - is refused once the account's last logged status action was
//     "user_disabled" (a Superadmin's own disable, from /admin/users, never
//     a company admin's own "company_user_disabled"). This check is
//     deliberately NOT limited to the re-enable branch: an earlier version
//     only checked when status == active, which let a company admin
//     launder the marker - call this same route with status=disabled on an
//     account ALREADY disabled by Superadmin (nothing stops disabling an
//     already-disabled account), which writes a fresh "company_user_disabled"
//     row that becomes the new "most recent" action; a re-enable
//     immediately after then reads THAT row and passes clean. Checking
//     before ANY write, not only a re-enable, closes it: once Superadmin's
//     disable is the account's last logged action, a company admin has no
//     action on this route that can write a new row and overwrite the
//     marker - not disable (already disabled, refused here first), not
//     enable (refused here too). Only Superadmin's own /admin/users route
//     (which never calls this check) can move the account off that state.
//     A company admin may only ever reverse a disable from their OWN tier;
//     silently overriding a higher tier's decision, with nothing recording
//     the conflict, is exactly the gap this check exists to close.
//     (Store.LastStatusAction is a dedicated query rather than reusing
//     ListAudit, whose own "user_id = ? OR actor_id = ?" WHERE would also
//     match rows where target was merely the ACTOR of some unrelated
//     action - the wrong question for "who most recently changed THIS
//     account's own status".)
func (d Deps) CompanySetStatus(ctx context.Context, caller, target *store.User, status string, unlink bool, ip string) error {
	if err := d.CheckCompanyAdmin(caller, target); err != nil {
		return err
	}
	if d.Auth.IsSuperadminPhone(target.Phone) {
		return refuse("That number belongs to an admin.")
	}
	if status != store.StatusActive && status != store.StatusDisabled {
		return refuse("That's not a status we know.")
	}
	if status == store.StatusDisabled && target.ID == caller.ID {
		return refuse("You can't disable your own account.")
	}
	// Checked for BOTH disable and enable, before any write - see the
	// "laundering" note above for why this must not be limited to re-enable.
	lastAction, found, err := d.Store.LastStatusAction(ctx, target.ID)
	if err != nil {
		return err
	}
	if found && lastAction == "user_disabled" {
		return refuse("Superadmin disabled this account. Ask them to re-enable it.")
	}
	if err := d.Store.SetUserStatus(ctx, target.ID, status); err != nil {
		if errors.Is(err, store.ErrDeleting) {
			return refuse("This account is being deleted.")
		}
		return err
	}
	if status != store.StatusDisabled {
		_ = d.Store.Audit(ctx, store.AuditEvent{UserID: target.ID, ActorID: caller.ID, Action: "company_user_enabled", IP: ip})
		return nil
	}
	if err := revokeCredentials(ctx, d, target.ID); err != nil {
		return err
	}
	_ = d.Store.Audit(ctx, store.AuditEvent{UserID: target.ID, ActorID: caller.ID, Action: "company_user_disabled", IP: ip})
	if unlink {
		if _, err := owners.RemoveAllDevicesAsAdmin(ctx, d.Devices, d.Store, caller, target); err != nil {
			return err
		}
	}
	return nil
}

// CompanySetCompanyAdmin promotes or demotes target within the caller's own
// company only - refused unless CheckCompanyAdmin allows it, which is what
// stops a company admin pulling in an outside user by "promoting" them: a
// target in a different company (or with no company at all) is refused
// before anything is written, never silently adopted into the caller's
// company along the way.
func (d Deps) CompanySetCompanyAdmin(ctx context.Context, caller, target *store.User, admin bool, ip string) error {
	if err := d.CheckCompanyAdmin(caller, target); err != nil {
		return err
	}
	// Defense in depth beyond CheckCompanyAdmin's company-equality check -
	// see CompanySetStatus's own doc comment for why this is checked here
	// too, regardless of what CompanyID the row happens to carry.
	if d.Auth.IsSuperadminPhone(target.Phone) {
		return refuse("That number belongs to an admin.")
	}
	if !admin && target.ID == caller.ID {
		return refuse("You can't remove your own company admin rights here.")
	}
	if _, err := d.Store.SetCompanyAdmin(ctx, target.ID, admin); err != nil {
		return err
	}
	action := "company_admin_demoted"
	if admin {
		action = "company_admin_promoted"
	}
	_ = d.Store.Audit(ctx, store.AuditEvent{UserID: target.ID, ActorID: caller.ID, Action: action, IP: ip})
	return nil
}

// resolveUserByIDOrPhone finds a user the same way Assign's one free-form
// field accepts them: tried first as a user id (store.ErrNotFound falls
// through rather than failing), then normalised and looked up by phone.
func resolveUserByIDOrPhone(ctx context.Context, d Deps, typed string) (*store.User, error) {
	typed = strings.TrimSpace(typed)
	if typed == "" {
		return nil, refuse("Enter their number or user id.")
	}
	if u, err := d.Store.UserByID(ctx, typed); err == nil {
		return u, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	phone, err := store.NormalizePhone(typed)
	if err != nil {
		return nil, refuse("That's not a user id or a number we recognise.")
	}
	u, err := d.Store.UserByPhone(ctx, phone)
	if errors.Is(err, store.ErrNotFound) {
		return nil, refuse("No account has that number.")
	}
	return u, err
}
