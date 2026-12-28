package usecase

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	domainCall "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/call"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"github.com/sirupsen/logrus"
)

type callStore interface {
	GetCallRecords(*domainChatStorage.CallRecordFilter) ([]*domainChatStorage.Message, int64, error)
}

type serviceCall struct {
	chatStorageRepo callStore
}

func NewCallService(chatStorageRepo callStore) domainCall.ICallUsecase {
	return &serviceCall{
		chatStorageRepo: chatStorageRepo,
	}
}

func voiceCalls(ctx context.Context) (*whatsapp.VoiceCalls, error) {
	device, ok := whatsapp.DeviceFromContext(ctx)
	if !ok {
		return nil, pkgError.ErrWaCLI
	}
	client := device.GetClient()
	if client == nil {
		return nil, pkgError.ErrWaCLI
	}
	if !client.IsConnected() {
		return nil, pkgError.ErrNotConnected
	}
	if !client.IsLoggedIn() {
		return nil, pkgError.ErrNotLoggedIn
	}
	calls := device.VoiceCalls(client)
	if calls == nil {
		return nil, pkgError.DeviceStateError("voice calls unavailable on this device")
	}
	return calls, nil
}

func (service serviceCall) StartCall(ctx context.Context, request domainCall.StartCallRequest) (domainCall.CallStatus, error) {
	request.Target = strings.TrimSpace(request.Target)
	if err := validations.ValidateStartCall(ctx, request); err != nil {
		return domainCall.CallStatus{}, err
	}
	calls, err := voiceCalls(ctx)
	if err != nil {
		return domainCall.CallStatus{}, err
	}
	request.Target = strings.TrimPrefix(request.Target, "+")
	return calls.Start(ctx, request)
}

func (service serviceCall) AnswerCall(ctx context.Context, request domainCall.AnswerCallRequest) (domainCall.CallStatus, error) {
	if err := validations.ValidateAnswerCall(ctx, request); err != nil {
		return domainCall.CallStatus{}, err
	}
	calls, err := voiceCalls(ctx)
	if err != nil {
		return domainCall.CallStatus{}, err
	}
	request.CallID = strings.TrimSpace(request.CallID)
	return calls.Answer(request)
}

func (service serviceCall) OpenCallAudio(ctx context.Context, callID, token string) (*domainCall.AudioStream, error) {
	if err := validations.ValidateCallID(ctx, callID); err != nil {
		return nil, err
	}
	calls, err := voiceCalls(ctx)
	if err != nil {
		return nil, err
	}
	return calls.OpenAudio(callID, token)
}

func (service serviceCall) OpenCallVideo(ctx context.Context, callID, token string) (*domainCall.MediaStream, error) {
	if err := validations.ValidateCallID(ctx, callID); err != nil {
		return nil, err
	}
	calls, err := voiceCalls(ctx)
	if err != nil {
		return nil, err
	}
	return calls.OpenVideo(callID, token)
}

func (service serviceCall) HangupCall(ctx context.Context, callID string) (domainCall.CallStatus, error) {
	if err := validations.ValidateCallID(ctx, callID); err != nil {
		return domainCall.CallStatus{}, err
	}
	calls, err := voiceCalls(ctx)
	if err != nil {
		return domainCall.CallStatus{}, err
	}
	return calls.Hangup(strings.TrimSpace(callID))
}

func (service serviceCall) CallStatus(ctx context.Context, details bool) (domainCall.CallStatus, error) {
	calls, err := voiceCalls(ctx)
	if err != nil {
		return domainCall.CallStatus{}, err
	}
	if details {
		return calls.StatusDetails()
	}
	return calls.Status()
}

func (service serviceCall) RejectCall(ctx context.Context, callerJID string, callID string) error {
	if err := validations.ValidateRejectCall(ctx, callerJID, callID); err != nil {
		return err
	}

	client := whatsapp.ClientFromContext(ctx)
	if client == nil {
		return pkgError.ErrWaCLI
	}

	utils.MustLogin(client)
	parsedJID, err := utils.ParseJID(callerJID)
	if err != nil {
		return err
	}

	device, _ := whatsapp.DeviceFromContext(ctx)
	if calls := device.VoiceCalls(client); calls != nil {
		if handled, err := calls.RejectIfManaged(ctx, client, parsedJID, callID); handled {
			return err
		}
	}

	rejectCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	if err := client.RejectCall(rejectCtx, parsedJID, callID); err != nil {
		logrus.WithError(err).Error("Failed to reject call")
		return fmt.Errorf("failed to reject call: %w", err)
	}

	logrus.Info("Rejected call successfully")
	return nil
}

// ListCallLogs returns the call records persisted by the incoming call handler
// for the device in context, newest first.
func (service serviceCall) ListCallLogs(ctx context.Context, request domainCall.ListCallLogsRequest) (response domainCall.ListCallLogsResponse, err error) {
	if err = validations.ValidateListCallLogs(ctx, &request); err != nil {
		return response, err
	}

	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return response, pkgError.DeviceStateError("device identification required")
	}

	if service.chatStorageRepo == nil {
		return response, pkgError.InternalServerError("chat storage repository is not available")
	}

	records, total, err := service.chatStorageRepo.GetCallRecords(&domainChatStorage.CallRecordFilter{
		DeviceID: deviceID,
		ChatJIDs: callLogChatJIDs(ctx, request.ChatJID),
		Limit:    request.Limit,
		Offset:   request.Offset,
	})
	if err != nil {
		logrus.WithError(err).Error("Failed to get call records")
		return response, err
	}

	callLogs := make([]domainCall.CallLogInfo, 0, len(records))
	for _, record := range records {
		callLog := domainCall.CallLogInfo{
			ID:        record.ID,
			ChatJID:   record.ChatJID,
			SenderJID: record.Sender,
			Timestamp: record.Timestamp.Format(time.RFC3339),
			IsFromMe:  record.IsFromMe,
		}
		if record.CallMetadata != "" {
			if err := json.Unmarshal([]byte(record.CallMetadata), &callLog.CallMetadata); err != nil {
				logrus.WithError(err).WithField("message_id", record.ID).Warn("Failed to parse call metadata")
			}
		}
		callLogs = append(callLogs, callLog)
	}

	response.Data = callLogs
	response.Pagination = pagination.Metadata{
		Limit:  request.Limit,
		Offset: request.Offset,
		Total:  int(total),
	}

	return response, nil
}

// A call can be stored under its LID before the device learns the phone mapping.
func callLogChatJIDs(ctx context.Context, chatJID string) []string {
	chatJID = strings.TrimSpace(chatJID)
	if chatJID == "" {
		return nil
	}
	jids := []string{chatJID}
	if !strings.Contains(chatJID, "@") {
		return jids
	}
	parsed, err := utils.ParseJID(chatJID)
	if err != nil {
		return jids
	}
	client := whatsapp.ClientFromContext(ctx)
	if phone := utils.ResolveLIDToPhone(ctx, parsed, client); phone.String() != chatJID {
		jids = append(jids, phone.String())
	}
	if lid := utils.ResolvePhoneToLID(ctx, parsed, client); !lid.IsEmpty() {
		jids = append(jids, lid.String())
	}
	return jids
}
