package config

var (
	// MCP OAuth is opt-in. When enabled, the REST process embeds an OAuth 2.1
	// authorization server for the MCP endpoint while keeping Basic Auth as a
	// backward-compatible MCP authentication method.
	McpOAuthEnabled     = false
	McpOAuthIssuerURL   = ""
	McpOAuthResourceURL = ""
	// A blank override follows a PostgreSQL DB_URI or uses storages/oauth.db.
	McpOAuthDBURI = ""
)
