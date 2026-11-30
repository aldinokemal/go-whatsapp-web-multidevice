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
