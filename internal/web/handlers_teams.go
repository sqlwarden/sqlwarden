package web

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/sqlwarden/internal/orgs"
	"github.com/sqlwarden/internal/web/request"
	"github.com/sqlwarden/internal/web/response"
)

func (app *application) listTeams(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	q, errs := readListQuery(r.URL.Query(), map[string]string{
		"name":       "name",
		"created_at": "created_at",
	})
	if len(errs) != 0 {
		app.failedValidation(w, r, fieldErrors(errs))
		return
	}

	teams, err := app.services.Orgs.ListTeams(r.Context(), principal, orgs.ListTeamsInput{OrgID: contextGetPathIDs(r).OrgID, Params: orgs.ListTeamsParams{
		Search:   q.Search,
		Slug:     strings.TrimSpace(r.URL.Query().Get("slug")),
		Sort:     q.Sort,
		Order:    q.Order,
		Page:     q.Page,
		PageSize: q.PageSize,
	}})
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	if err := response.JSON(w, http.StatusOK, teams); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) createTeam(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	var input struct {
		Slug string `json:"slug"`
		Name string `json:"name"`
	}
	if err := request.DecodeJSON(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}

	ids := contextGetPathIDs(r)
	team, err := app.services.Orgs.CreateTeam(r.Context(), principal, orgs.CreateTeamInput{OrgID: ids.OrgID, Slug: input.Slug, Name: input.Name})
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	app.logInfo(r, "team created", slog.Int64("org_id", ids.OrgID), slog.Int64("team_id", team.ID), slog.String("team_slug", team.Slug))
	if err := response.JSON(w, http.StatusCreated, team); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) getTeam(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	team, err := app.services.Orgs.GetTeam(r.Context(), principal, orgs.GetTeamInput{OrgID: contextGetPathIDs(r).OrgID, Slug: chi.URLParam(r, "team_slug")})
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	if err := response.JSON(w, http.StatusOK, team); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) updateTeam(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	var input struct {
		Name  string  `json:"name"`
		Slug  *string `json:"slug"`
		OrgID *int64  `json:"org_id"`
	}
	if err := request.DecodeJSON(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}

	ids := contextGetPathIDs(r)
	slug := chi.URLParam(r, "team_slug")
	team, err := app.services.Orgs.UpdateTeam(r.Context(), principal, orgs.UpdateTeamInput{
		OrganizationID: ids.OrgID,
		TeamSlug:       slug,
		Name:           input.Name,
		Slug:           input.Slug,
		OrgID:          input.OrgID,
	})
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	app.logInfo(r, "team updated", slog.Int64("org_id", ids.OrgID), slog.String("team_slug", slug))
	writeUpdated(app, w, r, team, false)
}

func (app *application) deleteTeam(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	ids := contextGetPathIDs(r)
	slug := chi.URLParam(r, "team_slug")
	team, status, err := app.services.Orgs.DeleteTeam(r.Context(), principal, orgs.DeleteTeamInput{OrgID: ids.OrgID, Slug: slug})
	if app.privilegedRemovalRefused(w, r, err, "This team lets its members delete the organization or transfer its ownership. To delete it, you need the same permissions.",
		slog.String("operation", "delete_team"), slog.Int64("org_id", ids.OrgID), slog.String("team_slug", slug)) {
		return
	}
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	app.logInfo(r, "team deleted", slog.Int64("org_id", ids.OrgID), slog.Int64("team_id", team.ID), slog.String("team_slug", team.Slug), slog.Int("sessions_revoked", status.Revoked))
	app.writeAccessRemoved(w, r, status.Pending)
}

func (app *application) listTeamMembers(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	orgID := contextGetPathIDs(r).OrgID
	slug := chi.URLParam(r, "team_slug")

	q, errs := readListQuery(r.URL.Query(), map[string]string{
		"account_id": "account_id",
		"created_at": "created_at",
	})
	if _, ok := r.URL.Query()["sort"]; !ok {
		q.Sort = "created_at"
	}
	if _, ok := r.URL.Query()["order"]; !ok {
		q.Order = "asc"
	}
	if len(errs) != 0 {
		// An unknown team answers 404 before the query is validated.
		if _, err := app.services.Orgs.GetTeam(r.Context(), principal, orgs.GetTeamInput{OrgID: orgID, Slug: slug}); err != nil {
			app.orgError(w, r, err, "")
			return
		}
		app.failedValidation(w, r, fieldErrors(errs))
		return
	}

	members, err := app.services.Orgs.ListTeamMembers(r.Context(), principal, orgs.ListTeamMembersInput{OrgID: orgID, Slug: slug, Params: orgs.ListTeamMembersParams{
		Sort:     q.Sort,
		Order:    q.Order,
		Page:     q.Page,
		PageSize: q.PageSize,
	}})
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	if err := response.JSON(w, http.StatusOK, members); err != nil {
		app.serverError(w, r, err)
	}
}

func (app *application) addTeamMember(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	var input struct {
		AccountID int64 `json:"account_id"`
	}
	if err := request.DecodeJSON(w, r, &input); err != nil {
		app.badRequest(w, r, err)
		return
	}

	ids := contextGetPathIDs(r)
	team, err := app.services.Orgs.AddTeamMember(r.Context(), principal, orgs.AddTeamMemberInput{OrgID: ids.OrgID, Slug: chi.URLParam(r, "team_slug"), AccountID: input.AccountID})
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	app.logInfo(r, "team member added", slog.Int64("org_id", ids.OrgID), slog.Int64("team_id", team.ID), slog.Int64("target_account_id", input.AccountID))
	w.WriteHeader(http.StatusNoContent)
}

func (app *application) removeTeamMember(w http.ResponseWriter, r *http.Request) {
	principal, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	ids := contextGetPathIDs(r)
	slug := chi.URLParam(r, "team_slug")
	accountID, err := strconv.ParseInt(chi.URLParam(r, "account_id"), 10, 64)
	if err != nil {
		app.notFound(w, r)
		return
	}

	team, affected, revoked, err := app.services.Orgs.RemoveTeamMember(r.Context(), principal, orgs.RemoveTeamMemberInput{OrgID: ids.OrgID, Slug: slug, AccountID: accountID})
	if app.privilegedRemovalRefused(w, r, err, "This team lets its members delete the organization or transfer its ownership. To remove a member from it, you need the same permissions.",
		slog.String("operation", "remove_team_member"), slog.Int64("org_id", ids.OrgID), slog.String("team_slug", slug), slog.Int64("target_account_id", accountID)) {
		return
	}
	if err != nil {
		app.orgError(w, r, err, "")
		return
	}
	app.logInfo(r, "team member removed", slog.Int64("org_id", ids.OrgID), slog.Int64("team_id", team.ID), slog.Int64("target_account_id", accountID), slog.Int("affected_workspaces", affected), slog.Int("sessions_revoked", revoked.Revoked))
	app.writeAccessRemoved(w, r, revoked.Pending)
}
