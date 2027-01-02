package web

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/sqlwarden/internal/access"
	"github.com/sqlwarden/internal/identity"
	"github.com/sqlwarden/internal/settings"
	"github.com/sqlwarden/internal/web/request"
	"github.com/sqlwarden/internal/web/response"
)

func (app *application) createPersonalAccessToken(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	var input struct {
		Label         string   `json:"label"`
		OrgID         int64    `json:"org_id"`
		ConnectionIDs []int64  `json:"connection_ids"`
		Permissions   []string `json:"permissions"`
		LifetimeDays  *int     `json:"lifetime_days"`
	}
	if err := request.DecodeJSONStrict(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}
	created, err := app.services.Identity.CreatePersonalAccessToken(r.Context(), p, identity.CreatePersonalAccessTokenInput(input))
	if err != nil {
		app.identityError(w, r, err)
		return
	}
	if err := response.JSON(w, http.StatusCreated, map[string]string{"id": created.ID, "token": created.Token}); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) listPersonalAccessTokens(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	items, err := app.services.Identity.ListPersonalAccessTokens(r.Context(), p)
	if err != nil {
		app.identityError(w, r, err)
		return
	}
	app.writeTokenHistory(w, r, items)
}

func (app *application) listOrganizationTokens(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	items, err := app.services.Identity.OrganizationTokens(r.Context(), p, contextGetPathIDs(r).OrgID)
	if err != nil {
		app.identityError(w, r, err)
		return
	}
	app.writeTokenHistory(w, r, items)
}

func (app *application) writeTokenHistory(w http.ResponseWriter, r *http.Request, history []identity.TokenHistory) {
	items := make([]map[string]any, 0, len(history))
	for _, item := range history {
		items = append(items, map[string]any{
			"id": item.ID, "label": item.Label, "state": item.State,
			"org_id": item.OrgID, "account_id": item.AccountID,
			"connection_ids": item.ConnectionIDs, "permissions": item.Permissions,
			"created_at": item.CreatedAt, "expires_at": item.ExpiresAt,
			"last_used_at": item.LastUsedAt, "revoked_at": item.RevokedAt,
		})
	}
	if err := response.JSON(w, http.StatusOK, map[string]any{"items": items}); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) revokePersonalAccessToken(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	status, err := app.services.Identity.RevokePersonalAccessToken(r.Context(), p, chi.URLParam(r, "token_id"))
	if err != nil {
		app.identityError(w, r, err)
		return
	}
	app.writeAccessRemoved(w, r, status.Pending)
}

func (app *application) revokeOrganizationToken(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	status, err := app.services.Identity.RevokeOrganizationToken(r.Context(), p, contextGetPathIDs(r).OrgID, chi.URLParam(r, "token_id"))
	if err != nil {
		app.identityError(w, r, err)
		return
	}
	app.writeAccessRemoved(w, r, status.Pending)
}

func mcpSettingsResponse(policy access.MCPPolicy) map[string]any {
	return map[string]any{"enabled": policy.Enabled, "read_only": policy.ReadOnly, "native_execution": policy.NativeExecution, "max_lifetime_days": policy.MaxLifetimeDays}
}

func (app *application) getMCPSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	policy, err := app.services.Settings.MCPPolicy(r.Context(), p, contextGetPathIDs(r).OrgID)
	if err != nil {
		app.settingsError(w, r, err)
		return
	}
	if err := response.JSON(w, http.StatusOK, mcpSettingsResponse(policy)); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) updateMCPSettings(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	var input struct {
		Enabled         *bool `json:"enabled"`
		ReadOnly        *bool `json:"read_only"`
		NativeExecution *bool `json:"native_execution"`
		MaxLifetimeDays *int  `json:"max_lifetime_days"`
	}
	if err := request.DecodeJSONStrict(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}
	result, err := app.services.Settings.UpdateMCPPolicy(r.Context(), p, contextGetPathIDs(r).OrgID, settings.MCPChanges(input))
	if err != nil {
		app.settingsError(w, r, err)
		return
	}
	body := mcpSettingsResponse(result.Policy)
	if result.Revocation.Pending {
		body["session_revocation"] = sessionRevocationBody{Status: sessionRevocationStatusPending}
	}
	writeUpdated(app, w, r, &body, result.Revocation.Pending)
}
