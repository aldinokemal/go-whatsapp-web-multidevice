package rest

import (
	"net/url"
	"strconv"
	"strings"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/gofiber/fiber/v3"
)

func InitRestBlast(router fiber.Router, service send.IBlastUsecase) {
	routes := router.Group("/send/blasts")
	routes.Post("/preview", func(c fiber.Ctx) error {
		p, err := service.Preview(c.Context(), blastRequest(c, false))
		utils.PanicIfNeeded(err)
		return blastResponse(c, "Blast preview generated", p)
	})
	routes.Post("", func(c fiber.Ctx) error {
		b, err := service.Create(c.Context(), blastRequest(c, true))
		utils.PanicIfNeeded(err)
		return blastResponse(c, "Blast created", b)
	})
	routes.Get("", func(c fiber.Ctx) error {
		page, err := service.List(c.Context(), blastFilter(c))
		utils.PanicIfNeeded(err)
		return blastResponse(c, "Blasts fetched", page)
	})
	routes.Get("/:id", func(c fiber.Ctx) error {
		b, err := service.Get(c.Context(), c.Params("id"))
		utils.PanicIfNeeded(err)
		return blastResponse(c, "Blast fetched", b)
	})
	routes.Get("/:id/recipients", func(c fiber.Ctx) error {
		page, err := service.Recipients(c.Context(), c.Params("id"), blastFilter(c))
		utils.PanicIfNeeded(err)
		return blastResponse(c, "Blast recipients fetched", page)
	})
	for _, action := range []string{"pause", "resume", "cancel"} {
		routes.Post("/:id/"+action, func(c fiber.Ctx) error {
			b, err := service.Action(c.Context(), c.Params("id"), action)
			utils.PanicIfNeeded(err)
			return blastResponse(c, "Blast updated", b)
		})
	}
}

func blastResponse(c fiber.Ctx, message string, data any) error {
	return c.JSON(utils.ResponseData{Status: 200, Code: "SUCCESS", Message: message, Results: data})
}

func blastFilter(c fiber.Ctx) send.BlastFilter {
	return send.BlastFilter{Status: strings.TrimSpace(c.Query("status")), Limit: pageQueryInt(c, "limit"), Offset: pageQueryInt(c, "offset")}
}

func blastRequest(c fiber.Ctx, create bool) send.BlastRequest {
	form, err := c.MultipartForm()
	if err != nil || len(form.File["recipients_csv"]) != 1 {
		panic(pkgError.ValidationError("send one recipients_csv file using multipart/form-data"))
	}
	for name, values := range form.Value {
		if len(values) != 1 {
			panic(pkgError.ValidationError("duplicate blast field"))
		}
		switch name {
		case "name", "message_type", "template", "timezone", "interval_seconds":
		case "scheduled_at":
			// Only an omitted timestamp selects immediate delivery.
			if strings.TrimSpace(values[0]) == "" {
				panic(pkgError.ValidationError("scheduled_at must be a future RFC3339 timestamp or omitted"))
			}
		case "sender_ref":
			if !create || values[0] == "" {
				panic(pkgError.ValidationError("sender_ref must be the value from a full preview"))
			}
		default:
			panic(pkgError.ValidationError("unexpected blast form field"))
		}
	}
	values := url.Values(form.Value)
	r := send.BlastRequest{CSV: form.File["recipients_csv"][0], Name: values.Get("name")}
	r.SenderRef = values.Get("sender_ref")
	r.MessageType = values.Get("message_type")
	r.Template = values.Get("template")
	r.ScheduledAt = values.Get("scheduled_at")
	r.Timezone = values.Get("timezone")
	if v, ok := form.Value["interval_seconds"]; ok {
		n, err := strconv.Atoi(v[0])
		if err != nil {
			panic(pkgError.ValidationError("interval_seconds must be an integer"))
		}
		r.IntervalSeconds = &n
	}
	for name, files := range form.File {
		if name == "recipients_csv" {
			continue
		}
		if len(files) != 1 || name != r.MessageType || (name != "image" && name != "video" && name != "file") {
			panic(pkgError.ValidationError("expected one attachment matching message_type"))
		}
		r.Media = files[0]
	}
	return r
}
