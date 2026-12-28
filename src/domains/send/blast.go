package send

import (
	"context"
	"mime/multipart"
	"time"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
)

// BlastRequest is multipart-only. The CSV is consumed before the request returns.
type BlastRequest struct {
	Name            string
	SenderRef       string
	MessageType     string
	Template        string
	ScheduledAt     string
	Timezone        string
	IntervalSeconds *int
	CSV             *multipart.FileHeader
	Media           *multipart.FileHeader
}

type BlastSample struct {
	Row     int    `json:"-"`
	Phone   string `json:"phone"`
	Message string `json:"message"`
}

type BlastRowError struct {
	Row     int    `json:"row"`
	Message string `json:"message"`
}

type BlastPreview struct {
	SenderRef                string          `json:"sender_ref,omitempty"`
	Total                    int             `json:"total"`
	Valid                    int             `json:"valid"`
	Invalid                  int             `json:"invalid"`
	EstimatedDurationSeconds int             `json:"estimated_duration_seconds"`
	Variables                []string        `json:"variables"`
	Previews                 []BlastSample   `json:"previews"`
	Errors                   []BlastRowError `json:"errors"`
}

type Blast struct {
	ID              string    `json:"id"`
	Name            string    `json:"name"`
	MessageType     string    `json:"message_type"`
	IntervalSeconds int       `json:"interval_seconds"`
	ScheduledAt     time.Time `json:"scheduled_at"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
	Status          string    `json:"status"`
	Total           int       `json:"total"`
	Pending         int       `json:"pending"`
	Sending         int       `json:"sending"`
	Sent            int       `json:"sent"`
	Failed          int       `json:"failed"`
	Unknown         int       `json:"unknown"`
	Cancelled       int       `json:"cancelled"`
	LastError       string    `json:"last_error,omitempty"`
}

type BlastRecipient struct {
	Row       int        `json:"row"`
	Phone     string     `json:"phone"`
	Message   string     `json:"message"`
	Status    string     `json:"status"`
	MessageID string     `json:"message_id,omitempty"`
	LastError string     `json:"last_error,omitempty"`
	SentAt    *time.Time `json:"sent_at,omitempty"`
}

type BlastFilter struct {
	Status string
	Limit  int
	Offset int
}

type IBlastUsecase interface {
	Preview(context.Context, BlastRequest) (BlastPreview, error)
	Create(context.Context, BlastRequest) (Blast, error)
	List(context.Context, BlastFilter) (pagination.Page[Blast], error)
	Get(context.Context, string) (Blast, error)
	Recipients(context.Context, string, BlastFilter) (pagination.Page[BlastRecipient], error)
	Action(ctx context.Context, id, action string) (Blast, error)
}
