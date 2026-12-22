package smtp

import (
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"regexp"
	"strings"
	"testing"

	"github.com/sqlwarden/assets"
	"github.com/sqlwarden/internal/assert"
)

type renderedEmail struct {
	subject string
	plain   string
	html    string
}

// renderedNow matches time.Now printed by a template. html/template escapes
// the plus signs in the zone offset and monotonic reading.
var renderedNow = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}(\.\d+)? (\+|-|&#43;)\d{4} \S+ m=(\+|-|&#43;)\d+\.\d+`)

func TestEmbeddedTemplatesRender(t *testing.T) { //nolint:funlen // declarative table that holds the full expected text of every email
	invitation := map[string]any{
		"OrganizationName": "R&D <Team>",
		"InviterName":      "Ada O'Neil",
		"InviteURL":        "https://sqlwarden.example/invite?token=abc&org=1",
	}
	anonymousInvitation := map[string]any{
		"OrganizationName": "Acme",
		"InviterName":      "",
		"InviteURL":        "https://sqlwarden.example/invite/abc",
	}

	tests := []struct {
		name     string
		template string
		data     any
		want     renderedEmail
	}{
		{
			name:     "error notification has no HTML part",
			template: "error-notification.tmpl",
			data: map[string]any{
				"BaseURL":       "https://sqlwarden.example",
				"Message":       "a < b & c",
				"RequestMethod": "GET",
				"RequestURL":    "/api/v1/things?a=1&b=2",
				"Trace":         "goroutine 1 [running]",
			},
			want: renderedEmail{
				subject: "Runtime error for https://sqlwarden.example",
				plain:   "\nError message: a < b & c\n\nRequest method: GET\nRequest URL: /api/v1/things?a=1&b=2\n\nStack trace: \n\ngoroutine 1 [running]\n",
			},
		},
		{
			name:     "example uses now",
			template: "example.tmpl",
			data:     map[string]any{"Name": "Ada & Bob"},
			want: renderedEmail{
				subject: "Example subject",
				plain:   "\nHi Ada & Bob,\n\nThis is an example body\n\nSent at: NOW\n",
				html: `
<!doctype html>
<html>
  <head>
    <meta name="viewport" content="width=device-width" />
    <meta http-equiv="Content-Type" content="text/html; charset=UTF-8" />
  </head>
  <body>
    <p>Hi Ada &amp; Bob,</p>
    <p>This is an example body</p>
    <p>Sent at: NOW</p>
  </body>
</html>
`,
			},
		},
		{
			name:     "invitation with inviter",
			template: "organization-invitation.tmpl",
			data:     invitation,
			want: renderedEmail{
				subject: "Invitation to join R&D <Team>",
				plain:   "\nAda O'Neil invited you to join R&D <Team> in SQLWarden.\n\nAccept the invitation: https://sqlwarden.example/invite?token=abc&org=1\n\nThis invitation expires in 7 days.\n",
				html: `
<p>Ada O&#39;Neil invited you to join <strong>R&amp;D &lt;Team&gt;</strong> in SQLWarden.</p>
<p><a href="https://sqlwarden.example/invite?token=abc&amp;org=1">Accept invitation</a></p>
<p>This invitation expires in 7 days.</p>
`,
			},
		},
		{
			name:     "invitation without inviter",
			template: "organization-invitation.tmpl",
			data:     anonymousInvitation,
			want: renderedEmail{
				subject: "Invitation to join Acme",
				plain:   "\nYou were invited to join Acme in SQLWarden.\n\nAccept the invitation: https://sqlwarden.example/invite/abc\n\nThis invitation expires in 7 days.\n",
				html: `
<p>You were invited to join <strong>Acme</strong> in SQLWarden.</p>
<p><a href="https://sqlwarden.example/invite/abc">Accept invitation</a></p>
<p>This invitation expires in 7 days.</p>
`,
			},
		},
		{
			name:     "test template uses uppercase",
			template: "testdata/test.tmpl",
			data:     "r&d café",
			want: renderedEmail{
				subject: "Test subject",
				plain:   "\nThis is a test plaintext email with R&D CAFÉ\n",
				html: `
<!doctype html>
<html>
  <head>
    <meta name="viewport" content="width=device-width" />
    <meta http-equiv="Content-Type" content="text/html; charset=UTF-8" />
  </head>
  <body>
    <p>This is a test HTML email with R&amp;D CAFÉ</p>
  </body>
</html>
`,
			},
		},
	}

	covered := map[string]bool{}
	for _, tt := range tests {
		covered["emails/"+tt.template] = true
		t.Run(tt.name, func(t *testing.T) {
			mailer := NewMockMailer("sender@example.com")
			err := mailer.Send("recipient@example.com", tt.data, tt.template)
			if err != nil {
				t.Fatal(err)
			}

			got := decodeEmail(t, mailer.SentMessages[0])
			got.plain = renderedNow.ReplaceAllString(got.plain, "NOW")
			got.html = renderedNow.ReplaceAllString(got.html, "NOW")
			assert.Equal(t, got.subject, tt.want.subject)
			assert.Equal(t, got.plain, tt.want.plain)
			assert.Equal(t, got.html, tt.want.html)
		})
	}

	err := fs.WalkDir(assets.EmbeddedFiles, "emails", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !entry.IsDir() && !covered[path] {
			t.Errorf("%s has no render test", path)
		}
		return nil
	})
	assert.Nil(t, err)
}

func decodeEmail(t *testing.T, raw string) renderedEmail {
	t.Helper()

	msg, err := mail.ReadMessage(strings.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := new(mime.WordDecoder).DecodeHeader(msg.Header.Get("Subject"))
	if err != nil {
		t.Fatal(err)
	}
	email := renderedEmail{subject: subject}

	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	if mediaType == "text/plain" {
		email.plain = readBody(t, quotedprintable.NewReader(msg.Body))
		return email
	}

	parts := multipart.NewReader(msg.Body, params["boundary"])
	for {
		// NextPart decodes the quoted-printable transfer encoding.
		part, err := parts.NextPart()
		if err == io.EOF {
			return email
		}
		if err != nil {
			t.Fatal(err)
		}
		partType, _, err := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil {
			t.Fatal(err)
		}
		switch partType {
		case "text/plain":
			email.plain = readBody(t, part)
		case "text/html":
			email.html = readBody(t, part)
		default:
			t.Fatalf("unexpected part type %q", partType)
		}
	}
}

func readBody(t *testing.T, r io.Reader) string {
	t.Helper()

	body, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(body), "\r\n", "\n")
}
