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
		perMinute                      string
		args                           []string
		wantEnabled                    bool
		wantPerMinute                  int
		wantDaily, wantNewChats        []int
		wantErr                        string
	}{
		{name: "off by default"},
		{name: "environment", enabled: "true", daily: "20, 40,80", newChats: "5,10", wantEnabled: true, wantDaily: []int{20, 40, 80}, wantNewChats: []int{5, 10}},
		{name: "per minute with daily limits", enabled: "true", perMinute: "15", daily: "300", newChats: "30",
			wantEnabled: true, wantPerMinute: 15, wantDaily: []int{300}, wantNewChats: []int{30}},
		{name: "minute cap alone does not enable pacing", perMinute: "15", wantPerMinute: 15},
		{name: "flag can disable the minute cap", perMinute: "15", args: []string{"--send-pacing-per-minute=0"}},
		{name: "explicit minute cap overrides invalid environment", perMinute: "invalid", args: []string{"--send-pacing-per-minute=15"}, wantPerMinute: 15},
		{name: "malformed minute cap", perMinute: "15,30",
			wantErr: `WHATSAPP_SEND_PACING_PER_MINUTE must be a whole number, got "15,30"`},
		{name: "negative minute cap", perMinute: "-1",
			wantErr: "WHATSAPP_SEND_PACING_PER_MINUTE or --send-pacing-per-minute must be at least 0"},
		{name: "negative minute cap flag", args: []string{"--send-pacing-per-minute=-1"},
			wantErr: "WHATSAPP_SEND_PACING_PER_MINUTE or --send-pacing-per-minute must be at least 0"},
		{name: "zero turns the new conversation cap off", enabled: "true", daily: "20", newChats: "0", wantEnabled: true, wantDaily: []int{20}},
		{name: "flags override the environment", enabled: "false", daily: "20", newChats: "5",
			args: []string{"--send-pacing-enabled=true", "--send-pacing-daily-limits=30,60", "--send-pacing-new-chat-limits=0"}, wantEnabled: true, wantDaily: []int{30, 60}},
		{name: "enabled without a daily limit", enabled: "true", perMinute: "15", newChats: "5",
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
			perMinute := config.SendPacingPerMinute
			rawDaily, rawNewChats := sendPacingDaily, sendPacingNewChats
			t.Cleanup(func() {
				config.SendPacingEnabled, config.SendPacingDailyLimits, config.SendPacingNewChatLimits = enabled, daily, newChats
				config.SendPacingPerMinute = perMinute
				sendPacingDaily, sendPacingNewChats = rawDaily, rawNewChats
			})
			t.Setenv("WHATSAPP_SEND_PACING_ENABLED", tc.enabled)
			t.Setenv("WHATSAPP_SEND_PACING_PER_MINUTE", tc.perMinute)
			t.Setenv("WHATSAPP_SEND_PACING_DAILY_LIMITS", tc.daily)
			t.Setenv("WHATSAPP_SEND_PACING_NEW_CHAT_LIMITS", tc.newChats)

			// The same flags as rootCmd, on a command of the test's own, so a
			// parsed flag does not stay marked as changed for other tests.
			cmd := &cobra.Command{}
			cmd.PersistentFlags().BoolVar(&config.SendPacingEnabled, "send-pacing-enabled", false, "")
			cmd.PersistentFlags().IntVar(&config.SendPacingPerMinute, "send-pacing-per-minute", 0, "")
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
			assert.Equal(t, tc.wantPerMinute, config.SendPacingPerMinute)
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
