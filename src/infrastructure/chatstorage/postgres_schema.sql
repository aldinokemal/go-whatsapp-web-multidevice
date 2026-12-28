-- The C-collated time columns preserve UTC nanoseconds. See scanTime.
CREATE TABLE chats (
    jid TEXT NOT NULL,
    device_id TEXT NOT NULL DEFAULT '',
    name TEXT NOT NULL,
    last_message_time TEXT COLLATE "C" NOT NULL,
    ephemeral_expiration BIGINT DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    archived BOOLEAN DEFAULT FALSE,
    PRIMARY KEY (jid, device_id)
);
CREATE INDEX idx_chats_last_message ON chats(last_message_time);
CREATE INDEX idx_chats_name ON chats(name);
CREATE INDEX idx_chats_device_activity ON chats(device_id, last_message_time DESC, jid, archived);

CREATE TABLE messages (
    id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    device_id TEXT NOT NULL DEFAULT '',
    sender TEXT NOT NULL,
    content TEXT,
    timestamp TEXT COLLATE "C" NOT NULL,
    is_from_me BOOLEAN DEFAULT FALSE,
    media_type TEXT,
    filename TEXT,
    url TEXT,
    media_key BYTEA,
    file_sha256 BYTEA,
    file_enc_sha256 BYTEA,
    file_length BIGINT DEFAULT 0,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    call_metadata TEXT DEFAULT '',
    referral_metadata TEXT DEFAULT '',
    direct_path TEXT DEFAULT '',
    context_metadata TEXT DEFAULT '',
    has_edits BOOLEAN NOT NULL DEFAULT FALSE,
    PRIMARY KEY (id, chat_jid, device_id)
);
CREATE INDEX idx_messages_chat_jid ON messages(chat_jid);
CREATE INDEX idx_messages_device ON messages(device_id);
CREATE INDEX idx_messages_timestamp ON messages(timestamp);
CREATE INDEX idx_messages_media_type ON messages(media_type);
CREATE INDEX idx_messages_sender ON messages(sender);
CREATE INDEX idx_messages_chat_device_timestamp ON messages(chat_jid, device_id, timestamp);
CREATE INDEX idx_messages_device_calls ON messages(device_id, timestamp DESC, id DESC, chat_jid) WHERE media_type = 'call';

CREATE TABLE devices (
    device_id TEXT PRIMARY KEY,
    display_name TEXT DEFAULT '',
    jid TEXT DEFAULT '',
    created_at TEXT COLLATE "C" NOT NULL,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    webhook_url TEXT DEFAULT NULL,
    webhook_secret TEXT DEFAULT '',
    webhook_events TEXT DEFAULT '',
    webhook_insecure_skip_verify BOOLEAN DEFAULT FALSE,
    ad_jid TEXT DEFAULT '',
    webhook_headers TEXT DEFAULT '',
    proxy_url TEXT DEFAULT ''
);
CREATE INDEX idx_devices_created_at ON devices(created_at);

CREATE TABLE message_reactions (
    message_id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    device_id TEXT NOT NULL DEFAULT '',
    reactor_jid TEXT NOT NULL,
    emoji TEXT NOT NULL DEFAULT '',
    is_from_me BOOLEAN DEFAULT FALSE,
    reaction_timestamp TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (message_id, reactor_jid, device_id)
);
CREATE INDEX idx_message_reactions_lookup ON message_reactions(device_id, chat_jid, message_id);

CREATE TABLE message_edits (
    original_message_id TEXT NOT NULL,
    edit_event_id TEXT NOT NULL,
    chat_jid TEXT NOT NULL,
    device_id TEXT NOT NULL DEFAULT '',
    editor TEXT DEFAULT '',
    previous_content TEXT DEFAULT '',
    new_content TEXT DEFAULT '',
    edited_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (original_message_id, edit_event_id, device_id),
    FOREIGN KEY (original_message_id, chat_jid, device_id) REFERENCES messages(id, chat_jid, device_id) ON DELETE CASCADE
);
CREATE INDEX idx_message_edits_original ON message_edits(original_message_id);
CREATE INDEX idx_message_edits_device ON message_edits(device_id);
CREATE INDEX idx_message_edits_edited_at ON message_edits(edited_at);

