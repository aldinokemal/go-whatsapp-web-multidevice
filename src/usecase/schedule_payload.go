package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"os"
	"path/filepath"
	"strings"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	domainSend "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/send"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
)

type scheduledAsset struct {
	Path        string `json:"path"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type,omitempty"`
	Size        int64  `json:"size,omitempty"`
}

type scheduleOperation struct {
	validate func(context.Context, any) error
	dispatch func(context.Context, domainSend.ISendUsecase, *domainChatStorage.ScheduledSend, scheduledAsset) (domainSend.GenericResponse, error)
}

func (s *ScheduleService) scheduleOperations() map[string]scheduleOperation {
	return map[string]scheduleOperation{
		"text":     scheduled(validations.ValidateSendMessage, domainSend.ISendUsecase.SendText, nil),
		"contact":  scheduled(validations.ValidateSendContact, domainSend.ISendUsecase.SendContact, nil),
		"link":     scheduled(validations.ValidateSendLink, domainSend.ISendUsecase.SendLink, nil),
		"location": scheduled(validations.ValidateSendLocation, domainSend.ISendUsecase.SendLocation, nil),
		"poll":     scheduled(validations.ValidateSendPoll, domainSend.ISendUsecase.SendPoll, nil),
		"forward":  scheduled(s.validateScheduledForward, s.sendScheduledForward, nil),
		"image": scheduled(validations.ValidateSendImage, domainSend.ISendUsecase.SendImage,
			func(req *domainSend.ImageRequest, file *multipart.FileHeader) { req.Image = file }),
		"file": scheduled(validations.ValidateSendFile, domainSend.ISendUsecase.SendFile,
			func(req *domainSend.FileRequest, file *multipart.FileHeader) { req.File = file }),
		"video": scheduled(validations.ValidateSendVideo, domainSend.ISendUsecase.SendVideo,
			func(req *domainSend.VideoRequest, file *multipart.FileHeader) { req.Video = file }),
		"audio": scheduled(validations.ValidateSendAudio, domainSend.ISendUsecase.SendAudio,
			func(req *domainSend.AudioRequest, file *multipart.FileHeader) { req.Audio = file }),
		"sticker": scheduled(validations.ValidateSendSticker, domainSend.ISendUsecase.SendSticker,
			func(req *domainSend.StickerRequest, file *multipart.FileHeader) { req.Sticker = file }),
	}
}

// The validator, persisted JSON, optional media field and sender all share T.
func scheduled[T any](
	validate func(context.Context, T) error,
	send func(domainSend.ISendUsecase, context.Context, T) (domainSend.GenericResponse, error),
	attach func(*T, *multipart.FileHeader),
) scheduleOperation {
	return scheduleOperation{
		validate: func(ctx context.Context, request any) error {
			req, ok := request.(T)
			if !ok {
				return fmt.Errorf("%w: expected %T, got %T", errScheduledPayload, req, request)
			}
			return validate(ctx, req)
		},
		dispatch: func(ctx context.Context, base domainSend.ISendUsecase, job *domainChatStorage.ScheduledSend, asset scheduledAsset) (domainSend.GenericResponse, error) {
			var req T
			if err := json.Unmarshal([]byte(job.PayloadJSON), &req); err != nil {
				return domainSend.GenericResponse{}, fmt.Errorf("%w: %w", errScheduledPayload, err)
			}
			if attach != nil {
				form, err := hydrateAsset(asset, job.MessageType)
				if err != nil {
					// This error is persisted in the public last_error field.
					return domainSend.GenericResponse{}, fmt.Errorf("%w: attachment is missing or unreadable", errScheduledPayload)
				}
				if form != nil {
					defer form.cleanup()
					attach(&req, form.Header)
				}
			}
			return send(base, ctx, req)
		},
	}
}

func (s *ScheduleService) dispatch(ctx context.Context, job *domainChatStorage.ScheduledSend) (response domainSend.GenericResponse, err error) {
	// The send usecases panic (utils.MustLogin) when a client drops between the
	// online check and the send; that is a retryable failure, not a crash.
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("scheduled send panicked: %v", recovered)
		}
	}()
	var assets map[string]scheduledAsset
	if strings.TrimSpace(job.AssetsJSON) != "" {
		if err := json.Unmarshal([]byte(job.AssetsJSON), &assets); err != nil {
			return domainSend.GenericResponse{}, fmt.Errorf("%w: %w", errScheduledPayload, err)
		}
	}
	operation, ok := s.operations[job.MessageType]
	if !ok {
		return domainSend.GenericResponse{}, fmt.Errorf("%w: unsupported scheduled message type %q", errScheduledPayload, job.MessageType)
	}
	return operation.dispatch(ctx, s.base, job, assets[job.MessageType])
}

