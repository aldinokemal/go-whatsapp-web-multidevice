# Domain contracts

These packages define request/response DTOs and usecase/storage interfaces.
Validation, SQL, transport parsing, and WhatsApp operations belong in other layers.

- Send DTOs live in `send/`; retain `BaseRequest` where chat/contact targeting uses
  it. `send/interfaces.go` composes the smaller sender interfaces into `ISendUsecase`.
- Preserve JSON and form tags across REST, MCP, UI clients, docs, and tests. Optional
  `ReplyMessageID *string` remains `reply_message_id`; boolean filters use `*bool`
  when omitted and `false` have different meanings.
- Use the offset page contract in [pagination/page.go](pagination/page.go):
  `data` is an array (including when empty), and `pagination` carries
  `limit`, `offset` and the total for the same scope and filters. Newsletter
  directory and message reads use their native cursor or exclusive server ID.
  Keep integer widths for totals, offsets, message IDs, counters and `since`
  aligned with the wire contract when changing OpenAPI or regenerating SDKs.
- Existing multipart and whatsmeow types may remain in contracts that need them;
  do not spread protocol dependencies into unrelated DTOs.
- `chatstorage/chatstorage.go` holds storage entities, including Chatwoot links and
  retry events. Preserve `DeviceID` throughout message, chat, and edit flows; these
  Chatwoot entities are persistence contracts, not REST API payloads.
- For repository changes, use `chatstorage/interfaces.go` and the linked
  [storage guide](../infrastructure/chatstorage/AGENTS.md). User/device lookups use
  `GetMessageByIDAndDevice`; chat-specific lookups can use `GetMessageByIDChatAndDevice`.
  Global methods need an explicitly global caller contract.
