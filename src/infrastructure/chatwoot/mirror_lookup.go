package chatwoot

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// A lost create response can leave an outgoing message without a local link.
// Chatwoot lists conversation messages in pages of 20, using before=<id>.
func (c *Client) findOutgoingMirror(endpoint string, conversationID int, sourceID string, queuedAt time.Time) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	before := 0
	for {
		url := endpoint
		if before != 0 {
			url += "?before=" + strconv.Itoa(before)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return 0, err
		}
		req.Header.Set(apiTokenHeader, c.APIToken)
		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			return 0, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			// A failed read says nothing about delivery or attachment validity.
			// Keep the job regardless of the HTTP status until lookup works.
			return 0, fmt.Errorf("cannot reconcile outgoing Chatwoot message: lookup returned HTTP %d", resp.StatusCode)
		}
		var page struct {
			Payload []struct {
				ID             int    `json:"id"`
				InboxID        int    `json:"inbox_id"`
				ConversationID int    `json:"conversation_id"`
				MessageType    int    `json:"message_type"`
				SourceID       string `json:"source_id"`
				CreatedAt      int64  `json:"created_at"`
			} `json:"payload"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil || page.Payload == nil {
			return 0, fmt.Errorf("cannot read Chatwoot conversation %d message list", conversationID)
		}
		if len(page.Payload) == 0 {
			return 0, nil
		}
		// Compare in Chatwoot's clock domain and allow for rounding and transit.
		// Without a valid server date, continue to the end of the history.
		serverTime, err := http.ParseTime(resp.Header.Get("Date"))
		cutoff := serverTime.Add(-time.Since(queuedAt) - time.Minute).Unix()
		olderPage := err == nil
		oldestID := page.Payload[0].ID
		for _, msg := range page.Payload {
			if msg.ID <= 0 || (before > 0 && msg.ID >= before) {
				return 0, fmt.Errorf("invalid Chatwoot conversation %d message cursor", conversationID)
			}
			if msg.InboxID == c.InboxID && msg.ConversationID == conversationID && msg.MessageType == 1 && msg.SourceID == sourceID {
				return msg.ID, nil
			}
			oldestID = min(oldestID, msg.ID)
			olderPage = olderPage && msg.CreatedAt > 0 && msg.CreatedAt < cutoff
		}
		if olderPage {
			return 0, nil
		}
		before = oldestID
	}
}
