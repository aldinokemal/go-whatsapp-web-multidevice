package cmd

import (
	"testing"

	"github.com/aldinokemal/go-whatsapp-web-multidevice/config"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadSendPacingConfig(t *testing.T) {
	viper.AutomaticEnv()

	for _, tc := range []struct {
		name, enabled, daily, newChats string
		args                           []string
		wantEnabled                    bool
		wantDaily, wantNewChats        []int
		wantErr                        string
	}{
		{name: "off by default"},
		{name: "environment", enabled: "true", daily: "20, 40,80", newChats: "5,10", wantEnabled: true, wantDaily: []int{20, 40, 80}, wantNewChats: []int{5, 10}},
		{name: "zero turns the new conversation cap off", enabled: "true", daily: "20", newChats: "0", wantEnabled: true, wantDaily: []int{20}},
		{name: "flags override the environment", enabled: "false", daily: "20", newChats: "5",
			args: []string{"--send-pacing-enabled=true", "--send-pacing-daily-limits=30,60", "--send-pacing-new-chat-limits=0"}, wantEnabled: true, wantDaily: []int{30, 60}},
		{name: "enabled without a daily limit", enabled: "true", newChats: "5",
			wantErr: "send pacing needs WHATSAPP_SEND_PACING_DAILY_LIMITS or --send-pacing-daily-limits"},
		{name: "malformed flag", args: []string{"--send-pacing-enabled", "--send-pacing-daily-limits=20,,40"},
			wantErr: `WHATSAPP_SEND_PACING_DAILY_LIMITS or --send-pacing-daily-limits: entry 2 ("") must be a whole number of at least 1`},
		{name: "a typo is rejected even while pacing is off", daily: "20;40",
			wantErr: `WHATSAPP_SEND_PACING_DAILY_LIMITS or --send-pacing-daily-limits: entry 1 ("20;40") must be a whole number of at least 1`},
		{name: "zero is not a daily limit", enabled: "true", daily: "0",
			wantErr: `WHATSAPP_SEND_PACING_DAILY_LIMITS or --send-pacing-daily-limits: entry 1 ("0") must be a whole number of at least 1`},
		{name: "negative new conversation limit", newChats: "5,-1",
			wantErr: `WHATSAPP_SEND_PACING_NEW_CHAT_LIMITS or --send-pacing-new-chat-limits: entry 2 ("-1") must be a whole number of at least 1`},
		{name: "malformed switch", enabled: "yes please", wantErr: "WHATSAPP_SEND_PACING_ENABLED must be true or false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enabled, daily, newChats := config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits
			rawDaily, rawNewChats := sendPacingDaily, sendPacingNewChats
			t.Cleanup(func() {
				config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits = enabled, daily, newChats
				sendPacingDaily, sendPacingNewChats = rawDaily, rawNewChats
			})
			t.Setenv("WHATSAPP_SEND_PACING_ENABLED", tc.enabled)
			t.Setenv("WHATSAPP_SEND_PACING_DAILY_LIMITS", tc.daily)
			t.Setenv("WHATSAPP_SEND_PACING_NEW_CHAT_LIMITS", tc.newChats)

			// The same flags as rootCmd, on a command of the test's own, so a
			// parsed flag does not stay marked as changed for other tests.
			cmd := &cobra.Command{}
			cmd.PersistentFlags().BoolVar(&config.SendPacingEnabled, "send-pacing-enabled", false, "")
			cmd.PersistentFlags().StringVar(&sendPacingDaily, "send-pacing-daily-limits", "", "")
			cmd.PersistentFlags().StringVar(&sendPacingNewChats, "send-pacing-new-chat-limits", "", "")
			require.NoError(t, cmd.ParseFlags(tc.args))

			err := loadSendPacingConfig(cmd)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantEnabled, config.SendPacingEnabled)
			assert.Equal(t, tc.wantDaily, config.SendPacingDailyLimits)
			assert.Equal(t, tc.wantNewChats, config.SendPacingNewChatLimits)
		})
	}
	// The limit for an age saturates at the last entry.
	assert.Equal(t, []int{20, 40, 80, 80}, []int{
		config.SendPacingLimit([]int{20, 40, 80}, -1), config.SendPacingLimit([]int{20, 40, 80}, 1),
		config.SendPacingLimit([]int{20, 40, 80}, 2), config.SendPacingLimit([]int{20, 40, 80}, 400),
	})
}
