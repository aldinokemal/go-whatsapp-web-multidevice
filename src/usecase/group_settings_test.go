package usecase

import (
	"testing"

	domainGroup "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/group"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/types"
)

func TestApplyCreateGroupSettings(t *testing.T) {
	on, off := true, false

	t.Run("omitted settings keep whatsmeow defaults", func(t *testing.T) {
		req := whatsmeow.ReqCreateGroup{Name: "G"}
		applyCreateGroupSettings(&req, domainGroup.CreateGroupRequest{Title: "G"})
		if req.IsAnnounce || req.IsLocked || req.IsJoinApprovalRequired || req.MemberAddMode != "" {
			t.Fatalf("expected defaults, got %+v", req)
		}
	})

	t.Run("sent settings are copied", func(t *testing.T) {
		req := whatsmeow.ReqCreateGroup{Name: "G"}
		applyCreateGroupSettings(&req, domainGroup.CreateGroupRequest{
			Title: "G", Announce: &on, Locked: &on, JoinApproval: &on, MemberAddMode: "admin_add",
		})
		if !req.IsAnnounce || !req.IsLocked || !req.IsJoinApprovalRequired {
			t.Fatalf("expected announce, locked and join approval on, got %+v", req)
		}
		if req.MemberAddMode != types.GroupMemberAddModeAdmin {
			t.Fatalf("expected admin_add, got %q", req.MemberAddMode)
		}
	})

	t.Run("explicit false stays false", func(t *testing.T) {
		req := whatsmeow.ReqCreateGroup{Name: "G"}
		applyCreateGroupSettings(&req, domainGroup.CreateGroupRequest{Title: "G", Locked: &off, JoinApproval: &off})
		if req.IsLocked || req.IsJoinApprovalRequired {
			t.Fatalf("expected locked and join approval off, got %+v", req)
		}
	})
}
