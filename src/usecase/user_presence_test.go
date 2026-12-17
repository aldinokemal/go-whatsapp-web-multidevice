package usecase

import (
	"context"
	"testing"

	domainUser "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/user"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/require"
)

func TestSubscribePresenceRejectsBlankPhoneBeforeClient(t *testing.T) {
	for _, phone := range []string{"", " ", "\t\n"} {
		response, err := NewUserService(nil).SubscribePresence(context.Background(), domainUser.SubscribePresenceRequest{Phone: phone})
		var validationErr pkgError.ValidationError
		require.ErrorAs(t, err, &validationErr)
		require.False(t, response.Subscribed)
	}
}
