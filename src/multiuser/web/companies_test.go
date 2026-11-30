package web

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/multiuser/store"
	"github.com/stretchr/testify/require"
)

func strPtr(s string) *string { return &s }

// ---------------------------------------------------------- CheckCompanyAdmin

// CheckCompanyAdmin is a pure check over two *store.User values: it needs no
// store, no HTTP, no signed-in session. It knows nothing about Superadmin at
// all (see the doc comment on it in actions.go for why): these three cases
// are exactly what it alone decides.

func TestCheckCompanyAdminRefusesSomeoneWhoIsNotOne(t *testing.T) {
	var d Deps
	caller := &store.User{ID: "u_1", Status: store.StatusActive} // no company at all
	target := &store.User{ID: "u_2", Status: store.StatusActive, CompanyID: strPtr("co_a")}
	require.Error(t, d.CheckCompanyAdmin(caller, target))

	memberNotAdmin := &store.User{ID: "u_3", Status: store.StatusActive, CompanyID: strPtr("co_a"), CompanyAdmin: false}
	require.Error(t, d.CheckCompanyAdmin(memberNotAdmin, target))
}

func TestCheckCompanyAdminRefusesAcrossCompanies(t *testing.T) {
	var d Deps
	callerA := &store.User{ID: "u_1", Status: store.StatusActive, CompanyID: strPtr("co_a"), CompanyAdmin: true}
	targetB := &store.User{ID: "u_2", Status: store.StatusActive, CompanyID: strPtr("co_b")}
	require.Error(t, d.CheckCompanyAdmin(callerA, targetB))

	personalAccount := &store.User{ID: "u_3", Status: store.StatusActive} // CompanyID == nil
	require.Error(t, d.CheckCompanyAdmin(callerA, personalAccount))
}

func TestCheckCompanyAdminAllowsSameCompany(t *testing.T) {
	var d Deps
	callerA := &store.User{ID: "u_1", Status: store.StatusActive, CompanyID: strPtr("co_a"), CompanyAdmin: true}
	targetA := &store.User{ID: "u_2", Status: store.StatusActive, CompanyID: strPtr("co_a")}
	require.NoError(t, d.CheckCompanyAdmin(callerA, targetA))
}

// ------------------------------------------------- Superadmin's companies page

func TestAdminCompaniesPageIsSuperadminOnly(t *testing.T) {
	e := withDevices(t, &devStub{})
	plain, _ := signedIn(t, e, "+27825550101")
	req := httptest.NewRequest(http.MethodGet, "/admin/companies", nil)
	req.AddCookie(plain)
	resp, _ := e.do(t, req)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestAdminCreateCompanyWithExistingUserPromotesThemFirstAdmin(t *testing.T) {
	e := withDevices(t, &devStub{})
	admin, _ := signedIn(t, e, "+27825550100")
	_, memberID := signedIn(t, e, "+27825550101")
	tok := csrfFor(t, e, admin)

	resp, body := postForm(t, e, admin, "/admin/companies", url.Values{"csrf": {tok}, "name": {"Acme"}, "admin_phone": {"+27825550101"}})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, body, "Acme was created.")
	require.NotContains(t, body, "/signin/verify?t=", "an existing account needs no fresh sign-in link")

	u, err := e.st.UserByID(context.Background(), memberID)
	require.NoError(t, err)
	require.NotNil(t, u.CompanyID)
	require.True(t, u.CompanyAdmin, "the existing user becomes the company's first admin")
}

func TestAdminCreateCompanyWithNewNumberCreatesItsFirstAdmin(t *testing.T) {
	e := withDevices(t, &devStub{})
	admin, _ := signedIn(t, e, "+27825550100")
	tok := csrfFor(t, e, admin)

	resp, body := postForm(t, e, admin, "/admin/companies", url.Values{"csrf": {tok}, "name": {"Acme"}, "admin_phone": {"+27825550199"}})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, body, "/signin/verify?t=", "a brand-new account gets a one-time sign-in link")

	u, err := e.st.UserByPhone(context.Background(), "+27825550199")
	require.NoError(t, err)
	require.NotNil(t, u.CompanyID)
	require.True(t, u.CompanyAdmin)
}

// --------------------------------------------------------------- assign/remove

