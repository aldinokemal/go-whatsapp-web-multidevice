package whatsapp

import (
	"context"
	"strings"
	"sync"
	"time"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/sirupsen/logrus"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

// Coalesce a history burst into one request per account. A new request supersedes
// old work on reconnect and reads the remaining placeholders from storage.
type groupBackfill func() (more bool, err error)

var (
	groupBackfillMu sync.Mutex
	groupBackfills  = make(map[string]groupBackfill)
)

func scheduleGroupBackfill(ctx context.Context, client *whatsmeow.Client, repo domainChatStorage.IChatStorageRepository) {
	instance, _ := DeviceFromContext(ctx)
	deviceID := groupNameCacheDeviceID(client)
	if deviceID == "" || instance == nil || repo == nil || !client.IsLoggedIn() {
		return
	}
	var missing []string
	queueGroupBackfill(deviceID, func() (bool, error) {
		if !client.IsConnected() || !client.IsLoggedIn() || groupNameCacheDeviceID(client) != deviceID {
			return false, nil
		}
		// Keep individual lookups on the same client even if the slot re-pairs.
		device := instance.eventDevice(client)
		if device == nil || device.JID() != deviceID {
			return false, nil
		}
		ctx, cancel := context.WithTimeout(ContextWithDevice(context.Background(), device), 30*time.Second)
		defer cancel()
		var err error
		missing, err = backfillGroupSubjects(ctx, repo, client.GetJoinedGroups, missing)
		return len(missing) > 0, err
	})
}

func queueGroupBackfill(deviceID string, fill groupBackfill) {
	groupBackfillMu.Lock()
	defer groupBackfillMu.Unlock()
	if _, scheduled := groupBackfills[deviceID]; !scheduled {
		time.AfterFunc(20*time.Second, func() { runGroupBackfill(deviceID, nil) })
	}
	groupBackfills[deviceID] = fill
}

func runGroupBackfill(deviceID string, resume groupBackfill) {
	groupBackfillMu.Lock()
	fill := groupBackfills[deviceID]
	fresh := fill != nil
	if !fresh {
		fill = resume
	}
	if fill == nil {
		delete(groupBackfills, deviceID)
		groupBackfillMu.Unlock()
		return
	}
	groupBackfills[deviceID] = nil
	groupBackfillMu.Unlock()

	more, err := fill()
	if err != nil {
		logrus.Warnf("Failed to fill missing group subjects: %v", err)
		more = fresh // retry a failed list once
	}
	if !more {
		fill = nil
	}
	time.AfterFunc(5*time.Minute, func() { runGroupBackfill(deviceID, fill) })
}

func backfillGroupSubjects(ctx context.Context, repo domainChatStorage.IChatStorageRepository, joined func(context.Context) ([]*types.GroupInfo, error), missing []string) ([]string, error) {
	device, _ := DeviceFromContext(ctx)
	if device == nil || device.JID() == "" {
		return nil, nil
	}
	deviceID := device.JID()
	if missing == nil {
		chats, err := repo.GetChats(&domainChatStorage.ChatFilter{DeviceID: deviceID, UnnamedGroups: true})
		if err != nil || len(chats) == 0 {
			return nil, err
		}
		groups, err := joined(ctx)
		if err != nil || groupNameCacheDeviceID(device.GetClient()) != deviceID {
			return nil, err
		}
		names := make(map[string]string, len(groups))
		for _, group := range groups {
			if group != nil {
				names[group.JID.ToNonAD().String()] = strings.TrimSpace(group.Name)
			}
		}
		for _, chat := range chats {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if name, found := names[chat.JID]; !found {
				missing = append(missing, chat.JID)
			} else if name != "" {
				groupNameCacheKey{deviceID, chat.JID}.fill(repo, name)
			}
		}
	}

	// A group omitted from the list may still be joined. Keep only the untried
	// JIDs for the next pass so a left or deleted group cannot block the rest.
	for i := 0; i < 10 && len(missing) > 0 && ctx.Err() == nil; i++ {
		if groupNameCacheDeviceID(device.GetClient()) != deviceID {
			return nil, nil
		}
		raw := missing[0]
		missing = missing[1:]
		jid, err := types.ParseJID(raw)
		if err != nil {
			continue
		}
		if name := ResolveGroupSubject(ctx, jid); name != "" {
			groupNameCacheKey{deviceID, raw}.fill(repo, name)
		}
	}
	return missing, nil
}
