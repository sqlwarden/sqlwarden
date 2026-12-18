package audit

import "github.com/sqlwarden/internal/access"

// ActorFromPrincipal copies the principal fields audit records.
func ActorFromPrincipal(p access.Principal) Actor {
	id := p.Subject.ID
	a := Actor{
		SubjectKind:    string(p.Subject.Kind),
		SubjectID:      &id,
		CredentialKind: string(p.Credential.Kind),
		CredentialID:   p.Credential.ID,
		ClientID:       p.Credential.ClientID,
		AuthMethod:     p.Credential.Method,
		Assurance:      string(p.Credential.Assurance),
	}
	if p.OnBehalfOf != nil {
		obo := p.OnBehalfOf.ID
		a.OnBehalfOfKind = string(p.OnBehalfOf.Kind)
		a.OnBehalfOfID = &obo
	}
	return a
}

// WithRequestMetadata returns metadata plus the principal's client_ip when the
// request carried one. The input map is not modified.
func WithRequestMetadata(p access.Principal, metadata map[string]string) map[string]string {
	if !p.Request.ClientIP.IsValid() {
		return metadata
	}
	out := make(map[string]string, len(metadata)+1)
	for k, v := range metadata {
		out[k] = v
	}
	out["client_ip"] = p.Request.ClientIP.String()
	return out
}

// AnonymousActor records an attempt that did not establish a subject.
func AnonymousActor(method string) Actor {
	return Actor{AuthMethod: method}
}