func TestSuperadminAssignsExistingPersonalUserIntoCompany(t *testing.T) {
	e := withDevices(t, &devStub{})
	admin, _ := signedIn(t, e, "+27825550100")
	_, memberID := signedIn(t, e, "+27825550101")
	tok := csrfFor(t, e, admin)
	co, err := e.st.CreateCompany(context.Background(), "Acme")
	require.NoError(t, err)

	resp, _ := postForm(t, e, admin, "/admin/companies/"+co.ID+"/assign", url.Values{"csrf": {tok}, "identifier": {"+27825550101"}})
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)

	u, err := e.st.UserByID(context.Background(), memberID)
	require.NoError(t, err)
	require.NotNil(t, u.CompanyID)
	require.Equal(t, co.ID, *u.CompanyID)
	require.False(t, u.CompanyAdmin, "assigning alone never promotes to company admin")
}

func TestSuperadminRemovingAUserClearsBothCompanyIDAndCompanyAdmin(t *testing.T) {
	e := withDevices(t, &devStub{})
	admin, _ := signedIn(t, e, "+27825550100")
	_, memberID := signedIn(t, e, "+27825550101")
	tok := csrfFor(t, e, admin)
	co, err := e.st.CreateCompany(context.Background(), "Acme")
	require.NoError(t, err)
	_, err = e.st.SetUserCompany(context.Background(), memberID, &co.ID)
	require.NoError(t, err)
	_, err = e.st.SetCompanyAdmin(context.Background(), memberID, true)
	require.NoError(t, err)

	resp, _ := postForm(t, e, admin, "/admin/users/"+memberID+"/remove-from-company", url.Values{"csrf": {tok}})
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)

	u, err := e.st.UserByID(context.Background(), memberID)
	require.NoError(t, err)
	require.Nil(t, u.CompanyID)
	require.False(t, u.CompanyAdmin, "removal clears the admin flag too, not only the company id")
}

// A company admin is never allowed to assign or remove, even within their
// own company - this is Superadmin-only, never delegated. The page gate
// (d.Auth.RequireSuperadmin()) refuses before anything in Deps even runs, the
// same 404 every other admin-only page gives a non-superadmin.
func TestCompanyAdminCannotAssignOrRemove(t *testing.T) {
	e := withDevices(t, &devStub{})
	ctx := context.Background()
	coA, err := e.st.CreateCompany(ctx, "Acme")
	require.NoError(t, err)

	ck, callerID := signedIn(t, e, "+27825550101")
	_, err = e.st.SetUserCompany(ctx, callerID, &coA.ID)
	require.NoError(t, err)
	_, err = e.st.SetCompanyAdmin(ctx, callerID, true)
	require.NoError(t, err)

	_, otherID := signedIn(t, e, "+27825550102")
	_, err = e.st.SetUserCompany(ctx, otherID, &coA.ID)
	require.NoError(t, err)

	_, outsideID := signedIn(t, e, "+27825550103") // a personal account, no company

	tok := csrfFor(t, e, ck)

	resp, _ := postForm(t, e, ck, "/admin/companies/"+coA.ID+"/assign", url.Values{"csrf": {tok}, "identifier": {"+27825550103"}})
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	u, _ := e.st.UserByID(ctx, outsideID)
	require.Nil(t, u.CompanyID)

	resp, _ = postForm(t, e, ck, "/admin/users/"+otherID+"/remove-from-company", url.Values{"csrf": {tok}})
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	u2, _ := e.st.UserByID(ctx, otherID)
	require.NotNil(t, u2.CompanyID)
}

// ----------------------------------------------- a company admin's own pages

// companyAdminFixture signs in a company admin of coA, a plain (non-admin)
// member of coA, a company admin of a SEPARATE company coB, and a personal
// account with no company at all - the four callers/targets every test
// below needs to tell apart.
type companyAdminFixture struct {
	e                    *env
	coA, coB             store.Company
	adminCk              *http.Cookie
	adminID              string
	memberCk             *http.Cookie
	memberID             string
	otherCompanyAdminCk  *http.Cookie
	otherCompanyAdminID  string
	otherCompanyMemberID string
	personalID           string
	tok                  string
}

