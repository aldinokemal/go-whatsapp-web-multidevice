package validations

import (
	"context"
	"math"
	"mime/multipart"
	"strconv"
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	domainMessage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/message"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/stretchr/testify/assert"
)

func TestValidateSendMessage(t *testing.T) {
	type args struct {
		request domainSend.MessageRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with phone and message",
			args: args{request: domainSend.MessageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Message: "Hello this is testing",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.MessageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				Message: "Hello this is testing",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty message",
			args: args{request: domainSend.MessageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Message: "",
			}},
			err: pkgError.ValidationError("message: cannot be blank."),
		},
		{
			name: "should success with allow_reshare on status",
			args: args{request: domainSend.MessageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "status@broadcast",
				},
				Message:      "Hello this is testing",
				AllowReshare: true,
			}},
			err: nil,
		},
		{
			name: "should error with allow_reshare outside status",
			args: args{request: domainSend.MessageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Message:      "Hello this is testing",
				AllowReshare: true,
			}},
			err: pkgError.ValidationError("allow_reshare requires phone status@broadcast or as_group_status"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendMessage(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendImage(t *testing.T) {
	image := &multipart.FileHeader{
		Filename: "sample-image.png",
		Size:     100,
		Header:   map[string][]string{"Content-Type": {"image/png"}},
	}
	replyMessageID := "3EB089B9D6ADD58153C561"

	type args struct {
		request domainSend.ImageRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with normal condition",
			args: args{request: domainSend.ImageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption:        "Hello this is testing",
				ReplyMessageID: &replyMessageID,
				Image:          image,
			}},
			err: nil,
		},
		{
			name: "should error with allow_reshare outside status",
			args: args{request: domainSend.ImageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Image:        image,
				AllowReshare: true,
			}},
			err: pkgError.ValidationError("allow_reshare requires phone status@broadcast or as_group_status"),
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.ImageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				Image: image,
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty image",
			args: args{request: domainSend.ImageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Image: nil,
			}},
			err: pkgError.ValidationError("either Image or ImageURL must be provided"),
		},
		{
			name: "should error with invalid image type",
			args: args{request: domainSend.ImageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Image: &multipart.FileHeader{
					Filename: "sample-image.pdf",
					Size:     100,
					Header:   map[string][]string{"Content-Type": {"application/pdf"}},
				},
			}},
			err: pkgError.ValidationError("your image is not allowed. please use jpg/jpeg/png"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendImage(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendMediaMentions(t *testing.T) {
	phone := domainSend.BaseRequest{Phone: "6289685028129@s.whatsapp.net"}
	imageURL, fileURL, videoURL := "https://example.com/a.png", "https://example.com/a.pdf", "https://example.com/a.mp4"
	invalidErr := pkgError.ValidationError("mention 08123456789: phone number must be in international format")

	tests := []struct {
		name     string
		mentions []string
		err      any
	}{
		{name: "no mentions", mentions: nil, err: nil},
		{name: "valid mentions and @everyone", mentions: []string{"628123456789", "@everyone"}, err: nil},
		{name: "local-format mention", mentions: []string{"628123456789", "08123456789"}, err: invalidErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.err, ValidateSendImage(context.Background(), domainSend.ImageRequest{BaseRequest: phone, ImageURL: &imageURL, Mentions: tt.mentions}))
			assert.Equal(t, tt.err, ValidateSendFile(context.Background(), domainSend.FileRequest{BaseRequest: phone, FileURL: &fileURL, Mentions: tt.mentions}))
			assert.Equal(t, tt.err, ValidateSendVideo(context.Background(), domainSend.VideoRequest{BaseRequest: phone, VideoURL: &videoURL, Mentions: tt.mentions}))
		})
	}
}

