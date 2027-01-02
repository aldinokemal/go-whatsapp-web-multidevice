package chatwoot

import (
	"testing"

	domainChatStorage "github.com/aldinokemal/go-whatsapp-web-multidevice/domains/chatstorage"
	"github.com/stretchr/testify/assert"
)

func TestWithoutDualUploadCopiesKeepsParentsAndClips(t *testing.T) {
	parent := &domainChatStorage.Message{ID: "P"}
	hdCopy := &domainChatStorage.Message{ID: "HD", ContextMetadata: `{"association":{"type":"hd_image_dual_upload","parent_id":"P"}}`}
	clip := &domainChatStorage.Message{ID: "CLIP", ContextMetadata: `{"association":{"type":"motion_photo","parent_id":"P"}}`}
	reply := &domainChatStorage.Message{ID: "R", ContextMetadata: `{"replied_to_id":"P"}`}
	messages := []*domainChatStorage.Message{parent, hdCopy, clip, reply}

	assert.Equal(t, []*domainChatStorage.Message{parent, clip, reply}, withoutDualUploadCopies(messages))
	assert.Len(t, messages, 4, "the stored slice is left as it was")
	assert.Same(t, hdCopy, messages[1])
}