func newCompanyAdminFixture(t *testing.T) *companyAdminFixture {
	t.Helper()
	e := withDevices(t, &devStub{})
	ctx := context.Background()

	coA, err := e.st.CreateCompany(ctx, "Acme")
	require.NoError(t, err)
	coB, err := e.st.CreateCompany(ctx, "Globex")
	require.NoError(t, err)

	adminCk, adminID := signedIn(t, e, "+27825550201")
	_, err = e.st.SetUserCompany(ctx, adminID, &coA.ID)
	require.NoError(t, err)
	_, err = e.st.SetCompanyAdmin(ctx, adminID, true)
	require.NoError(t, err)

	memberCk, memberID := signedIn(t, e, "+27825550202")
	_, err = e.st.SetUserCompany(ctx, memberID, &coA.ID)
	require.NoError(t, err)

	otherAdminCk, otherAdminID := signedIn(t, e, "+27825550203")
	_, err = e.st.SetUserCompany(ctx, otherAdminID, &coB.ID)
	require.NoError(t, err)
	_, err = e.st.SetCompanyAdmin(ctx, otherAdminID, true)
	require.NoError(t, err)

	_, otherMemberID := signedIn(t, e, "+27825550204")
	_, err = e.st.SetUserCompany(ctx, otherMemberID, &coB.ID)
	require.NoError(t, err)

	_, personalID := signedIn(t, e, "+27825550205") // no company at all

	return &companyAdminFixture{
		e: e, coA: *coA, coB: *coB,
		adminCk: adminCk, adminID: adminID,
		memberCk: memberCk, memberID: memberID,
		otherCompanyAdminCk: otherAdminCk, otherCompanyAdminID: otherAdminID,
		otherCompanyMemberID: otherMemberID,
		personalID:           personalID,
		tok:                  csrfFor(t, e, adminCk),
	}
}

func TestCompanyAdminUsersPageListsOnlyOwnCompany(t *testing.T) {
	f := newCompanyAdminFixture(t)
	req := httptest.NewRequest(http.MethodGet, "/company/users", nil)
	req.AddCookie(f.adminCk)
	resp, body := f.e.do(t, req)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, body, "555 0201") // the caller themself
	require.Contains(t, body, "555 0202") // a fellow member of coA
	require.NotContains(t, body, "555 0203", "a different company's admin must never appear")
	require.NotContains(t, body, "555 0204", "a different company's member must never appear")
	require.NotContains(t, body, "555 0205", "a personal account must never appear")
}

func TestCompanyAdminUsersPageIsCompanyAdminOnly(t *testing.T) {
	f := newCompanyAdminFixture(t)

	// A plain member of the same company: refused.
	req := httptest.NewRequest(http.MethodGet, "/company/users", nil)
	req.AddCookie(f.memberCk)
	resp, _ := f.e.do(t, req)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)

	// A personal account with no company at all: refused.
	ck, _ := signedIn(t, f.e, "+27825550299")
	req = httptest.NewRequest(http.MethodGet, "/company/users", nil)
	req.AddCookie(ck)
	resp, _ = f.e.do(t, req)
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

func TestCompanyAdminCreatesUserInOwnCompanyOnly(t *testing.T) {
	f := newCompanyAdminFixture(t)
	ctx := context.Background()

	// Even a crafted, posted company_id must be ignored: the route reads
	// only the caller's OWN CompanyID from their session, never the form.
	resp, body := postForm(t, f.e, f.adminCk, "/company/users",
		url.Values{"csrf": {f.tok}, "phone": {"+27825550210"}, "company_id": {f.coB.ID}})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, body, "/signin/verify?t=")

	u, err := f.e.st.UserByPhone(ctx, "+27825550210")
	require.NoError(t, err)
	require.NotNil(t, u.CompanyID)
	require.Equal(t, f.coA.ID, *u.CompanyID, "must land in the caller's own company, never the posted one")
	require.False(t, u.CompanyAdmin)
}

func TestPlainMemberCannotCreateCompanyUser(t *testing.T) {
	f := newCompanyAdminFixture(t)
	tok := csrfFor(t, f.e, f.memberCk)
	resp, _ := postForm(t, f.e, f.memberCk, "/company/users", url.Values{"csrf": {tok}, "phone": {"+27825550211"}})
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	_, err := f.e.st.UserByPhone(context.Background(), "+27825550211")
	require.ErrorIs(t, err, store.ErrNotFound)
}

func TestCompanyAdminDeactivatesAndReactivatesOwnCompanyUser(t *testing.T) {
	f := newCompanyAdminFixture(t)
	ctx := context.Background()

	resp, _ := postForm(t, f.e, f.adminCk, "/company/users/"+f.memberID+"/status",
		url.Values{"csrf": {f.tok}, "status": {"disabled"}})
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	u, err := f.e.st.UserByID(ctx, f.memberID)
	require.NoError(t, err)
	require.Equal(t, store.StatusDisabled, u.Status)

	resp, _ = postForm(t, f.e, f.adminCk, "/company/users/"+f.memberID+"/status",
		url.Values{"csrf": {f.tok}, "status": {"active"}})
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	u, err = f.e.st.UserByID(ctx, f.memberID)
	require.NoError(t, err)
	require.Equal(t, store.StatusActive, u.Status)
}

