package tests

import (
	"context"
	"net/textproto"
	"reflect"
	"strings"
	"testing"

	"github.com/migadu/go-sieve"
	"github.com/migadu/go-sieve/interp"
)

func loadWithEmptyMailboxExtensions(script string) (*sieve.Script, error) {
	opts := sieve.DefaultOptions()
	opts.EnabledExtensions = []string{"fileinto", "mailbox", "copy", "imap4flags", "variables"}
	return sieve.Load(strings.NewReader(script), opts)
}

// A mailbox name is never empty, so a fileinto that names "" has no mailbox to
// file the message into. Such scripts used to load: a webmail bug wrote
// `fileinto :create "";` into stored scripts, upload validation accepted them,
// and at delivery the message went into a mailbox without a name, which no
// client can open. The literal is refused when the script loads, which is where
// an upload is validated.
func TestFileintoEmptyMailboxRefusedAtLoad(t *testing.T) {
	refused := []struct {
		name   string
		script string
	}{
		{"plain", `require "fileinto"; fileinto "";`},
		{":create", `require ["fileinto", "mailbox"]; fileinto :create "";`},
		{":copy", `require ["fileinto", "copy"]; fileinto :copy "";`},
		{":flags", `require ["fileinto", "imap4flags"]; fileinto :flags "\\Seen" "";`},
		{"string list", `require "fileinto"; fileinto [""];`},
		{"in a block that never runs", `require "fileinto"; if false { fileinto ""; }`},
		{"with variables required", `require ["fileinto", "variables"]; fileinto "";`},
	}
	for _, tc := range refused {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWithEmptyMailboxExtensions(tc.script)
			if err == nil {
				t.Fatal("load succeeded, want an error")
			}
			if !strings.Contains(err.Error(), "fileinto: mailbox name is empty") {
				t.Fatalf("error %q, want it to say the mailbox name is empty", err)
			}
		})
	}

	// The script the webmail bug stored. The error names the fileinto, on line
	// 5 at column 3.
	t.Run("stored script", func(t *testing.T) {
		const script = `require ["fileinto", "mailbox"];


if header :contains "From" "@" {
  fileinto :create "";
  redirect "someone@example.com";
}
`
		_, err := loadWithEmptyMailboxExtensions(script)
		if err == nil {
			t.Fatal("load succeeded, want an error")
		}
		if want := "5:3: fileinto: mailbox name is empty"; err.Error() != want {
			t.Fatalf("error %q, want %q", err, want)
		}
	})

	accepted := []string{
		`require "fileinto"; fileinto "INBOX";`,
		// With the variables extension the name is known only when the script
		// runs.
		`require ["fileinto", "variables"]; fileinto "${1}";`,
		// Without it "${1}" is the name itself.
		`require "fileinto"; fileinto "${1}";`,
	}
	for _, script := range accepted {
		if _, err := loadWithEmptyMailboxExtensions(script); err != nil {
			t.Errorf("%s: %v", script, err)
		}
	}
}