// A source deleted after scheduling is a permanent failure.
func (s *ScheduleService) sendScheduledForward(base domainSend.ISendUsecase, ctx context.Context, request domainSend.ForwardRequest) (domainSend.GenericResponse, error) {
	if err := s.validateScheduledForward(ctx, request); err != nil {
		return domainSend.GenericResponse{}, err
	}
	return base.SendForward(ctx, request)
}

// validateScheduledForward runs SendForward's storage checks up front so a
// forward that can never be sent is rejected now rather than when it is due.
func (s *ScheduleService) validateScheduledForward(ctx context.Context, request domainSend.ForwardRequest) error {
	if err := validations.ValidateForwardMessage(ctx, request); err != nil {
		return err
	}
	message, err := s.repo.GetMessageByIDAndDevice(storageDeviceID(ctx), request.MessageID)
	if err != nil {
		return fmt.Errorf("failed to load message %s: %w", request.MessageID, err)
	}
	if message == nil {
		return pkgError.ValidationError(fmt.Sprintf("message with ID %s not found", request.MessageID))
	}
	if !utils.IsForwardableStorageMessage(message) {
		return pkgError.ValidationError(utils.ErrUnsupportedForwardType)
	}
	return nil
}

// The field name is the message type in the existing assets_json format.
func persistAsset(dir, kind string, file *multipart.FileHeader) (map[string]scheduledAsset, error) {
	if file == nil {
		return map[string]scheduledAsset{}, nil
	}
	if filepath.Base(file.Filename) != file.Filename {
		return nil, pkgError.ValidationError("invalid uploaded filename")
	}
	// Each attempt owns its directory. Keep the client filename in metadata
	// only, and keep storage paths out of errors returned to REST and logs.
	const name = "attachment"
	const storeErr = pkgError.InternalServerError("could not store the attachment")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, storeErr
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, storeErr
	}
	defer root.Close()
	src, err := file.Open()
	if err != nil {
		return nil, pkgError.InternalServerError("could not read the attachment")
	}
	defer src.Close()
	dst, err := root.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return nil, storeErr
	}
	written, copyErr := io.Copy(dst, src)
	if closeErr := dst.Close(); copyErr != nil || closeErr != nil || written != file.Size {
		return nil, storeErr
	}
	return map[string]scheduledAsset{
		kind: {Path: filepath.Join(dir, name), Filename: file.Filename, ContentType: file.Header.Get("Content-Type"), Size: written},
	}, nil
}

type hydratedAsset struct {
	Header  *multipart.FileHeader
	cleanup func()
}

// scheduledAssetContentType restores the MIME type captured when the job was
// created. CreateFormFile would stamp every hydrated part as
// application/octet-stream, which send validation rejects.
func scheduledAssetContentType(asset scheduledAsset) string {
	if asset.ContentType != "" {
		return asset.ContentType
	}
	if byExt := mime.TypeByExtension(filepath.Ext(asset.Filename)); byExt != "" {
		return byExt
	}
	return "application/octet-stream"
}

func hydrateAsset(asset scheduledAsset, field string) (*hydratedAsset, error) {
	if asset.Path == "" {
		return nil, nil
	}
	src, err := os.Open(asset.Path)
	if err != nil {
		return nil, fmt.Errorf("read scheduled media: %w", err)
	}
	defer src.Close()
	header, cleanup, err := utils.NewMultipartFile(field, asset.Filename, scheduledAssetContentType(asset), src)
	if err != nil {
		return nil, fmt.Errorf("read scheduled media: %w", err)
	}
	// Older jobs have no recorded length. Check the bytes actually hydrated.
	if asset.Size != 0 && header.Size != asset.Size {
		cleanup()
		return nil, fmt.Errorf("stored attachment size changed")
	}
	return &hydratedAsset{Header: header, cleanup: cleanup}, nil
}