// TestCompanyAdminCannotDeactivateAnotherCompanysUser is the Review Focus's
// "crafted another company's id" case for the status route, exercised
// through the actual HTTP route (not just a UI that hides the button).
func TestCompanyAdminCannotDeactivateAnotherCompanysUser(t *testing.T) {
	f := newCompanyAdminFixture(t)
	resp, _ := postForm(t, f.e, f.adminCk, "/company/users/"+f.otherCompanyMemberID+"/status",
		url.Values{"csrf": {f.tok}, "status": {"disabled"}})
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	u, err := f.e.st.UserByID(context.Background(), f.otherCompanyMemberID)
	require.NoError(t, err)
	require.Equal(t, store.StatusActive, u.Status, "a different company's user must be completely unaffected")
}

func TestCompanyAdminPromotesAnotherOwnCompanyUser(t *testing.T) {
	f := newCompanyAdminFixture(t)
	resp, _ := postForm(t, f.e, f.adminCk, "/company/users/"+f.memberID+"/admin",
		url.Values{"csrf": {f.tok}, "admin": {"true"}})
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	u, err := f.e.st.UserByID(context.Background(), f.memberID)
	require.NoError(t, err)
	require.True(t, u.CompanyAdmin)
}

// TestCompanyAdminCannotPromoteAnotherCompanysUser is the Review Focus's
// "never pull an outside user in by promoting them" case.
func TestCompanyAdminCannotPromoteAnotherCompanysUser(t *testing.T) {
	f := newCompanyAdminFixture(t)
	resp, _ := postForm(t, f.e, f.adminCk, "/company/users/"+f.otherCompanyMemberID+"/admin",
		url.Values{"csrf": {f.tok}, "admin": {"true"}})
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	u, err := f.e.st.UserByID(context.Background(), f.otherCompanyMemberID)
	require.NoError(t, err)
	require.False(t, u.CompanyAdmin, "promoting across companies must never pull an outside user in")
	require.NotNil(t, u.CompanyID)
	require.Equal(t, f.coB.ID, *u.CompanyID, "their own company membership must be completely unaffected")
}

func TestPlainMemberCannotPromoteOrChangeStatus(t *testing.T) {
	f := newCompanyAdminFixture(t)
	tok := csrfFor(t, f.e, f.memberCk)

	resp, _ := postForm(t, f.e, f.memberCk, "/company/users/"+f.adminID+"/admin",
		url.Values{"csrf": {tok}, "admin": {"false"}})
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
	u, err := f.e.st.UserByID(context.Background(), f.adminID)
	require.NoError(t, err)
	require.True(t, u.CompanyAdmin, "a plain member must never be able to demote the real admin")

	resp, _ = postForm(t, f.e, f.memberCk, "/company/users/"+f.adminID+"/status",
		url.Values{"csrf": {tok}, "status": {"disabled"}})
	require.Equal(t, http.StatusNotFound, resp.StatusCode)
}

// TestCompanyAdminActionsRefuseDirectlyAgainstACraftedCrossCompanyTarget
// calls the Deps layer directly (not through HTTP) with a *store.User
// crafted to belong to a different company, per Review Focus: "write a
// test that tries this directly against the store layer, not only through
// a route a UI happens not to expose a button for."
func TestCompanyAdminActionsRefuseDirectlyAgainstACraftedCrossCompanyTarget(t *testing.T) {
	f := newCompanyAdminFixture(t)
	ctx := context.Background()

	caller, err := f.e.st.UserByID(ctx, f.adminID)
	require.NoError(t, err)

	craftedOtherCompanyID := "co_does_not_exist_but_not_mine"
	craftedTarget := &store.User{ID: f.otherCompanyMemberID, Status: store.StatusActive, CompanyID: &craftedOtherCompanyID}

	err = f.e.d.CompanySetStatus(ctx, caller, craftedTarget, store.StatusDisabled, false, "")
	require.ErrorIs(t, err, ErrNotCompanyAdmin)

	err = f.e.d.CompanySetCompanyAdmin(ctx, caller, craftedTarget, true, "")
	require.ErrorIs(t, err, ErrNotCompanyAdmin)

	// A personal account (CompanyID == nil) crafted as the target: refused
	// the same way.
	personalTarget := &store.User{ID: f.personalID, Status: store.StatusActive}
	err = f.e.d.CompanySetStatus(ctx, caller, personalTarget, store.StatusDisabled, false, "")
	require.ErrorIs(t, err, ErrNotCompanyAdmin)
}

