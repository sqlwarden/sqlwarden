package exportjob

import "github.com/sqlwarden/internal/access"

func requestInputFor(ref access.ConnRef, in RequestInput) RequestInput {
	in.Ref = ref
	return in
}
