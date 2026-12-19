package usecase

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// chatLabelTypes are the label types; the others are WhatsApp's built-in
// lists, which take no chats and cannot be edited or deleted.
var chatLabelTypes = []string{
	waSyncAction.LabelEditAction_NONE.String(),
	waSyncAction.LabelEditAction_CUSTOM.String(),
	waSyncAction.LabelEditAction_PREDEFINED.String(),
}

func labelInfo(label domainChatStorage.Label) domainChat.Label {
	return domainChat.Label{ID: label.ID, Name: label.Name, Color: label.Color, Type: label.Type}
}

func (service serviceChat) ListLabels(ctx context.Context, request pagination.Request) (pagination.Page[domainChat.Label], error) {
	if err := validations.ValidatePage(&request.Limit, request.Offset); err != nil {
		return pagination.Page[domainChat.Label]{}, err
	}
	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return pagination.Page[domainChat.Label]{}, domainChatStorage.ErrMissingDeviceContext
	}
	stored, err := service.chatStorageRepo.ListLabels(deviceID)
	if err != nil {
		return pagination.Page[domainChat.Label]{}, err
	}
	labels := make([]domainChat.Label, 0, len(stored))
	for _, label := range stored {
		if !label.Deleted {
			labels = append(labels, labelInfo(label))
		}
	}
	return pagination.Slice(labels, request.Limit, request.Offset), nil
}

func (service serviceChat) CreateLabel(ctx context.Context, request domainChat.CreateLabelRequest) (domainChat.Label, error) {
	if err := validations.ValidateCreateLabel(ctx, &request); err != nil {
		return domainChat.Label{}, err
	}
	return service.editLabel(ctx, "", &request.Name, &request.Color, false)
}

func (service serviceChat) UpdateLabel(ctx context.Context, request domainChat.UpdateLabelRequest) (domainChat.Label, error) {
	if err := validations.ValidateUpdateLabel(ctx, &request); err != nil {
		return domainChat.Label{}, err
	}
	return service.editLabel(ctx, request.LabelID, request.Name, request.Color, false)
}

func (service serviceChat) DeleteLabel(ctx context.Context, request domainChat.DeleteLabelRequest) error {
	if err := validations.ValidateDeleteLabel(ctx, &request); err != nil {
		return err
	}
	_, err := service.editLabel(ctx, request.LabelID, nil, nil, true)
	return err
}

func (service serviceChat) editLabel(ctx context.Context, id string, name *string, color *int, deleted bool) (domainChat.Label, error) {
	client := whatsapp.ClientFromContext(ctx)
	if err := utils.CheckLogin(client); err != nil {
		return domainChat.Label{}, err
	}
	// Admitted like other sends, so a purge waits for the local write after it.
	device := sentMessageDevice(ctx, client)
	release, ok := device.BeginSend()
	if !ok {
		return domainChat.Label{}, pkgError.ErrNotLoggedIn
	}
	defer release()
	ctx = whatsapp.ContextWithDevice(ctx, device)
	lock := func() (func(), error) {
		return whatsapp.LockLabels(ctx, client, service.chatStorageRepo, true)
	}
	// Not client.SendAppState: on a conflict it resends the patch as built,
	// over the label another device wrote meanwhile.
	send := func(ctx context.Context, patch appstate.PatchInfo) error {
		return client.DangerousInternals().SendAppState(ctx, patch, false)
	}
	return service.lockAndWriteLabel(ctx, lock, send, id, name, color, deleted)
}

// lockAndWriteLabel runs writeLabel under the account's label lock. When
// WhatsApp rejects the patch, usually because another device changed the
// collection first, locking again refreshes storage and the patch is rebuilt once.
func (service serviceChat) lockAndWriteLabel(ctx context.Context, lock func() (func(), error), send appStateSender, id string, name *string, color *int, deleted bool) (label domainChat.Label, err error) {
	for range 2 {
		unlock, lockErr := lock()
		if lockErr != nil {
			return domainChat.Label{}, fmt.Errorf("read labels from WhatsApp: %w", lockErr)
		}
		label, err = service.writeLabel(ctx, send, id, name, color, deleted)
		unlock()
		if !errors.Is(err, whatsmeow.ErrAppStateUpdate) {
			break
		}
	}
	return label, err
}