// ------------------------------------------- superadmin identity protection
//
// Superadmin status is a pure phone match against the server's own
// allowlist (auth.Manager.IsSuperadmin/IsSuperadminPhone), independent of
// any User row. newEnv/withDevices bake "+27825550100" into that allowlist
// for every test in this package, so it stands in here for "a real
// superadmin's phone number" throughout.

func TestCompanyAdminCannotCreateAccountForSuperadminPhone(t *testing.T) {
	f := newCompanyAdminFixture(t)
	resp, body := postForm(t, f.e, f.adminCk, "/company/users", url.Values{"csrf": {f.tok}, "phone": {"+27825550100"}})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, body, "belongs to an admin")
	require.NotContains(t, body, "/signin/verify?t=", "no sign-in link must ever be minted for an allowlisted phone")
	_, err := f.e.st.UserByPhone(context.Background(), "+27825550100")
	require.ErrorIs(t, err, store.ErrNotFound, "no account must be created for an allowlisted phone at all")
}

// TestCompanyAdminCannotActOnASuperadminPhoneTarget is the Review Focus's
// "even if CompanyID is somehow set on that row" case: CompanyAddUser now
// refuses to create such a row, and AdminAssignToCompany/AdminCreateCompany
// now refuse to put one into a company - so this reaches that state the
// way Review Focus asks for a crafted-target test to: directly through the
// store, standing in for some other, not-yet-imagined path that lands a
// superadmin's phone in a company row.
func TestCompanyAdminCannotActOnASuperadminPhoneTarget(t *testing.T) {
	f := newCompanyAdminFixture(t)
	ctx := context.Background()

	superUser, err := f.e.st.CreateUser(ctx, "+27825550100")
	require.NoError(t, err)
	_, err = f.e.st.SetUserCompany(ctx, superUser.ID, &f.coA.ID)
	require.NoError(t, err)

	resp, body := postForm(t, f.e, f.adminCk, "/company/users/"+superUser.ID+"/status", url.Values{"csrf": {f.tok}, "status": {"disabled"}})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body, "belongs to an admin")
	u, err := f.e.st.UserByID(ctx, superUser.ID)
	require.NoError(t, err)
	require.Equal(t, store.StatusActive, u.Status)

	resp, body = postForm(t, f.e, f.adminCk, "/company/users/"+superUser.ID+"/admin", url.Values{"csrf": {f.tok}, "admin": {"true"}})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body, "belongs to an admin")
	u, err = f.e.st.UserByID(ctx, superUser.ID)
	require.NoError(t, err)
	require.False(t, u.CompanyAdmin, "a superadmin's phone must never be promoted to company admin")

	// The same refusal directly at the Deps layer, per Review Focus.
	caller, err := f.e.st.UserByID(ctx, f.adminID)
	require.NoError(t, err)
	err = f.e.d.CompanySetStatus(ctx, caller, u, store.StatusDisabled, false, "")
	require.Error(t, err)
	err = f.e.d.CompanySetCompanyAdmin(ctx, caller, u, true, "")
	require.Error(t, err)
}

func TestSuperadminCannotAssignASuperadminPhoneIntoACompany(t *testing.T) {
	e := withDevices(t, &devStub{})
	ctx := context.Background()
	// "+27825550100" signs in as itself: the one real superadmin account
	// every test in this package shares.
	super, _ := signedIn(t, e, "+27825550100")
	tok := csrfFor(t, e, super)
	co, err := e.st.CreateCompany(ctx, "Acme")
	require.NoError(t, err)

	resp, body := postForm(t, e, super, "/admin/companies/"+co.ID+"/assign", url.Values{"csrf": {tok}, "identifier": {"+27825550100"}})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body, "belongs to an admin")

	u, err := e.st.UserByPhone(ctx, "+27825550100")
	require.NoError(t, err)
	require.Nil(t, u.CompanyID, "a superadmin's own account must never be pulled into a company")
}

