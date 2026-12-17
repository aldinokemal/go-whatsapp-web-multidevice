package mcp

import (
	"encoding/json"
	"testing"

	mcpg "github.com/mark3labs/mcp-go/mcp"
	"github.com/stretchr/testify/require"
)

func TestNewsletterUpdateSincePreservesIntegerSeconds(t *testing.T) {
	for _, test := range []struct {
		argument string
		want     int64
	}{
		{"0.0", 0},
		{"2.5e1", 25},
		{"2147483648", 2147483648},
		{"9.007199254740993e15", 9007199254740993},
	} {
		var req mcpg.CallToolRequest
		require.NoError(t, json.Unmarshal([]byte(`{"params":{"arguments":{"since":`+test.argument+`}}}`), &req))
		got, err := newsletterUpdateSince(req)
		require.NoError(t, err)
		require.Equal(t, test.want, got)
	}
}

func TestNewsletterUpdateSinceRejectsFractionBelowFloatPrecision(t *testing.T) {
	var req mcpg.CallToolRequest
	require.NoError(t, json.Unmarshal([]byte(`{"params":{"arguments":{"since":1e-400}}}`), &req))
	_, err := newsletterUpdateSince(req)
	require.Error(t, err)
}
