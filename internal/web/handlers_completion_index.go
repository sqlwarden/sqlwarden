package web

import (
	"net/http"

	queryapp "github.com/sqlwarden/internal/query"
	"github.com/sqlwarden/internal/web/response"
)

func (app *application) getConnectionCompletionIndex(w http.ResponseWriter, r *http.Request) {
	p, ok := app.requestPrincipal(w, r)
	if !ok {
		return
	}
	out, err := app.queryService().CompletionIndex(r.Context(), p, queryapp.CompletionIndexInput{Ref: connectionRef(r), ID: requestSessionID(r)})
	if err != nil {
		app.schemaError(w, r, err)
		return
	}
	if err := response.JSON(w, http.StatusOK, out); err != nil {
		app.serverError(w, r, err)
	}
}