func TestSuperadminCreateCompanyRefusesSuperadminPhoneAsFirstAdmin(t *testing.T) {
	e := withDevices(t, &devStub{})
	ctx := context.Background()
	super, _ := signedIn(t, e, "+27825550100")
	tok := csrfFor(t, e, super)

	resp, body := postForm(t, e, super, "/admin/companies", url.Values{"csrf": {tok}, "name": {"Acme"}, "admin_phone": {"+27825550100"}})
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Contains(t, body, "belongs to an admin")

	list, err := e.st.ListCompanies(ctx)
	require.NoError(t, err)
	require.Empty(t, list, "refusing before the company is created leaves no orphan company behind")

	u, err := e.st.UserByPhone(ctx, "+27825550100")
	require.NoError(t, err)
	require.Nil(t, u.CompanyID)
}

// ---------------------------------------- never undo a Superadmin's disable

// TestCompanyAdminCannotReEnableAnAccountSuperadminDisabled covers the
// third security-review finding: a company admin's own re-enable must
// never silently override a disable Superadmin made through /admin/users
// (logged "user_disabled"). It may only reverse a disable from its OWN
// tier (logged "company_user_disabled" by CompanySetStatus itself) - see
// CompanySetStatus's own doc comment for why this reads Store.LastStatusAction
// rather than the account's current Status alone.
func TestCompanyAdminCannotReEnableAnAccountSuperadminDisabled(t *testing.T) {
	f := newCompanyAdminFixture(t)
	ctx := context.Background()

	superCk, _ := signedIn(t, f.e, "+27825550100")
	superTok := csrfFor(t, f.e, superCk)
	resp, _ := postForm(t, f.e, superCk, "/admin/users/"+f.memberID+"/status", url.Values{"csrf": {superTok}, "status": {"disabled"}})
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	u, err := f.e.st.UserByID(ctx, f.memberID)
	require.NoError(t, err)
	require.Equal(t, store.StatusDisabled, u.Status)

	resp, body := postForm(t, f.e, f.adminCk, "/company/users/"+f.memberID+"/status", url.Values{"csrf": {f.tok}, "status": {"active"}})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body, "Superadmin disabled this account")
	u, err = f.e.st.UserByID(ctx, f.memberID)
	require.NoError(t, err)
	require.Equal(t, store.StatusDisabled, u.Status, "a company admin must never silently undo a Superadmin's own disable")
}

// TestCompanyAdminCannotLaunderAwaySuperadminsDisableByReDisabling proves
// the laundering attempt itself fails: an earlier version of the guard
// checked LastStatusAction only on the re-enable branch, which a company
// admin could defeat by first calling this SAME route with status=disabled
// on an account that was ALREADY disabled by Superadmin (nothing stops
// disabling an already-disabled account) - that write would succeed and
// log a fresh "company_user_disabled" row, becoming the new "most recent"
// action, so an immediate re-enable would then read THAT row and pass
// clean. The fix checks LastStatusAction before every status-changing
// attempt, not only re-enable, so the laundering disable itself is refused
// and the marker is never overwritten.
func TestCompanyAdminCannotLaunderAwaySuperadminsDisableByReDisabling(t *testing.T) {
	f := newCompanyAdminFixture(t)
	ctx := context.Background()

	superCk, _ := signedIn(t, f.e, "+27825550100")
	superTok := csrfFor(t, f.e, superCk)
	resp, _ := postForm(t, f.e, superCk, "/admin/users/"+f.memberID+"/status", url.Values{"csrf": {superTok}, "status": {"disabled"}})
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)

	assertStillSuperadminDisabled := func() {
		t.Helper()
		u, err := f.e.st.UserByID(ctx, f.memberID)
		require.NoError(t, err)
		require.Equal(t, store.StatusDisabled, u.Status)
		lastAction, found, err := f.e.st.LastStatusAction(ctx, f.memberID)
		require.NoError(t, err)
		require.True(t, found)
		require.Equal(t, "user_disabled", lastAction, "the marker must never be overwritten by a company admin's own action")
	}
	assertStillSuperadminDisabled()

	// The laundering attempt: disable an already-disabled account through
	// the company admin's own route.
	resp, body := postForm(t, f.e, f.adminCk, "/company/users/"+f.memberID+"/status", url.Values{"csrf": {f.tok}, "status": {"disabled"}})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body, "Superadmin disabled this account")
	assertStillSuperadminDisabled()

	// With the marker intact, the re-enable that used to slip through is
	// still refused too.
	resp, body = postForm(t, f.e, f.adminCk, "/company/users/"+f.memberID+"/status", url.Values{"csrf": {f.tok}, "status": {"active"}})
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)
	require.Contains(t, body, "Superadmin disabled this account")
	assertStillSuperadminDisabled()
}
