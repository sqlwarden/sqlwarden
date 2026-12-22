package response

import "net/http"

// MetricsResponseWriter records the status and size of a response for the
// access log. It serves one request and is not safe for concurrent use.
type MetricsResponseWriter struct {
	StatusCode    int
	BytesCount    int
	headerWritten bool
	wrapped       http.ResponseWriter
}

// NewMetricsResponseWriter wraps w. The status is 200 until another one is
// written.
func NewMetricsResponseWriter(w http.ResponseWriter) *MetricsResponseWriter {
	return &MetricsResponseWriter{
		StatusCode: http.StatusOK,
		wrapped:    w,
	}
}

// Header implements [http.ResponseWriter].
func (mw *MetricsResponseWriter) Header() http.Header {
	return mw.wrapped.Header()
}

// WriteHeader implements [http.ResponseWriter]. It records only the first
// status.
func (mw *MetricsResponseWriter) WriteHeader(statusCode int) {
	mw.wrapped.WriteHeader(statusCode)

	if !mw.headerWritten {
		mw.StatusCode = statusCode
		mw.headerWritten = true
	}
}

func (mw *MetricsResponseWriter) Write(b []byte) (int, error) {
	mw.headerWritten = true

	n, err := mw.wrapped.Write(b)
	mw.BytesCount += n
	return n, err
}

// Unwrap returns the wrapped writer, which lets [http.ResponseController] reach
// its optional methods.
func (mw *MetricsResponseWriter) Unwrap() http.ResponseWriter {
	return mw.wrapped
}