CREATE TABLE chatwoot_message_links (
    device_id TEXT NOT NULL DEFAULT '',
    wa_message_id TEXT NOT NULL,
    wa_chat_jid TEXT NOT NULL DEFAULT '',
    chatwoot_message_id BIGINT NOT NULL DEFAULT 0,
    chatwoot_conversation_id BIGINT NOT NULL DEFAULT 0,
    chatwoot_inbox_id BIGINT NOT NULL DEFAULT 0,
    chatwoot_contact_inbox_source_id TEXT NOT NULL DEFAULT '',
    source_id TEXT NOT NULL DEFAULT '',
    direction TEXT NOT NULL DEFAULT '',
    is_read BOOLEAN DEFAULT FALSE,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    chatwoot_config_id BIGINT NOT NULL DEFAULT 0,
    chatwoot_account_id BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (device_id, wa_message_id)
);
CREATE INDEX idx_chatwoot_links_chatwoot_id ON chatwoot_message_links(device_id, chatwoot_message_id);
CREATE INDEX idx_chatwoot_links_source_id ON chatwoot_message_links(device_id, source_id);
CREATE INDEX idx_chatwoot_links_conversation ON chatwoot_message_links(chatwoot_conversation_id, updated_at);
CREATE INDEX idx_chatwoot_links_unread ON chatwoot_message_links(device_id, wa_chat_jid, direction, is_read, updated_at, created_at);
CREATE INDEX idx_chatwoot_links_conversation_account ON chatwoot_message_links(chatwoot_conversation_id, chatwoot_account_id, updated_at);
CREATE INDEX idx_chatwoot_links_config ON chatwoot_message_links(chatwoot_config_id);

CREATE TABLE chatwoot_forward_queue (
    id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    device_id TEXT NOT NULL DEFAULT '',
    event_name TEXT NOT NULL DEFAULT '',
    wa_message_id TEXT NOT NULL DEFAULT '',
    payload_json TEXT NOT NULL DEFAULT '',
    attempts INTEGER NOT NULL DEFAULT 0,
    last_error TEXT NOT NULL DEFAULT '',
    next_attempt_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(device_id, event_name, wa_message_id)
);
CREATE INDEX idx_chatwoot_forward_queue_due ON chatwoot_forward_queue(next_attempt_at, id);

