package web

import (
	"net/http"

	"github.com/sqlwarden/internal/web/response"
)

// sessionRevocationStatusPending reports that some database sessions the change
// revoked were still open when the response was written; they are closed in
// the background.
const sessionRevocationStatusPending = "pending"

type sessionRevocationBody struct {
	Status string `json:"status"`
}

// writeChangedWithRevocation answers a committed change whose response
// carries body. A pending revocation answers 202 with the same body, so
// clients that read the body see no change.
func (app *application) writeChangedWithRevocation(w http.ResponseWriter, r *http.Request, body any, revocationPending bool) {
	code := http.StatusOK
	if revocationPending {
		app.logWarn(r, "session revocation pending after access change")
		code = http.StatusAccepted
	}
	if err := response.JSON(w, code, body); err != nil {
		app.serverError(w, r, err)
	}
}

// writeUpdated answers a committed record update with the record as saved. A nil
// record means the caller may update the record but not read it; the answer is
// then empty, like that of a removal, and tells the caller nothing about it.
func writeUpdated[T any](app *application, w http.ResponseWriter, r *http.Request, record *T, revocationPending bool) {
	if record == nil {
		app.writeAccessRemoved(w, r, revocationPending)
		return
	}
	app.writeChangedWithRevocation(w, r, record, revocationPending)
}

// writeAccessRemoved answers a committed change that revoked database sessions.
// A complete revocation keeps the empty 204 response, so existing clients see
// no change; a pending one answers 202 with
// {"session_revocation":{"status":"pending"}}.
func (app *application) writeAccessRemoved(w http.ResponseWriter, r *http.Request, revocationPending bool) {
	if !revocationPending {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	app.logWarn(r, "session revocation pending after access change")
	body := map[string]sessionRevocationBody{"session_revocation": {Status: sessionRevocationStatusPending}}
	if err := response.JSON(w, http.StatusAccepted, body); err != nil {
		app.serverError(w, r, err)
	}
}
