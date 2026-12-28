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

// ValidatePage checks lists that are fetched whole and sliced in memory.
// A zero limit (omitted or explicit) returns every item from offset onwards.
func ValidatePage(limit *int, offset int) error {
	page := pagination.Request{Limit: *limit, Offset: offset}
	err := validation.ValidateStruct(&page,
		validation.Field(&page.Limit, validation.Min(0), validation.Max(100)),
		validation.Field(&page.Offset, validation.Min(0)),
	)
	if err != nil {
		return pkgError.ValidationError(err.Error())
	}
	return nil
}
