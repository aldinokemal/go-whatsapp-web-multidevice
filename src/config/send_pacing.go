package config

import (
	"fmt"
	"strconv"
	"strings"
)

// Opt-in send pacing. Each list holds one limit per UTC day of the device
// slot's age, starting with the day it was created; the last entry applies
// from then on. There are no default limits: WhatsApp publishes no thresholds,
// so the operator chooses them.
var (
	SendPacingEnabled       = false
	SendPacingDailyLimits   []int // sends per UTC day
	SendPacingNewChatLimits []int // new direct conversations per UTC day; empty means no cap
)

// ParseSendPacingLimits parses a comma-separated list of positive whole numbers.
func ParseSendPacingLimits(raw string) ([]int, error) {
	parts := strings.Split(raw, ",")
	limits := make([]int, len(parts))
	for i, part := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 {
			return nil, fmt.Errorf("entry %d (%q) must be a whole number of at least 1", i+1, part)
		}
		limits[i] = n
	}
	return limits, nil
}

// SendPacingLimit returns the limit for a slot that is ageDays UTC days old.
func SendPacingLimit(limits []int, ageDays int) int {
	return limits[min(max(ageDays, 0), len(limits)-1)]
}
