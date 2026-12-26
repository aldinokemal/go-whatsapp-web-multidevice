package app

import (
	"context"
	"time"

	"go.mau.fi/whatsmeow/types"
)

type IAppUsecase interface {
	Login(ctx context.Context, deviceID string) (response LoginResponse, err error)
	LoginWithCode(ctx context.Context, deviceID string, phoneNumber string) (loginCode string, err error)
	PasskeyChallenge(ctx context.Context, deviceID string) (response PasskeyChallengeResponse, err error)
	PasskeyResponse(ctx context.Context, deviceID string, assertion *types.WebAuthnResponse) (err error)
	PasskeyConfirm(ctx context.Context, deviceID string) (err error)
	Logout(ctx context.Context, deviceID string) (err error)
	Reconnect(ctx context.Context, deviceID string) (err error)
	// ConnectIfOffline connects a paired device and leaves an open connection alone.
	ConnectIfOffline(ctx context.Context, deviceID string) (err error)
	Status(ctx context.Context, deviceID string) (StatusResponse, error)
	FetchDevices(ctx context.Context) (response []DevicesResponse, err error)
}

type StatusResponse struct {
	DeviceID    string `json:"device_id"`
	IsConnected bool   `json:"is_connected"`
	IsLoggedIn  bool   `json:"is_logged_in"`
	JID         string `json:"jid"`
	IsBusiness  bool   `json:"is_business"`
}

type DevicesResponse struct {
	Name   string `json:"name"`
	Device string `json:"device"`
	JID    string `json:"jid"`
}

type LoginResponse struct {
	ImagePath string        `json:"image_path"`
	Duration  time.Duration `json:"duration"`
	Code      string        `json:"code"`
}

type PasskeyChallengeResponse struct {
	Status        string                   `json:"status"` // "none" | "awaiting_response" | "awaiting_confirmation"
	Challenge     *types.WebAuthnPublicKey `json:"challenge,omitempty"`
	Code          string                   `json:"code,omitempty"`
	SkipHandoffUX bool                     `json:"skip_handoff_ux,omitempty"`
}