// writeLabel sends a label edit built from the stored WhatsApp value and
// stores the result. An empty id creates a label. The caller holds the
// account's label lock with storage up to date.
func (service serviceChat) writeLabel(ctx context.Context, send appStateSender, id string, name *string, color *int, deleted bool) (domainChat.Label, error) {
	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return domainChat.Label{}, domainChatStorage.ErrMissingDeviceContext
	}
	stored, err := service.chatStorageRepo.ListLabels(deviceID)
	if err != nil {
		return domainChat.Label{}, err
	}
	action := &waSyncAction.LabelEditAction{}
	if id == "" {
		id = nextLabelID(stored)
	} else {
		i := slices.IndexFunc(stored, func(label domainChatStorage.Label) bool { return label.ID == id })
		if i < 0 || stored[i].Deleted {
			return domainChat.Label{}, pkgError.ErrLabelNotFound
		}
		if err := proto.Unmarshal(stored[i].Action, action); err != nil {
			return domainChat.Label{}, fmt.Errorf("decode stored label %s: %w", id, err)
		}
		if action.GetIsImmutable() || !slices.Contains(chatLabelTypes, stored[i].Type) {
			return domainChat.Label{}, pkgError.ValidationError("label " + id + " is a built-in WhatsApp list and cannot be changed")
		}
	}
	if name != nil {
		action.Name = proto.String(*name)
	}
	if color != nil {
		action.Color = proto.Int32(int32(*color))
	}
	action.Deleted = proto.Bool(deleted)
	patch := appstate.BuildLabelEdit(id, action.GetName(), action.GetColor(), deleted)
	// BuildLabelEdit sets only name, color and deleted, but a SET replaces the
	// whole value: keep the label's type, order and list settings.
	patch.Mutations[0].Value.LabelEditAction = action
	// The stored row carries the mutation time, so this patch's own delayed
	// event cannot replace a later edit.
	patch.Timestamp = time.Now()
	record, err := whatsapp.LabelRecord(id, action, patch.Timestamp.UnixMilli())
	if err != nil {
		return domainChat.Label{}, err
	}
	if err := send(ctx, patch); err != nil {
		// An explicit rejection is retried incrementally. Other errors may
		// come from the refresh after WhatsApp accepted the patch.
		if !errors.Is(err, whatsmeow.ErrAppStateUpdate) {
			whatsapp.MarkLabelsStale(deviceID)
		}
		return domainChat.Label{}, err
	}
	if err := service.chatStorageRepo.UpsertLabel(deviceID, record); err != nil {
		whatsapp.MarkLabelsStale(deviceID)
		return domainChat.Label{}, fmt.Errorf("WhatsApp accepted the label change but local storage failed: %w", err)
	}
	return labelInfo(record), nil
}

// nextLabelID numbers a new label after every stored ID, tombstones included,
// so stale chat associations of an old label never resurface.
func nextLabelID(labels []domainChatStorage.Label) string {
	next := 1
	for _, label := range labels {
		if n, err := strconv.Atoi(label.ID); err == nil && n >= next {
			next = n + 1
		}
	}
	return strconv.Itoa(next)
}

func (service serviceChat) LabelChat(ctx context.Context, request domainChat.LabelChatRequest) (domainChat.LabelChatResponse, error) {
	if err := validations.ValidateLabelChat(ctx, &request); err != nil {
		return domainChat.LabelChatResponse{}, err
	}
	client := whatsapp.ClientFromContext(ctx)
	// An @lid chat comes back as its phone JID when the mapping is known, the
	// form label events and chats are stored under.
	target, err := utils.ValidateJidWithLogin(client, request.ChatJID)
	if err != nil {
		return domainChat.LabelChatResponse{}, err
	}
	device := sentMessageDevice(ctx, client)
	release, ok := device.BeginSend()
	if !ok {
		return domainChat.LabelChatResponse{}, pkgError.ErrNotLoggedIn
	}
	defer release()
	ctx = whatsapp.ContextWithDevice(ctx, device)
	unlock, err := whatsapp.LockLabels(ctx, client, service.chatStorageRepo, false)
	if err != nil {
		return domainChat.LabelChatResponse{}, fmt.Errorf("read labels from WhatsApp: %w", err)
	}
	defer unlock()
	labeled := *request.Labeled
	if err := service.sendLabelChat(ctx, client.Store.LIDs, client.SendAppState, target, request.LabelID, labeled); err != nil {
		return domainChat.LabelChatResponse{}, err
	}
	return domainChat.LabelChatResponse{ChatJID: request.ChatJID, LabelID: request.LabelID, Labeled: labeled}, nil
}

func (service serviceChat) sendLabelChat(ctx context.Context, lids store.LIDStore, send appStateSender, target types.JID, labelID string, labeled bool) error {
	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return domainChatStorage.ErrMissingDeviceContext
	}
	labels, err := service.chatStorageRepo.ListLabels(deviceID)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(labels, func(label domainChatStorage.Label) bool { return label.ID == labelID })
	if i < 0 || labels[i].Deleted {
		return pkgError.ErrLabelNotFound
	}
	if !slices.Contains(chatLabelTypes, labels[i].Type) {
		return pkgError.ValidationError("label " + labelID + " is the built-in WhatsApp list " + labels[i].Type + "; chats cannot be labeled with it")
	}
	target = target.ToNonAD()
	other, err := whatsapp.CounterpartJID(ctx, lids, target)
	if err != nil {
		return err
	}
	patch := appstate.BuildLabelChat(target, labelID, labeled)
	patch.Timestamp = time.Now()
	row := domainChatStorage.ChatLabel{ChatJID: target.String(), LabelID: labelID, UpdatedAt: patch.Timestamp.UnixMilli()}
	if !other.IsEmpty() {
		other = other.ToNonAD()
		row.AliasJID = other.String()
		// Remove both independent associations, even if only one is currently visible.
		if !labeled {
			patch.Mutations = append(patch.Mutations, appstate.BuildLabelChat(other, labelID, false).Mutations...)
		}
	}
	if err := send(ctx, patch); err != nil {
		whatsapp.MarkLabelsStale(deviceID)
		return err
	}
	for range patch.Mutations {
		if err := service.chatStorageRepo.SetChatLabel(deviceID, row, labeled); err != nil {
			whatsapp.MarkLabelsStale(deviceID)
			return fmt.Errorf("WhatsApp accepted the label change but local storage failed: %w", err)
		}
		row.ChatJID, row.AliasJID = row.AliasJID, row.ChatJID
	}
	return nil
}
