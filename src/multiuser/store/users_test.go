package store

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCreateAndFindUser(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	u, err := st.CreateUser(ctx, "+27825550100")
	require.NoError(t, err)
	require.Equal(t, StatusActive, u.Status)
	require.Equal(t, 2, u.MaxDevices)

	byPhone, err := st.UserByPhone(ctx, "+27825550100")
	require.NoError(t, err)
	require.Equal(t, u.ID, byPhone.ID)

	_, err = st.CreateUser(ctx, "+27825550100")
	require.Error(t, err, "phone is unique")

	_, err = st.UserByPhone(ctx, "+10000000000")
	require.ErrorIs(t, err, ErrNotFound)

	require.NoError(t, st.SetUserStatus(ctx, u.ID, StatusDisabled))
	again, err := st.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.Equal(t, StatusDisabled, again.Status)

	require.Error(t, st.SetUserStatus(ctx, u.ID, "superuser"), "unknown status refused")
}

func TestCreateUserWithLimit(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	u, err := st.CreateUserWithLimit(ctx, "+27825550100", 5)
	require.NoError(t, err)
	require.Equal(t, 5, u.MaxDevices)
	again, _ := st.UserByID(ctx, u.ID)
	require.Equal(t, 5, again.MaxDevices)
	for _, bad := range []int{0, -1, MaxDevicesLimit + 1} {
		_, err := st.CreateUserWithLimit(ctx, "+27825550101", bad)
		require.ErrorIs(t, err, ErrInvalid, bad)
	}
}

// TestPlainUsersHaveNoCompany is the existing-behaviour regression test
// Review Focus calls for: a plain CreateUser/CreateUserWithLimit row is a
// personal account, unaffected by company membership existing at all.
func TestPlainUsersHaveNoCompany(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	u, err := st.CreateUser(ctx, "+27825550100")
	require.NoError(t, err)
	require.Nil(t, u.CompanyID)
	require.False(t, u.CompanyAdmin)

	again, err := st.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.Nil(t, again.CompanyID)
	require.False(t, again.CompanyAdmin)

	w, err := st.CreateUserWithLimit(ctx, "+27825550101", 5)
	require.NoError(t, err)
	require.Nil(t, w.CompanyID)
	require.False(t, w.CompanyAdmin)
}

func TestCreateUserInCompany(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	c, err := st.CreateCompany(ctx, "Acme Corp")
	require.NoError(t, err)

	u, err := st.CreateUserInCompany(ctx, "+27825550100", c.ID, 5)
	require.NoError(t, err)
	require.NotNil(t, u.CompanyID)
	require.Equal(t, c.ID, *u.CompanyID)
	require.False(t, u.CompanyAdmin)
	require.Equal(t, 5, u.MaxDevices)
	require.Equal(t, StatusActive, u.Status)

	again, err := st.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.NotNil(t, again.CompanyID)
	require.Equal(t, c.ID, *again.CompanyID)

	for _, bad := range []int{0, -1, MaxDevicesLimit + 1} {
		_, err := st.CreateUserInCompany(ctx, "+27825550101", c.ID, bad)
		require.ErrorIs(t, err, ErrInvalid, bad)
	}
}

