package response

// APIErrorEnvelope is the body of every error response.
type APIErrorEnvelope struct {
	Error APIError `json:"error"`
}

// APIError describes a failed request. Clients branch on Code, and FieldErrors
// is keyed by request field.
type APIError struct {
	Code        string            `json:"code"`
	Message     string            `json:"message"`
	Reason      string            `json:"reason,omitempty"`
	FieldErrors map[string]string `json:"field_errors,omitempty"`
	Errors      []string          `json:"errors,omitempty"`
	Details     any               `json:"details,omitempty"`
}
