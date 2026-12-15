# Request validation

Use `validation.ValidateStructWithContext` and wrap ozzo errors with
`pkgError.ValidationError(err.Error())`. Cross-field and format checks follow
struct validation before the usecase touches WhatsApp, storage, or media helpers.

- `send_validation.go` owns phone, mention, file/URL, MIME, size, duration, and poll
  rules. Require international phone format; local `08...` fails. `@everyone`
  bypasses phone validation.
- Media sends require exactly one upload or HTTP(S) URL. Use
  `config.MediaUploadLimit` for multipart, MCP inline and downloaded sources.
  Audio shares the file limit and stickers share the image limit.
  Keep `reply_message_id` optional.
- Blast previews and creation share `ParseBlastCSV`. Validate all rows, retain
  at most three valid previews and twenty error details, and expand each
  parameter once. Require 4–15 digits after removing a leading plus. Check
  duplicate digits here and the resolved WhatsApp destination at dispatch.
  Keep CSV and rendered-size bounds aligned with OpenAPI.
- `chat_validation.go` also applies pagination defaults. Preserve that mutation
  when changing validators or their callers.
- `group_validation.go` uses whatsmeow participant action constants.
- In `message_validation.go` and other validators, `validation.Required` rejects
  plain `false`. Use a pointer or explicit check when `false` is valid.

Tests are colocated and table-driven. Multipart fixtures can use `multipart.FileHeader`
with a `Content-Type` header. Cover the changed rule's accepted and rejected inputs.
