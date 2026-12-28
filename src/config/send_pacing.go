package config

import (
	"fmt"
	"strconv"
	"strings"
)

// Each list starts on the UTC day the number paired with this slot.
// The last limit repeats. Operators choose their own limits.
var (
	SendPacingEnabled       = false
	SendPacingPerMinute     int   // sends per minute, 0 disables this cap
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

// SendPacingLimit takes the number of UTC days since pairing.
func SendPacingLimit(limits []int, ageDays int) int {
	return limits[min(max(ageDays, 0), len(limits)-1)]
}
