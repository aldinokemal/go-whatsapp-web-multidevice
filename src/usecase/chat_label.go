package usecase

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"sync"

	domainChat "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chat"
	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/domains/pagination"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/infrastructure/whatsapp"
	pkgError "github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/error"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/pkg/utils"
	"github.com/aldinokemal/go-whatsapp-web-multidevice/validations"
	"go.mau.fi/whatsmeow/appstate"
	"go.mau.fi/whatsmeow/proto/waSyncAction"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/types"
	"google.golang.org/protobuf/proto"
)

// labelWrites keeps two creates from choosing the same new label ID.
var labelWrites sync.Mutex

// labelReader returns the account's labels as WhatsApp currently has them; it
// is whatsapp.SyncLabels outside tests.
type labelReader func(context.Context) (map[string]*waSyncAction.LabelEditAction, error)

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
		labels = append(labels, domainChat.Label(label))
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
	read := func(ctx context.Context) (map[string]*waSyncAction.LabelEditAction, error) {
		return whatsapp.SyncLabels(ctx, client, service.chatStorageRepo)
	}
	labelWrites.Lock()
	defer labelWrites.Unlock()
	return service.writeLabel(ctx, read, client.SendAppState, id, name, color, deleted)
}

// writeLabel sends a label edit built from WhatsApp's current copy of the
// label and stores the result. An empty id creates a label.
func (service serviceChat) writeLabel(ctx context.Context, read labelReader, send appStateSender, id string, name *string, color *int, deleted bool) (domainChat.Label, error) {
	deviceID := storageDeviceID(ctx)
	if deviceID == "" {
		return domainChat.Label{}, domainChatStorage.ErrMissingDeviceContext
	}
	labels, err := read(ctx)
	if err != nil {
		return domainChat.Label{}, fmt.Errorf("read labels from WhatsApp: %w", err)
	}
	action := &waSyncAction.LabelEditAction{}
	if id == "" {
		id = nextLabelID(labels)
	} else if current := labels[id]; current == nil || current.GetDeleted() {
		return domainChat.Label{}, pkgError.ErrLabelNotFound
	} else {
		action = proto.Clone(current).(*waSyncAction.LabelEditAction)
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
	if err := send(ctx, patch); err != nil {
		return domainChat.Label{}, err
	}
	label := domainChat.Label{ID: id, Name: action.GetName(), Color: int(action.GetColor()), Type: action.GetType().String()}
	if deleted {
		err = service.chatStorageRepo.DeleteLabel(deviceID, id)
	} else {
		err = service.chatStorageRepo.UpsertLabel(deviceID, domainChatStorage.Label(label))
	}
	if err != nil {
		return domainChat.Label{}, fmt.Errorf("WhatsApp accepted the label change but local storage failed: %w", err)
	}
	return label, nil
}

// nextLabelID numbers a new label after every ID WhatsApp knows, deleted
// labels included, so stale chat associations of an old label never resurface.
func nextLabelID(labels map[string]*waSyncAction.LabelEditAction) string {
	next := 1
	for id := range labels {
		if n, err := strconv.Atoi(id); err == nil && n >= next {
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
	target, err := utils.ValidateJidWithLogin(client, request.ChatJID)
	if err != nil {
		return domainChat.LabelChatResponse{}, err
	}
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
	if !slices.ContainsFunc(labels, func(label domainChatStorage.Label) bool { return label.ID == labelID }) {
		return pkgError.ErrLabelNotFound
	}
	target = target.ToNonAD()
	patch := appstate.BuildLabelChat(target, labelID, labeled)
	if !labeled {
		// The phone may have labeled the chat under its other JID (usually the
		// LID). Clear both, or the label stays on the phone.
		other, err := counterpartJID(ctx, lids, target)
		if err != nil {
			return err
		}
		if !other.IsEmpty() {
			patch.Mutations = append(patch.Mutations, appstate.BuildLabelChat(other.ToNonAD(), labelID, false).Mutations...)
		}
	}
	if err := send(ctx, patch); err != nil {
		return err
	}
	if err := service.chatStorageRepo.SetChatLabel(deviceID, target.String(), labelID, labeled); err != nil {
		return fmt.Errorf("WhatsApp accepted the label change but local storage failed: %w", err)
	}
	return nil
}
