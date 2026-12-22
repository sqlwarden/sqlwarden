package response

import (
	"encoding/json"
	"net/http"
)

// JSON writes data as the response with the given status. Nothing is written
// when data cannot be encoded.
func JSON(w http.ResponseWriter, status int, data any) error {
	return JSONWithHeaders(w, status, data, nil)
}

// JSONWithHeaders is JSON with additional headers. It adds to headers that are
// already set, and sets Content-Type itself.
func JSONWithHeaders(w http.ResponseWriter, status int, data any, headers http.Header) error {
	js, err := json.MarshalIndent(data, "", "\t")
	if err != nil {
		return err
	}

	js = append(js, '\n')

	for key, values := range headers {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	// The status is already sent, so a failed write, normally a client that
	// disconnected, cannot become an error response.
	_, _ = w.Write(js)

	return nil
}