func TestValidateSendFile(t *testing.T) {
	file := &multipart.FileHeader{
		Filename: "sample-image.png",
		Size:     100,
		Header:   map[string][]string{"Content-Type": {"image/png"}},
	}
	replyMessageID := "3EB089B9D6ADD58153C561"

	type args struct {
		request domainSend.FileRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with normal condition",
			args: args{request: domainSend.FileRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				File:           file,
				ReplyMessageID: &replyMessageID,
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.FileRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				File: file,
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty file",
			args: args{request: domainSend.FileRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				File: nil,
			}},
			err: pkgError.ValidationError("either File or FileURL must be provided"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendFile(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateGroupStatus(t *testing.T) {
	const group, combined, recipient = "120363000000000000@g.us",
		"as_group_status cannot be combined with duration, reply_message_id, view_once or as_note", "as_group_status requires a group phone"
	empty, reply, off, day := "", "3EB089B9D6ADD58153C561", 0, 86400
	for name, tt := range map[string]struct {
		phone    string
		reply    *string
		duration *int
		viewOnce bool
		asNote   bool
		reason   string
	}{
		"group":            {phone: group},
		"empty MCP fields": {phone: group, reply: &empty, duration: &off},
		"contact":          {phone: "1728937129312@s.whatsapp.net", reason: recipient},
		"personal status":  {phone: "status@broadcast", reason: recipient},
		"channel":          {phone: "120363000000000000@newsletter", reason: recipient},
		"reply":            {phone: group, reply: &reply, reason: combined},
		"timer":            {phone: group, duration: &day, reason: combined},
		"view once":        {phone: group, viewOnce: true, reason: combined},
		"video note":       {phone: group, asNote: true, reason: combined},
	} {
		t.Run(name, func(t *testing.T) {
			var want error
			if tt.reason != "" {
				want = pkgError.ValidationError(tt.reason)
			}
			base := domainSend.BaseRequest{Phone: tt.phone, Duration: tt.duration}
			if !tt.viewOnce && !tt.asNote {
				assert.Equal(t, want, ValidateSendMessage(t.Context(), domainSend.MessageRequest{
					BaseRequest: base, Message: "hi", ReplyMessageID: tt.reply, AsGroupStatus: true,
					AllowReshare: true, BackgroundColor: "#112233", TextColor: "#ffffff", Font: "system",
				}))
			}
			if !tt.asNote {
				assert.Equal(t, want, ValidateSendImage(t.Context(), domainSend.ImageRequest{
					BaseRequest: base, ReplyMessageID: tt.reply, ViewOnce: tt.viewOnce, AsGroupStatus: true, AllowReshare: true,
					Image: &multipart.FileHeader{Filename: "a.png", Size: 100, Header: map[string][]string{"Content-Type": {"image/png"}}},
				}))
			}
			assert.Equal(t, want, ValidateSendVideo(t.Context(), domainSend.VideoRequest{
				BaseRequest: base, ReplyMessageID: tt.reply, ViewOnce: tt.viewOnce, AsNote: tt.asNote, AsGroupStatus: true, AllowReshare: true,
				Video: &multipart.FileHeader{Filename: "a.mp4", Size: 100, Header: map[string][]string{"Content-Type": {"video/mp4"}}},
			}))
		})
	}
	assert.Error(t, ValidateSendMessage(t.Context(), domainSend.MessageRequest{
		BaseRequest: domainSend.BaseRequest{Phone: group}, Message: "hi", BackgroundColor: "#112233",
	}), "an ordinary group message has no styling")
}

func TestValidateSendVideoNote(t *testing.T) {
	const contact, combined, recipient = "1728937129312@s.whatsapp.net",
		"as_note cannot be combined with caption, view_once or gif_playback", "as_note is not supported for channels or status"
	file := &multipart.FileHeader{Filename: "note.mp4", Size: 100, Header: map[string][]string{"Content-Type": {"video/mp4"}}}
	for name, tt := range map[string]struct {
		phone   string
		request domainSend.VideoRequest
		reason  string
	}{
		"contact":       {contact, domainSend.VideoRequest{Compress: true, HD: true}, ""},
		"group":         {"120363000000000000@g.us", domainSend.VideoRequest{}, ""},
		"caption":       {contact, domainSend.VideoRequest{Caption: "hi"}, combined},
		"view once":     {contact, domainSend.VideoRequest{ViewOnce: true}, combined},
		"gif playback":  {contact, domainSend.VideoRequest{GifPlayback: true}, combined},
		"channel":       {"120363000000000000@newsletter", domainSend.VideoRequest{}, recipient},
		"padded status": {" status@broadcast ", domainSend.VideoRequest{}, recipient},
		"status with +": {"+status@broadcast", domainSend.VideoRequest{}, recipient},
	} {
		t.Run(name, func(t *testing.T) {
			tt.request.Phone, tt.request.Video, tt.request.AsNote = tt.phone, file, true
			var want error
			if tt.reason != "" {
				want = pkgError.ValidationError(tt.reason)
			}
			assert.Equal(t, want, ValidateSendVideo(t.Context(), tt.request))
		})
	}
}

func TestValidateSendVideo(t *testing.T) {
	file := &multipart.FileHeader{
		Filename: "sample-video.mp4",
		Size:     100,
		Header:   map[string][]string{"Content-Type": {"video/mp4"}},
	}
	replyMessageID := "3EB089B9D6ADD58153C561"

	type args struct {
		request domainSend.VideoRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with normal condition",
			args: args{request: domainSend.VideoRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption:        "simple caption",
				ReplyMessageID: &replyMessageID,
				Video:          file,
				ViewOnce:       false,
				Compress:       false,
			}},
			err: nil,
		},
		{
			name: "should error with allow_reshare outside status",
			args: args{request: domainSend.VideoRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Video:        file,
				AllowReshare: true,
			}},
			err: pkgError.ValidationError("allow_reshare requires phone status@broadcast or as_group_status"),
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.VideoRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				Caption:  "simple caption",
				Video:    file,
				ViewOnce: false,
				Compress: false,
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty video",
			args: args{request: domainSend.VideoRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption:  "simple caption",
				Video:    nil,
				ViewOnce: false,
				Compress: false,
			}},
			err: pkgError.ValidationError("either Video or VideoURL must be provided"),
		},
		{
			name: "should error with invalid format video",
			args: args{request: domainSend.VideoRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption: "simple caption",
				Video: func() *multipart.FileHeader {
					return &multipart.FileHeader{
						Filename: "sample-video.jpg",
						Size:     100,
						Header:   map[string][]string{"Content-Type": {"image/png"}},
					}
				}(),
				ViewOnce: false,
				Compress: false,
			}},
			err: pkgError.ValidationError("your video type is not allowed. please use mp4/mkv/avi/x-msvideo"),
		},
		{
			name: "should error with empty video and video_url",
			args: args{request: domainSend.VideoRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption:  "simple caption",
				Video:    nil,
				VideoURL: func() *string { s := ""; return &s }(),
				ViewOnce: false,
				Compress: false,
			}},
			err: pkgError.ValidationError("either Video or VideoURL must be provided"),
		},
		{
			name: "should success with video_url provided",
			args: args{request: domainSend.VideoRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption:  "simple caption",
				Video:    nil,
				VideoURL: func() *string { s := "https://example.com/sample.mp4"; return &s }(),
				ViewOnce: false,
				Compress: false,
			}},
			err: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendVideo(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestMediaAndPreviewURLUserInfo(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		valid bool
	}{
		{"http://example.com/image.png?name=user@example.com", true},
		{"https://demo@example.com/image.png", true},
		{"http://demo@example.com/image.png", false},
	} {
		link := domainSend.LinkRequest{
			BaseRequest: domainSend.BaseRequest{Phone: "1728937129312@s.whatsapp.net"},
			Link:        "https://example.com", Caption: "News", PreviewThumbnailURL: tc.raw,
		}
		assert.Equal(t, tc.valid, ValidateSendLink(t.Context(), link) == nil)
		assert.Equal(t, tc.valid, validateMediaSource("image", nil, &tc.raw) == nil)
	}
}