CREATE TABLE chatwoot_device_configs (
    id BIGINT GENERATED BY DEFAULT AS IDENTITY PRIMARY KEY,
    device_id TEXT NOT NULL DEFAULT '',
    device_jid TEXT NOT NULL DEFAULT '',
    chatwoot_url TEXT NOT NULL DEFAULT '',
    account_id BIGINT NOT NULL DEFAULT 0,
    inbox_id BIGINT NOT NULL DEFAULT 0,
    api_token TEXT NOT NULL DEFAULT '',
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    webhook_secret TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX idx_chatwoot_device_configs_device ON chatwoot_device_configs(device_id);
CREATE UNIQUE INDEX idx_chatwoot_device_configs_jid ON chatwoot_device_configs(device_jid) WHERE device_jid <> '';
CREATE UNIQUE INDEX idx_chatwoot_device_configs_inbox ON chatwoot_device_configs(chatwoot_url, account_id, inbox_id);

CREATE TABLE poll_definitions (
    device_id TEXT NOT NULL DEFAULT '',
    chat_jid TEXT NOT NULL,
    poll_message_id TEXT NOT NULL,
    question TEXT NOT NULL DEFAULT '',
    options_json TEXT NOT NULL DEFAULT '[]',
    selectable_option_count INTEGER NOT NULL DEFAULT 0,
    version TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TEXT COLLATE "C" NOT NULL,
    PRIMARY KEY (device_id, chat_jid, poll_message_id)
);

CREATE TABLE scheduled_sends (
    id TEXT PRIMARY KEY,
    device_id TEXT NOT NULL,
    message_type TEXT NOT NULL,
    payload_json TEXT NOT NULL,
    assets_json TEXT NOT NULL DEFAULT '{}',
    phone TEXT NOT NULL DEFAULT '',
    summary TEXT NOT NULL DEFAULT '',
    scheduled_at TIMESTAMPTZ NOT NULL,
    next_run_at TIMESTAMPTZ NOT NULL,
    timezone TEXT NOT NULL,
    recurrence TEXT NOT NULL DEFAULT 'once',
    weekdays_json TEXT NOT NULL DEFAULT '[]',
    day_of_month INTEGER NOT NULL DEFAULT 0,
    end_at TIMESTAMPTZ NULL,
    occurrence_limit INTEGER NOT NULL DEFAULT 0,
    occurrence_count INTEGER NOT NULL DEFAULT 0,
    attempts INTEGER NOT NULL DEFAULT 0,
    status TEXT NOT NULL DEFAULT 'active',
    lease_token TEXT NOT NULL DEFAULT '',
    lease_until TIMESTAMPTZ NULL,
    last_run_at TIMESTAMPTZ NULL,
    last_message_id TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMPTZ DEFAULT CURRENT_TIMESTAMP,
    pending_message_id TEXT NOT NULL DEFAULT '',
    legacy_attempt_unknown BOOLEAN NOT NULL DEFAULT FALSE,
    pending_poll_secret BYTEA
);
CREATE INDEX idx_scheduled_sends_due ON scheduled_sends(status, next_run_at);
CREATE INDEX idx_scheduled_sends_device ON scheduled_sends(device_id, status, next_run_at);

CREATE TABLE blasts (
    id TEXT PRIMARY KEY NOT NULL,
    device_id TEXT NOT NULL,
    account TEXT NOT NULL,
    name TEXT NOT NULL,
    message_type TEXT NOT NULL,
    asset_json TEXT NOT NULL,
    request_hash TEXT NOT NULL,
    interval_seconds INTEGER NOT NULL CHECK(interval_seconds BETWEEN 2 AND 60),
    scheduled_at TEXT COLLATE "C" NOT NULL,
    created_at TEXT COLLATE "C" NOT NULL,
    updated_at TEXT COLLATE "C" NOT NULL,
    status TEXT NOT NULL DEFAULT 'queued',
    last_error TEXT NOT NULL DEFAULT '',
    pending INTEGER NOT NULL,
    sending INTEGER NOT NULL DEFAULT 0,
    sent INTEGER NOT NULL DEFAULT 0,
    failed INTEGER NOT NULL DEFAULT 0,
    unknown INTEGER NOT NULL DEFAULT 0,
    cancelled INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_blasts_device ON blasts(device_id, created_at DESC, id);
CREATE INDEX idx_blasts_queue ON blasts(device_id, (sending+sent+failed+unknown>0) DESC, scheduled_at, created_at, id) WHERE status IN ('queued','running','paused');
CREATE INDEX idx_blasts_due ON blasts(scheduled_at, created_at, id) WHERE status IN ('queued','running');
CREATE UNIQUE INDEX idx_blasts_sending ON blasts(account) WHERE sending = 1;

CREATE TABLE blast_cooldowns (
    account TEXT PRIMARY KEY NOT NULL,
    next_at TEXT COLLATE "C" NOT NULL
);

CREATE TABLE blast_recipients (
    blast_id TEXT NOT NULL REFERENCES blasts(id) ON DELETE CASCADE,
    row_num INTEGER NOT NULL,
    phone TEXT NOT NULL,
    message TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    message_id TEXT NOT NULL DEFAULT '',
    last_error TEXT NOT NULL DEFAULT '',
    sent_at TEXT COLLATE "C",
    resolved_jid TEXT,
    PRIMARY KEY (blast_id, row_num)
);
CREATE INDEX idx_blast_recipients_status ON blast_recipients(blast_id, status, row_num);
CREATE UNIQUE INDEX idx_blast_recipients_message ON blast_recipients(blast_id, message_id) WHERE message_id <> '';
CREATE UNIQUE INDEX idx_blast_recipients_resolved ON blast_recipients(blast_id, resolved_jid) WHERE resolved_jid IS NOT NULL;