// With the variables extension a mailbox name can expand to nothing when the
// script runs, which no check at load time can see. That is not an execution
// error: an error ends the script and its caller keeps the message, losing
// what the script had already decided, a redirect before the fileinto
// included. The empty name is recorded like any other target, and the caller
// decides what it means (RFC 5228 §4.1).
func TestFileintoEmptyExpandedMailboxIsRecorded(t *testing.T) {
	recorded := []struct {
		name         string
		script       string
		subject      string
		wantCreate   bool
		implicitKeep bool
	}{
		{
			name:   "variable never set",
			script: `require ["fileinto", "variables"]; fileinto "${box}";`,
		},
		{
			name:       "variable set to nothing, with :create",
			script:     `require ["fileinto", "mailbox", "variables"]; set "box" ""; fileinto :create "${box}";`,
			wantCreate: true,
		},
		{
			name:   "match variable without a match",
			script: `require ["fileinto", "variables"]; fileinto "${1}";`,
		},
		{
			name:    "match variable of an empty subject",
			script:  `require ["fileinto", "variables"]; if header :matches "Subject" "*" { fileinto "${1}"; }`,
			subject: "",
		},
		{
			name:         ":copy",
			script:       `require ["fileinto", "copy", "variables"]; fileinto :copy "${box}";`,
			implicitKeep: true,
		},
	}
	for _, tc := range recorded {
		t.Run(tc.name, func(t *testing.T) {
			data, err := runWithSubject(t, tc.script, tc.subject)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if want := []string{""}; !reflect.DeepEqual(data.Mailboxes, want) {
				t.Errorf("Mailboxes = %q, want %q", data.Mailboxes, want)
			}
			if got := len(data.MailboxesCreate) == 1 && data.MailboxesCreate[0] == ""; got != tc.wantCreate {
				t.Errorf("MailboxesCreate = %q, want the empty name in it: %v", data.MailboxesCreate, tc.wantCreate)
			}
			if data.ImplicitKeep != tc.implicitKeep {
				t.Errorf("ImplicitKeep = %v, want %v", data.ImplicitKeep, tc.implicitKeep)
			}
		})
	}

	// What the script decided before and after the fileinto stands.
	t.Run("the rest of the script runs", func(t *testing.T) {
		const script = `require ["fileinto", "variables"];
redirect "before@example.com";
fileinto "${box}";
redirect "after@example.com";
`
		data, err := runWithSubject(t, script, "")
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		if want := []string{"before@example.com", "after@example.com"}; !reflect.DeepEqual(data.RedirectAddr, want) {
			t.Errorf("RedirectAddr = %q, want %q", data.RedirectAddr, want)
		}
		if want := []string{""}; !reflect.DeepEqual(data.Mailboxes, want) {
			t.Errorf("Mailboxes = %q, want %q", data.Mailboxes, want)
		}
	})

	filed := []struct {
		name    string
		script  string
		subject string
		want    []string
	}{
		{
			name:   "variable with a name",
			script: `require ["fileinto", "variables"]; set "box" "Archive"; fileinto "${box}";`,
			want:   []string{"Archive"},
		},
		{
			name:    "match variable of a subject",
			script:  `require ["fileinto", "variables"]; if header :matches "Subject" "*" { fileinto "${1}"; }`,
			subject: "Lists",
			want:    []string{"Lists"},
		},
		{
			name:   "empty variable beside other text",
			script: `require ["fileinto", "variables"]; fileinto "Lists.${box}";`,
			want:   []string{"Lists."},
		},
	}
	for _, tc := range filed {
		t.Run(tc.name, func(t *testing.T) {
			data, err := runWithSubject(t, tc.script, tc.subject)
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			if !reflect.DeepEqual(data.Mailboxes, tc.want) {
				t.Errorf("Mailboxes = %q, want %q", data.Mailboxes, tc.want)
			}
		})
	}
}

// Without the variables extension "${1}" is not a variable reference: it is
// the mailbox name, and it is not empty.
func TestFileintoVariableSyntaxIsLiteralWithoutVariables(t *testing.T) {
	data, err := runWithSubject(t, `require "fileinto"; fileinto "${1}";`, "")
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if want := []string{"${1}"}; !reflect.DeepEqual(data.Mailboxes, want) {
		t.Errorf("Mailboxes = %q, want %q", data.Mailboxes, want)
	}
	if data.ImplicitKeep {
		t.Error("ImplicitKeep = true, want the fileinto to cancel it")
	}
}

// runWithSubject loads script and runs it on a message with the given Subject.
func runWithSubject(t *testing.T, script, subject string) (*interp.RuntimeData, error) {
	t.Helper()
	loaded, err := loadWithEmptyMailboxExtensions(script)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	data := sieve.NewRuntimeData(loaded, interp.DummyPolicy{},
		interp.EnvelopeStatic{From: "sender@example.org", To: "rcpt@example.com"},
		interp.MessageStatic{Header: textproto.MIMEHeader{"Subject": {subject}}, Size: 100})
	return data, loaded.Execute(context.Background(), data)
}