func TestValidateSendLink(t *testing.T) {
	type args struct {
		request domainSend.LinkRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success normal condition",
			args: args{request: domainSend.LinkRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption: "description",
				Link:    "https://google.com",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.LinkRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				Caption: "description",
				Link:    "https://google.com",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty caption",
			args: args{request: domainSend.LinkRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption: "",
				Link:    "https://google.com",
			}},
			err: pkgError.ValidationError("caption: cannot be blank."),
		},
		{
			name: "should error with empty link",
			args: args{request: domainSend.LinkRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption: "description",
				Link:    "",
			}},
			err: pkgError.ValidationError("link: cannot be blank."),
		},
		{
			name: "should error with invalid link",
			args: args{request: domainSend.LinkRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption: "description",
				Link:    "googlecom",
			}},
			err: pkgError.ValidationError("link: must be a valid URL."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendLink(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateRevokeMessage(t *testing.T) {
	type args struct {
		request domainMessage.RevokeRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success normal condition",
			args: args{request: domainMessage.RevokeRequest{
				Phone:     "1728937129312@s.whatsapp.net",
				MessageID: "1382901271239781",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainMessage.RevokeRequest{
				Phone:     "",
				MessageID: "1382901271239781",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty message id",
			args: args{request: domainMessage.RevokeRequest{
				Phone:     "1728937129312@s.whatsapp.net",
				MessageID: "",
			}},
			err: pkgError.ValidationError("message_id: cannot be blank."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateRevokeMessage(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateUpdateMessage(t *testing.T) {
	type args struct {
		request domainMessage.UpdateMessageRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success normal condition",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update message",
				Phone:     "1728937129312@s.whatsapp.net",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update message",
				Phone:     "",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty message id",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "",
				Message:   "some update message",
				Phone:     "1728937129312@s.whatsapp.net",
			}},
			err: pkgError.ValidationError("message_id: cannot be blank."),
		},
		{
			name: "should error with empty message update",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "",
				Phone:     "1728937129312@s.whatsapp.net",
			}},
			err: pkgError.ValidationError("message: cannot be blank."),
		},
		{
			name: "should success with valid link",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update message",
				Phone:     "1728937129312@s.whatsapp.net",
				Link:      "https://example.com",
			}},
			err: nil,
		},
		{
			name: "should error with invalid link",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update message",
				Phone:     "1728937129312@s.whatsapp.net",
				Link:      "not a url",
			}},
			err: pkgError.ValidationError("link: must be a valid URL."),
		},
		{
			name: "should success with image media type",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update caption",
				Phone:     "1728937129312@s.whatsapp.net",
				MediaType: "image",
			}},
			err: nil,
		},
		{
			name: "should success with document media type",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update caption",
				Phone:     "1728937129312@s.whatsapp.net",
				MediaType: "document",
			}},
			err: nil,
		},
		{
			name: "should error with unsupported media type",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update caption",
				Phone:     "1728937129312@s.whatsapp.net",
				MediaType: "sticker",
			}},
			err: pkgError.ValidationError("media_type: must be a valid value."),
		},
		{
			name: "should error with media type and link together",
			args: args{request: domainMessage.UpdateMessageRequest{
				MessageID: "1382901271239781",
				Message:   "some update caption",
				Phone:     "1728937129312@s.whatsapp.net",
				Link:      "https://example.com",
				MediaType: "image",
			}},
			err: pkgError.ValidationError("link: cannot be combined with media_type."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateUpdateMessage(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendContact(t *testing.T) {
	type args struct {
		request domainSend.ContactRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success normal condition",
			args: args{request: domainSend.ContactRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				ContactName:  "Aldino",
				ContactPhone: "62788712738123",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.ContactRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				ContactName:  "Aldino",
				ContactPhone: "62788712738123",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty contact name",
			args: args{request: domainSend.ContactRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				ContactName:  "",
				ContactPhone: "62788712738123",
			}},
			err: pkgError.ValidationError("contact_name: cannot be blank."),
		},
		{
			name: "should error with empty contact phone",
			args: args{request: domainSend.ContactRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				ContactName:  "Aldino",
				ContactPhone: "",
			}},
			err: pkgError.ValidationError("contact_phone: cannot be blank."),
		},
		{
			name: "should error with plus-only contact phone",
			args: args{request: domainSend.ContactRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				ContactName:  "Aldino",
				ContactPhone: "+",
			}},
			err: pkgError.ValidationError("contact phone number cannot be empty"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendContact(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendLocation(t *testing.T) {
	type args struct {
		request domainSend.LocationRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success normal condition",
			args: args{request: domainSend.LocationRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Latitude:  "-7.797068",
				Longitude: "110.370529",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.LocationRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				Latitude:  "-7.797068",
				Longitude: "110.370529",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty latitude",
			args: args{request: domainSend.LocationRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Latitude:  "",
				Longitude: "110.370529",
			}},
			err: pkgError.ValidationError("latitude: cannot be blank."),
		},
		{
			name: "should error with empty longitude",
			args: args{request: domainSend.LocationRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Latitude:  "-7.797068",
				Longitude: "",
			}},
			err: pkgError.ValidationError("longitude: cannot be blank."),
		},
		{
			name: "should error with invalid latitude",
			args: args{request: domainSend.LocationRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Latitude:  "ABCDEF",
				Longitude: "110.370529",
			}},
			err: pkgError.ValidationError("latitude: must be a valid latitude."),
		},
		{
			name: "should error with invalid latitude",
			args: args{request: domainSend.LocationRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Latitude:  "-7.797068",
				Longitude: "ABCDEF",
			}},
			err: pkgError.ValidationError("longitude: must be a valid longitude."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendLocation(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendAudio(t *testing.T) {
	audio := &multipart.FileHeader{
		Filename: "sample-audio.mp3",
		Size:     100,
		Header:   map[string][]string{"Content-Type": {"audio/mp3"}},
	}
	replyMessageID := "3EB089B9D6ADD58153C561"

	type args struct {
		request domainSend.AudioRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with normal condition",
			args: args{request: domainSend.AudioRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Audio:          audio,
				ReplyMessageID: &replyMessageID,
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.AudioRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				Audio: audio,
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty audio",
			args: args{request: domainSend.AudioRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Audio: nil,
			}},
			err: pkgError.ValidationError("either Audio or AudioURL must be provided"),
		},
		{
			name: "should error with invalid audio type",
			args: args{request: domainSend.AudioRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Audio: &multipart.FileHeader{
					Filename: "sample-audio.txt",
					Size:     100,
					Header:   map[string][]string{"Content-Type": {"text/plain"}},
				},
			}},
			err: pkgError.ValidationError("your audio type is not allowed. please use (audio/aac,audio/amr,audio/flac,audio/m4a,audio/m4r,audio/mp3,audio/mp4,audio/mpeg,audio/ogg,audio/vnd.wav,audio/vnd.wave,audio/wav,audio/wave,audio/wma,audio/x-ms-wma,audio/x-pn-wav,audio/x-wav,)"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendAudio(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendPoll(t *testing.T) {
	type args struct {
		request domainSend.PollRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with normal condition",
			args: args{request: domainSend.PollRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Question:  "What is your favorite color?",
				Options:   []string{"Red", "Blue", "Green"},
				MaxAnswer: 1,
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.PollRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "",
				},
				Question:  "What is your favorite color?",
				Options:   []string{"Red", "Blue", "Green"},
				MaxAnswer: 1,
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty question",
			args: args{request: domainSend.PollRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Question:  "",
				Options:   []string{"Red", "Blue", "Green"},
				MaxAnswer: 1,
			}},
			err: pkgError.ValidationError("question: cannot be blank."),
		},
		{
			name: "should error with empty options",
			args: args{request: domainSend.PollRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Question:  "What is your favorite color?",
				Options:   []string{},
				MaxAnswer: 5,
			}},
			err: pkgError.ValidationError("options: cannot be blank."),
		},
		{
			name: "should error with duplicate options",
			args: args{request: domainSend.PollRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Question:  "What is your favorite color?",
				Options:   []string{"Red", "Red", "Green"},
				MaxAnswer: 1,
			}},
			err: pkgError.ValidationError("options should be unique"),
		},
		{
			name: "should error with max answer greater than options",
			args: args{request: domainSend.PollRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Question:  "What is your favorite color?",
				Options:   []string{"Red", "Blue", "Green"},
				MaxAnswer: 5,
			}},
			err: pkgError.ValidationError("max_answer: must be no greater than 3."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendPoll(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendPollRejectsMaxAnswerOutsideUint32(t *testing.T) {
	if strconv.IntSize < 64 {
		t.Skip("int cannot represent a value above uint32 on this architecture")
	}
	tooLarge := uint64(math.MaxUint32) + 1
	err := ValidateSendPoll(context.Background(), domainSend.PollRequest{
		BaseRequest: domainSend.BaseRequest{Phone: "1728937129312@s.whatsapp.net"},
		Question:    "Question?",
		Options:     []string{"One"},
		MaxAnswer:   int(tooLarge),
	})
	assert.Equal(t, pkgError.ValidationError("max_answer: must be no greater than 4294967295."), err)
}

func TestValidateSendPresence(t *testing.T) {
	type args struct {
		request domainSend.PresenceRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with available type",
			args: args{request: domainSend.PresenceRequest{
				Type: "available",
			}},
			err: nil,
		},
		{
			name: "should success with unavailable type",
			args: args{request: domainSend.PresenceRequest{
				Type: "unavailable",
			}},
			err: nil,
		},
		{
			name: "should error with invalid type",
			args: args{request: domainSend.PresenceRequest{
				Type: "invalid",
			}},
			err: pkgError.ValidationError("type: must be a valid value."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendPresence(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendChatPresence(t *testing.T) {
	type args struct {
		request domainSend.ChatPresenceRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with start action",
			args: args{request: domainSend.ChatPresenceRequest{
				Phone:  "1728937129312@s.whatsapp.net",
				Action: "start",
			}},
			err: nil,
		},
		{
			name: "should success with stop action",
			args: args{request: domainSend.ChatPresenceRequest{
				Phone:  "1728937129312@s.whatsapp.net",
				Action: "stop",
			}},
			err: nil,
		},
		{
			name: "should success with recording action",
			args: args{request: domainSend.ChatPresenceRequest{
				Phone:  "1728937129312@s.whatsapp.net",
				Action: "recording",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.ChatPresenceRequest{
				Phone:  "",
				Action: "start",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty action",
			args: args{request: domainSend.ChatPresenceRequest{
				Phone:  "1728937129312@s.whatsapp.net",
				Action: "",
			}},
			err: pkgError.ValidationError("action: cannot be blank."),
		},
		{
			name: "should error with invalid action",
			args: args{request: domainSend.ChatPresenceRequest{
				Phone:  "1728937129312@s.whatsapp.net",
				Action: "invalid",
			}},
			err: pkgError.ValidationError("action: must be a valid value."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendChatPresence(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateDuration(t *testing.T) {
	tests := []struct {
		name     string
		duration *int
		err      any
	}{
		{
			name:     "should success with nil duration",
			duration: nil,
			err:      nil,
		},
		{
			name:     "should success with zero duration",
			duration: func() *int { d := 0; return &d }(),
			err:      nil,
		},
		{
			name:     "should success with 24h duration",
			duration: func() *int { d := 86400; return &d }(),
			err:      nil,
		},
		{
			name:     "should success with 7d duration",
			duration: func() *int { d := 604800; return &d }(),
			err:      nil,
		},
		{
			name:     "should success with 90d duration",
			duration: func() *int { d := 7776000; return &d }(),
			err:      nil,
		},
		{
			name:     "should error with invalid duration",
			duration: func() *int { d := 12345; return &d }(),
			err:      pkgError.ValidationError("duration must be one of: 0 (no expiry), 86400 (24h), 604800 (7d), 7776000 (90d)"),
		},
		{
			name:     "should error with negative duration",
			duration: func() *int { d := -1; return &d }(),
			err:      pkgError.ValidationError("duration must be one of: 0 (no expiry), 86400 (24h), 604800 (7d), 7776000 (90d)"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateDuration(tt.duration)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendMessage_WithDuration(t *testing.T) {
	type args struct {
		request domainSend.MessageRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with valid duration",
			args: args{request: domainSend.MessageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone:    "1728937129312@s.whatsapp.net",
					Duration: func() *int { d := 86400; return &d }(),
				},
				Message: "Hello this is testing",
			}},
			err: nil,
		},
		{
			name: "should error with invalid duration",
			args: args{request: domainSend.MessageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone:    "1728937129312@s.whatsapp.net",
					Duration: func() *int { d := 12345; return &d }(),
				},
				Message: "Hello this is testing",
			}},
			err: pkgError.ValidationError("duration must be one of: 0 (no expiry), 86400 (24h), 604800 (7d), 7776000 (90d)"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendMessage(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendImage_WithImageURL(t *testing.T) {
	type args struct {
		request domainSend.ImageRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with image URL",
			args: args{request: domainSend.ImageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption:  "Hello this is testing",
				ImageURL: func() *string { s := "https://example.com/image.jpg"; return &s }(),
			}},
			err: nil,
		},
		{
			name: "should error with empty image URL",
			args: args{request: domainSend.ImageRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				Caption:  "Hello this is testing",
				ImageURL: func() *string { s := ""; return &s }(),
			}},
			err: pkgError.ValidationError("either Image or ImageURL must be provided"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendImage(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendFile_WithDuration(t *testing.T) {
	file := &multipart.FileHeader{
		Filename: "sample-file.pdf",
		Size:     100,
		Header:   map[string][]string{"Content-Type": {"application/pdf"}},
	}

	type args struct {
		request domainSend.FileRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with valid duration",
			args: args{request: domainSend.FileRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone:    "1728937129312@s.whatsapp.net",
					Duration: func() *int { d := 604800; return &d }(),
				},
				File: file,
			}},
			err: nil,
		},
		{
			name: "should error with invalid duration",
			args: args{request: domainSend.FileRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone:    "1728937129312@s.whatsapp.net",
					Duration: func() *int { d := 12345; return &d }(),
				},
				File: file,
			}},
			err: pkgError.ValidationError("duration must be one of: 0 (no expiry), 86400 (24h), 604800 (7d), 7776000 (90d)"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendFile(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateSendAudio_WithDuration(t *testing.T) {
	audio := &multipart.FileHeader{
		Filename: "sample-audio.mp3",
		Size:     100,
		Header:   map[string][]string{"Content-Type": {"audio/mpeg"}},
	}

	type args struct {
		request domainSend.AudioRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success with valid duration and audio file",
			args: args{request: domainSend.AudioRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone:    "1728937129312@s.whatsapp.net",
					Duration: func() *int { d := 7776000; return &d }(),
				},
				Audio: audio,
			}},
			err: nil,
		},
		{
			name: "should success with audio URL",
			args: args{request: domainSend.AudioRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone: "1728937129312@s.whatsapp.net",
				},
				AudioURL: func() *string { s := "https://example.com/audio.mp3"; return &s }(),
			}},
			err: nil,
		},
		{
			name: "should error with invalid duration",
			args: args{request: domainSend.AudioRequest{
				BaseRequest: domainSend.BaseRequest{
					Phone:    "1728937129312@s.whatsapp.net",
					Duration: func() *int { d := 12345; return &d }(),
				},
				Audio: audio,
			}},
			err: pkgError.ValidationError("duration must be one of: 0 (no expiry), 86400 (24h), 604800 (7d), 7776000 (90d)"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateSendAudio(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateForwardMessage(t *testing.T) {
	type args struct {
		request domainSend.ForwardRequest
	}
	tests := []struct {
		name string
		args args
		err  any
	}{
		{
			name: "should success normal condition",
			args: args{request: domainSend.ForwardRequest{
				MessageID: "3EB0123456789ABCDEF",
				Phone:     "1728937129312@s.whatsapp.net",
			}},
			err: nil,
		},
		{
			name: "should error with empty phone",
			args: args{request: domainSend.ForwardRequest{
				MessageID: "3EB0123456789ABCDEF",
				Phone:     "",
			}},
			err: pkgError.ValidationError("phone: cannot be blank."),
		},
		{
			name: "should error with empty message id",
			args: args{request: domainSend.ForwardRequest{
				MessageID: "",
				Phone:     "1728937129312@s.whatsapp.net",
			}},
			err: pkgError.ValidationError("message_id: cannot be blank."),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateForwardMessage(context.Background(), tt.args.request)
			assert.Equal(t, tt.err, err)
		})
	}
}

func TestValidateMediaSources(t *testing.T) {
	ctx := t.Context()
	base := domainSend.BaseRequest{Phone: "628123456789"}
	url := "https://cdn.example.com/?id=1"
	for _, tt := range []struct {
		name, mime string
		max        int64
		validate   func(*multipart.FileHeader, *string) error
	}{
		{"image", "image/png", config.WhatsappSettingMaxImageSize, func(file *multipart.FileHeader, url *string) error {
			return ValidateSendImage(ctx, domainSend.ImageRequest{BaseRequest: base, Image: file, ImageURL: url})
		}},
		{"sticker", "image/webp", config.WhatsappSettingMaxImageSize, func(file *multipart.FileHeader, url *string) error {
			return ValidateSendSticker(ctx, domainSend.StickerRequest{BaseRequest: base, Sticker: file, StickerURL: url})
		}},
		{"audio", "audio/mpeg", config.WhatsappSettingMaxFileSize, func(file *multipart.FileHeader, url *string) error {
			return ValidateSendAudio(ctx, domainSend.AudioRequest{BaseRequest: base, Audio: file, AudioURL: url})
		}},
		{"video", "video/mp4", config.WhatsappSettingMaxVideoSize, func(file *multipart.FileHeader, url *string) error {
			return ValidateSendVideo(ctx, domainSend.VideoRequest{BaseRequest: base, Video: file, VideoURL: url})
		}},
		{"file", "application/pdf", config.WhatsappSettingMaxFileSize, func(file *multipart.FileHeader, url *string) error {
			return ValidateSendFile(ctx, domainSend.FileRequest{BaseRequest: base, File: file, FileURL: url})
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			file := &multipart.FileHeader{Size: tt.max, Header: map[string][]string{"Content-Type": {tt.mime}}}
			assert.NoError(t, tt.validate(file, nil))
			assert.NoError(t, tt.validate(nil, &url))
			assert.ErrorContains(t, tt.validate(file, &url), "cannot provide both")
			file.Size++
			assert.ErrorContains(t, tt.validate(file, nil), "size")
			for _, invalid := range []string{"example.com/file", "ftp://example.com/file", "http:///file"} {
				assert.Error(t, tt.validate(nil, &invalid), invalid)
			}
		})
	}
	for _, invalid := range []string{"example.com", "ftp://example.com"} {
		assert.Error(t, ValidateSendLink(ctx, domainSend.LinkRequest{BaseRequest: base, Caption: "test", Link: invalid}))
	}
}
