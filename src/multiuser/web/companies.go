package web

import (
	"context"
	"errors"
	"strings"
	"time"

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
