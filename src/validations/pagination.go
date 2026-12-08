package validations

import (
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	validation "github.com/go-ozzo/ozzo-validation/v4"
)

const defaultPageSize = 25

// listLimit defaults the zero-valued domain limit. Transports reject an explicit zero.
func listLimit(limit *int) *validation.FieldRules {
	if *limit == 0 {
		*limit = defaultPageSize
	}
	return validation.Field(limit, validation.Min(1), validation.Max(100))
}

// ValidatePage applies the same bounds and defaults as the database-backed lists.
func ValidatePage(limit *int, offset int) error {
	page := pagination.Request{Limit: *limit, Offset: offset}
	err := validation.ValidateStruct(&page,
		listLimit(&page.Limit),
		validation.Field(&page.Offset, validation.Min(0)),
	)
	if err != nil {
		return pkgError.ValidationError(err.Error())
	}
	*limit = page.Limit
	return nil
}
