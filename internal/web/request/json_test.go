package request

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/sqlwarden/internal/assert"
)

type testDecodeJSONTarget struct {
	Name  string `json:"name"`
	Age   int    `json:"age"`
	Email string `json:"email"`
}

func TestDecodeJSON(t *testing.T) {
	t.Run("Decode valid JSON successfully", func(t *testing.T) {
		jsonBody := `{"name":"John","age":30,"email":"john@example.com"}`
		req := httptest.NewRequest("POST", "/test", strings.NewReader(jsonBody))
		w := httptest.NewRecorder()

		var target testDecodeJSONTarget
		err := DecodeJSON(w, req, &target)
		assert.Nil(t, err)
		assert.Equal(t, target.Name, "John")
		assert.Equal(t, target.Age, 30)
		assert.Equal(t, target.Email, "john@example.com")
	})

	t.Run("Allow unknown fields", func(t *testing.T) {
		jsonBody := `{"name":"John","age":30,"email":"john@example.com","unknown_field":"value"}`
		req := httptest.NewRequest("POST", "/test", strings.NewReader(jsonBody))
		w := httptest.NewRecorder()

		var target testDecodeJSONTarget
		err := DecodeJSON(w, req, &target)
		assert.Nil(t, err)
		assert.Equal(t, target.Name, "John")
		assert.Equal(t, target.Age, 30)
		assert.Equal(t, target.Email, "john@example.com")
	})

	for _, tc := range []struct{ name, body, want string }{
		{"empty body", "", "body must not be empty"},
		{"JSON that isn't a struct", `"not-a-struct"`, "body contains incorrect JSON type (at character 14)"},
		{"malformed JSON", `{"name":"John","age":"30",}`, "body contains badly-formed JSON (at character 27)"},
		{"unexpected EOF", `{"name"`, "body contains badly-formed JSON"},
		{"incorrect JSON type", `{"name":"John","age":"not-a-number","email":"john@example.com"}`, `body contains incorrect JSON type for field "age"`},
		{"body larger than limit", `{"name":"` + strings.Repeat("a", 1_048_577) + `"}`, "body must not be larger than 1048576 bytes"},
		{"multiple JSON values", `{"name":"John","age":30}{"name":"Jane","age":25}`, "body must only contain a single JSON value"},
	} {
		t.Run("Return error for "+tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/test", strings.NewReader(tc.body))

			var target testDecodeJSONTarget
			err := DecodeJSON(httptest.NewRecorder(), req, &target)
			assert.NotNil(t, err)
			assert.Equal(t, err.Error(), tc.want)
		})
	}
}

func TestDecodeJSONStrict(t *testing.T) {
	t.Run("Return error for unknown fields", func(t *testing.T) {
		jsonBody := `{"name":"John","age":30,"email":"john@example.com","unknown_field":"value"}`
		req := httptest.NewRequest("POST", "/test", strings.NewReader(jsonBody))
		w := httptest.NewRecorder()

		var target testDecodeJSONTarget
		err := DecodeJSONStrict(w, req, &target)
		assert.NotNil(t, err)
		assert.Equal(t, err.Error(), `body contains unknown key "unknown_field"`)
	})
}
