# Domain contracts

These packages define request/response DTOs and usecase/storage interfaces.
Validation, SQL, transport parsing, and WhatsApp operations belong in other layers.

- Send DTOs live in `send/`; retain `BaseRequest` where chat/contact targeting uses
  it. `send/interfaces.go` composes the smaller sender interfaces into `ISendUsecase`.
- `send.IBlastUsecase` handles multipart CSV previews, creation and slot-scoped
  controls. Keep the account JID, request digest and managed asset paths in
  chat storage. A paired preview exposes `sender_ref` for a conditional create.
  Keep internal reservation and restriction states out of public results.
- `user.IUserUsecase` includes detailed contact listing and all blocklist methods.
  Register these v10 routes unconditionally so missing methods fail at compile time.
- Preserve JSON and form tags across REST, MCP, views, docs, and tests. Optional
  `ReplyMessageID *string` remains `reply_message_id`; boolean filters use `*bool`
  when omitted and `false` have different meanings.
- Existing multipart and whatsmeow types may remain in contracts that need them;
  do not spread protocol dependencies into unrelated DTOs.
- `chatstorage/chatstorage.go` holds storage entities, including Chatwoot links and
  retry events. Preserve `DeviceID` throughout message, chat, and edit flows; these
  Chatwoot entities are persistence contracts, not REST API payloads. Keep
  `IChatStorageRepository` free of WhatsApp protocol types. Map those to entities
  in `infrastructure/whatsapp` and share the pure `MessageAuthorMatches` rule.
- Use `newsletter.Metadata` for channel detail and list responses. Preserve
  string timestamps and counts, nullable pictures and base64 hashes when mapping
  from the pinned WhatsApp types.
- For repository changes, use `chatstorage/interfaces.go` and the linked
  [storage guide](../infrastructure/chatstorage/AGENTS.md). User/device lookups use
  `GetMessageByIDAndDevice`; chat-specific lookups can use `GetMessageByIDChatAndDevice`.
  Global methods need an explicitly global caller contract. Keep storage dependencies
  narrow at the consumer, as in Chatwoot's `registryStore` and `historyStore`.
