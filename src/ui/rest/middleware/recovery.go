package middleware

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
)

func Recovery() fiber.Handler {
	return func(ctx fiber.Ctx) error {
		defer func() {
			err := recover()
			if err != nil {
				// Bind errors may contain user input and internal Go type names.
				if binding, ok := err.(*fiber.BindError); ok {
					_ = utils.ResponseError(ctx, "Invalid request "+binding.Source)
					return
				}
				if err == fiber.ErrUnprocessableEntity {
					_ = utils.ResponseError(ctx, "Invalid request body")
					return
				}

				var res utils.ResponseData
				res.Status = 500
				res.Code = "INTERNAL_SERVER_ERROR"
				res.Message = fmt.Sprintf("%v", err)

				// Log the panic using logrus
				logrus.Errorf("Panic recovered in middleware: %v", err)

				// Check for context deadline exceeded (timeout)
				if ctxErr, ok := err.(error); ok && errors.Is(ctxErr, context.DeadlineExceeded) {
					res.Status = 504
					res.Code = "GATEWAY_TIMEOUT"
					res.Message = "Request timed out waiting for WhatsApp server response"
				}

				// Sends do not pre-check numbers, so an unregistered recipient surfaces here.
				if sendErr, ok := err.(error); ok && errors.Is(sendErr, whatsmeow.ErrRecipientNotOnWhatsApp) {
					res.Status = pkgError.InvalidJID("").StatusCode()
					res.Code = pkgError.InvalidJID("").ErrCode()
					res.Message = sendErr.Error()
				}

				errValidation, isValidationError := err.(pkgError.GenericError)
				if isValidationError {
					res.Status = errValidation.StatusCode()
					res.Code = errValidation.ErrCode()
					res.Message = errValidation.Error()
				}
				// A pacing refusal also tells the client when to send again.
				if paced, ok := err.(pkgError.SendPacingError); ok {
					ctx.Set(fiber.HeaderRetryAfter, strconv.Itoa(paced.RetryAfterSeconds()))
					res.Results = map[string]int{"retry_after": paced.RetryAfterSeconds()}
				}

				_ = ctx.Status(res.Status).JSON(res)
			}
		}()

		return ctx.Next()
	}
}
