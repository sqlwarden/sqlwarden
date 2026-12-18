package access

import (
	"errors"
	"testing"
)

func TestRequireInstanceAdmin(t *testing.T) {
	cases := []struct {
		name string
		p    Principal
		want bool
	}{
		{"flagged account", Principal{Subject: SubjectRef{Kind: SubjectAccount, ID: 7}, InstanceAdmin: true}, true},
		{"unflagged account", Principal{Subject: SubjectRef{Kind: SubjectAccount, ID: 7}}, false},
		{"flagged account without id", Principal{Subject: SubjectRef{Kind: SubjectAccount}, InstanceAdmin: true}, false},
		{"flagged service account", Principal{Subject: SubjectRef{Kind: SubjectServiceAccount, ID: 7}, InstanceAdmin: true}, false},
		{"zero principal", Principal{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsInstanceAdmin(tc.p); got != tc.want {
				t.Fatalf("IsInstanceAdmin = %v, want %v", got, tc.want)
			}
			err := RequireInstanceAdmin(tc.p)
			if tc.want && err != nil {
				t.Fatalf("RequireInstanceAdmin = %v, want nil", err)
			}
			if !tc.want && !errors.Is(err, ErrForbidden) {
				t.Fatalf("RequireInstanceAdmin = %v, want ErrForbidden", err)
			}
		})
	}
}
