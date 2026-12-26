package identity

import (
	"strings"
	"testing"
)

func TestPersonalAccessTokenFormat(t *testing.T) {
	raw := GeneratePersonalAccessToken()
	if !strings.HasPrefix(raw, "sqlw_pat_") || len(raw) != len("sqlw_pat_")+48+8 || GeneratePersonalAccessToken() == raw {
		t.Fatal("unexpected personal access token format")
	}
	// No database is available: a typo must fail before lookup.
	bad := []byte(raw)
	bad[len(bad)-1] ^= 1
	for _, value := range []string{"sqlw_pat_", string(bad), raw + "x"} {
		_, recognized, err := (PersonalAccessTokens{}).Verify(t.Context(), "Bearer "+value)
		if !recognized {
			t.Fatal("declined malformed personal access token")
		}
		requireCredentialReason(t, err, "token_invalid")
	}
}
