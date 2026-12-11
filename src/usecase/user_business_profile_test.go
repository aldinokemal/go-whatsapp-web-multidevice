package usecase

import (
	"errors"
	"fmt"
	"testing"

	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func TestBusinessProfileError_MissingProfileIsNotFound(t *testing.T) {
	jid := types.NewJID("5511988887777", types.DefaultUserServer)

	err := businessProfileError(jid, errors.New("missing jid in business profile"))
	var notFound pkgError.BusinessProfileNotFoundError
	require.ErrorAs(t, err, &notFound)
	require.Equal(t, 404, notFound.StatusCode())
	require.Equal(t, "BUSINESS_PROFILE_NOT_FOUND", notFound.ErrCode())

	wrapped := fmt.Errorf("query business profile: %w", errors.New("missing jid in business profile"))
	require.ErrorAs(t, businessProfileError(jid, wrapped), &notFound)

	other := &whatsmeow.IQError{Code: 429, Text: "rate-overlimit"}
	require.Same(t, other, businessProfileError(jid, other))
	require.NoError(t, businessProfileError(jid, nil))
}
