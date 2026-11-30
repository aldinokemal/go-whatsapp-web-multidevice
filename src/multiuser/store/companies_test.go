package store

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCompanyCreateAndByID(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	c, err := st.CreateCompany(ctx, "Acme Corp")
	require.NoError(t, err)
	require.NotEmpty(t, c.ID)
	require.Equal(t, "Acme Corp", c.Name)
	require.False(t, c.CreatedAt.IsZero())

	again, err := st.CompanyByID(ctx, c.ID)
	require.NoError(t, err)
	require.Equal(t, c.ID, again.ID)
	require.Equal(t, c.Name, again.Name)

	_, err = st.CompanyByID(ctx, "c_doesnotexist")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestCompanyList(t *testing.T) {
	st := openTest(t)
	ctx := context.Background()

	a, err := st.CreateCompany(ctx, "Acme Corp")
	require.NoError(t, err)
	b, err := st.CreateCompany(ctx, "Beta Inc")
	require.NoError(t, err)

	all, err := st.ListCompanies(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	ids := map[string]bool{all[0].ID: true, all[1].ID: true}
	require.True(t, ids[a.ID])
	require.True(t, ids[b.ID])
}