func TestSetCompanyAdmin(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	c, err := st.CreateCompany(ctx, "Acme Corp")
	require.NoError(t, err)
	u, err := st.CreateUserInCompany(ctx, "+27825550100", c.ID, 5)
	require.NoError(t, err)
	require.False(t, u.CompanyAdmin)

	promoted, err := st.SetCompanyAdmin(ctx, u.ID, true)
	require.NoError(t, err)
	require.True(t, promoted.CompanyAdmin)
	require.NotNil(t, promoted.CompanyID)
	require.Equal(t, c.ID, *promoted.CompanyID)
	require.Equal(t, u.Phone, promoted.Phone)
	require.Equal(t, u.MaxDevices, promoted.MaxDevices)

	again, err := st.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.True(t, again.CompanyAdmin)

	demoted, err := st.SetCompanyAdmin(ctx, u.ID, false)
	require.NoError(t, err)
	require.False(t, demoted.CompanyAdmin)
	require.NotNil(t, demoted.CompanyID, "demoting leaves CompanyID untouched")

	_, err = st.SetCompanyAdmin(ctx, "u_doesnotexist", true)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestSetUserCompany(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	c, err := st.CreateCompany(ctx, "Acme Corp")
	require.NoError(t, err)
	u, err := st.CreateUser(ctx, "+27825550100")
	require.NoError(t, err)
	require.Nil(t, u.CompanyID)

	// Assigning: sets CompanyID, leaves CompanyAdmin untouched (false).
	cid := c.ID
	assigned, err := st.SetUserCompany(ctx, u.ID, &cid)
	require.NoError(t, err)
	require.NotNil(t, assigned.CompanyID)
	require.Equal(t, c.ID, *assigned.CompanyID)
	require.False(t, assigned.CompanyAdmin)

	again, err := st.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.NotNil(t, again.CompanyID)
	require.Equal(t, c.ID, *again.CompanyID)

	// Promote, then remove: must clear BOTH CompanyID and CompanyAdmin.
	_, err = st.SetCompanyAdmin(ctx, u.ID, true)
	require.NoError(t, err)
	promoted, err := st.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.True(t, promoted.CompanyAdmin)

	removed, err := st.SetUserCompany(ctx, u.ID, nil)
	require.NoError(t, err)
	require.Nil(t, removed.CompanyID)
	require.False(t, removed.CompanyAdmin, "removal must clear CompanyAdmin, not just CompanyID")

	final, err := st.UserByID(ctx, u.ID)
	require.NoError(t, err)
	require.Nil(t, final.CompanyID)
	require.False(t, final.CompanyAdmin)

	_, err = st.SetUserCompany(ctx, "u_doesnotexist", &cid)
	require.ErrorIs(t, err, ErrNotFound)
}

// TestListUsersInCompany backs Task 3's "a company admin's own Users page":
// only members of the given company, and a personal account (CompanyID ==
// nil) or a member of a DIFFERENT company must never appear in it.
func TestListUsersInCompany(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	coA, err := st.CreateCompany(ctx, "Acme Corp")
	require.NoError(t, err)
	coB, err := st.CreateCompany(ctx, "Globex")
	require.NoError(t, err)

	a1, err := st.CreateUserInCompany(ctx, "+27825550100", coA.ID, 2)
	require.NoError(t, err)
	a2, err := st.CreateUserInCompany(ctx, "+27825550101", coA.ID, 2)
	require.NoError(t, err)
	_, err = st.CreateUserInCompany(ctx, "+27825550102", coB.ID, 2) // a different company
	require.NoError(t, err)
	_, err = st.CreateUser(ctx, "+27825550103") // a personal account, no company at all
	require.NoError(t, err)

	list, err := st.ListUsersInCompany(ctx, coA.ID)
	require.NoError(t, err)
	ids := map[string]bool{}
	for _, u := range list {
		ids[u.ID] = true
		require.NotNil(t, u.CompanyID)
		require.Equal(t, coA.ID, *u.CompanyID)
	}
	require.Len(t, list, 2)
	require.True(t, ids[a1.ID])
	require.True(t, ids[a2.ID])

	// An unknown/empty company id lists nobody, never everybody.
	empty, err := st.ListUsersInCompany(ctx, "co_doesnotexist")
	require.NoError(t, err)
	require.Empty(t, empty)
}

func seedUsers(t *testing.T, st *Store, n int) {
	t.Helper()
	tick := clockAt(st, t0)
	for i := 0; i < n; i++ {
		_, err := st.CreateUser(context.Background(), fmt.Sprintf("+278255%05d", i))
		require.NoError(t, err)
		tick(time.Minute)
	}
}

func TestUsersPageTotalsMatches(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	seedUsers(t, st, 120)

	total, items, err := st.ListUsersPage(ctx, UsersQuery{Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 120, total)
	require.Len(t, items, 50)
	require.Equal(t, "+27825500119", items[0].Phone, "newest first by default")

	_, items, _ = st.ListUsersPage(ctx, UsersQuery{Offset: 100, Limit: 50})
	require.Len(t, items, 20)

	total, items, _ = st.ListUsersPage(ctx, UsersQuery{Search: "0100", Limit: 50})
	require.Equal(t, 1, total)
	require.Equal(t, "+27825500100", items[0].Phone)

	total, _, _ = st.ListUsersPage(ctx, UsersQuery{Search: "+27 82 55 0010", Limit: 50})
	require.Equal(t, 10, total, "spaces and + are stripped: 0010x matches ten")

	total, items, err = st.ListUsersPage(ctx, UsersQuery{Search: "abc", Limit: 50})
	require.NoError(t, err)
	require.Zero(t, total, "a search with no digits matches nobody")
	require.NotNil(t, items)
	require.Empty(t, items)

	total, _, _ = st.ListUsersPage(ctx, UsersQuery{Search: "%", Limit: 50})
	require.Zero(t, total, "LIKE wildcards are not passed through")

	u, _ := st.UserByPhone(ctx, "+27825500003")
	require.NoError(t, st.SetUserStatus(ctx, u.ID, StatusDisabled))
	total, items, _ = st.ListUsersPage(ctx, UsersQuery{Status: StatusDisabled, Limit: 50})
	require.Equal(t, 1, total)
	require.Equal(t, u.ID, items[0].ID)
	total, _, _ = st.ListUsersPage(ctx, UsersQuery{Status: StatusActive, Limit: 50})
	require.Equal(t, 119, total)
}

func TestUsersPageSorts(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	seedUsers(t, st, 3)
	u1, _ := st.UserByPhone(ctx, "+27825500001")
	require.NoError(t, st.TouchLogin(ctx, u1.ID))

	_, items, _ := st.ListUsersPage(ctx, UsersQuery{Sort: "phone", Limit: 50})
	require.Equal(t, "+27825500000", items[0].Phone)
	_, items, _ = st.ListUsersPage(ctx, UsersQuery{Sort: "phone", Desc: true, Limit: 50})
	require.Equal(t, "+27825500002", items[0].Phone)
	_, items, _ = st.ListUsersPage(ctx, UsersQuery{Sort: "last_login", Desc: true, Limit: 50})
	require.Equal(t, u1.ID, items[0].ID, "signed-in users first")
	_, items, _ = st.ListUsersPage(ctx, UsersQuery{Sort: "last_login", Limit: 50})
	require.Equal(t, u1.ID, items[0].ID, "never signed in sorts last either way")
}

// Security: the sort key never reaches SQL unless it is on the allowlist.
func TestUsersSortIsAllowlisted(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()
	seedUsers(t, st, 3)
	_, want, err := st.ListUsersPage(ctx, UsersQuery{Sort: "created", Desc: true, Limit: 50})
	require.NoError(t, err)
	for _, bad := range []string{"id; DROP TABLE users", "phone DESC, (SELECT 1)", "status"} {
		total, items, err := st.ListUsersPage(ctx, UsersQuery{Sort: bad, Desc: true, Limit: 50})
		require.NoError(t, err, bad)
		require.Equal(t, 3, total)
		require.Equal(t, want, items, "falls back to created")
	}
	total, _, err := st.ListUsersPage(ctx, UsersQuery{Status: "x' OR 1=1 --", Limit: 50})
	require.NoError(t, err)
	require.Equal(t, 3, total, "an unknown status filter means all")
}
