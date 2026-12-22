// Package recipes is the connection recipes Arbor ships
// (docs/2026-11-10-design-connections.md §3): a few constants per provider that an
// admin completes with the client registered there (its id, its secret by
// reference). The node loads them at boot as defaults, never over a recipe
// an admin put (catalog.ConnectionRecipes.AddConnectionRecipe).
package recipes

import "github.com/loaapp/arbor/domain"

// Shipped is every shipped recipe, by name, a fresh copy on each call.
func Shipped() []domain.ConnectionRecipe {
	out := []domain.ConnectionRecipe{
		{
			// Atlassian Cloud's REST APIs through arbor:http (OAuth 2.0 3LO):
			// the audience parameter names the API, prompt=consent asks for a
			// refresh token with offline_access.
			Name: "atlassian", Kind: domain.RecipeOAuth2,
			AuthorizeURL: "https://auth.atlassian.com/authorize", TokenURL: "https://auth.atlassian.com/oauth/token",
			TokenAuth:       domain.TokenAuthPost,
			AuthorizeParams: map[string]string{"audience": "api.atlassian.com", "prompt": "consent"},
			Scopes: []string{"read:jira-work", "write:jira-work", "read:jira-user", "manage:jira-project",
				"read:confluence-content.all", "write:confluence-content", "read:me", "offline_access"},
			Note: "Atlassian Cloud (Jira, Confluence) REST APIs: register an OAuth 2.0 (3LO) app at developer.atlassian.com",
		},
		{
			// Atlassian's remote MCP server, its v2 endpoint (the one Atlassian
			// documents for every client; streamable HTTP): its authorization
			// server is discovered and the node registers itself (N3).
			Name: "atlassian-mcp", Kind: domain.RecipeMCP, URL: "https://mcp.atlassian.com/v2/mcp",
			Note: "Atlassian's remote MCP server (Jira, Confluence)",
		},
		{
			// GitHub's OAuth app or GitHub App user authorization; GitHub has no
			// RFC 7009 revocation endpoint (its token revoke is an API call), so
			// a revoke deletes the record only.
			Name: "github", Kind: domain.RecipeOAuth2,
			AuthorizeURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token",
			TokenAuth: domain.TokenAuthPost,
			Scopes:    []string{"repo", "read:user", "user:email", "read:org", "workflow", "gist"},
			Note:      "GitHub: register an OAuth app (or a GitHub App) at github.com/settings/developers",
		},
		{
			// Google: access_type=offline and prompt=consent so the code
			// exchange answers a refresh token.
			Name: "google", Kind: domain.RecipeOAuth2,
			AuthorizeURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token",
			RevokeURL: "https://oauth2.googleapis.com/revoke", TokenAuth: domain.TokenAuthPost,
			AuthorizeParams: map[string]string{"access_type": "offline", "prompt": "consent"},
			Scopes: []string{"openid", "email", "profile",
				"https://www.googleapis.com/auth/drive.readonly", "https://www.googleapis.com/auth/calendar.readonly",
				"https://www.googleapis.com/auth/gmail.readonly"},
			Note: "Google: create an OAuth client (web application) in the Google Cloud console",
		},
		{
			// Microsoft identity platform (Entra ID), any tenant; it has no
			// revocation endpoint.
			Name: "microsoft", Kind: domain.RecipeOAuth2,
			AuthorizeURL: "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
			TokenURL:     "https://login.microsoftonline.com/common/oauth2/v2.0/token",
			TokenAuth:    domain.TokenAuthPost,
			Scopes:       []string{"openid", "profile", "email", "offline_access", "User.Read", "Mail.Read", "Calendars.Read", "Files.Read"},
			Note:         "Microsoft 365: register an application in Entra ID (App registrations)",
		},
	}
	for i := range out {
		out[i].Shipped = true
	}
	return out
}
