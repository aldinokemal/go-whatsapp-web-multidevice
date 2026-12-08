package validations

import validation "github.com/go-ozzo/ozzo-validation/v4"

// listLimit defaults the zero-valued domain limit. Transports reject an explicit zero.
func listLimit(limit *int) *validation.FieldRules {
	if *limit == 0 {
		*limit = 25
	}
	return validation.Field(limit, validation.Min(1), validation.Max(100))
}
