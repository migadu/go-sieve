package tests

import (
	"context"
	"fmt"
	"net/textproto"
	"strings"
	"testing"

	"github.com/migadu/go-sieve"
	"github.com/migadu/go-sieve/interp"
)

// runNumeric reports whether test, a Sieve test, is true for a message whose
// X-Spam-Score field is score.
func runNumeric(t *testing.T, test, score string) bool {
	t.Helper()
	opts := sieve.DefaultOptions()
	opts.EnabledExtensions = []string{"fileinto", "relational", "variables", "date", "comparator-i;ascii-numeric"}
	script, err := sieve.Load(strings.NewReader(
		`require ["fileinto", "relational", "variables", "date", "comparator-i;ascii-numeric"];`+"\n"+
			`set "five" "5";`+"\n"+
			`if `+test+` { fileinto "matched"; }`), opts)
	if err != nil {
		t.Fatalf("load %s: %v", test, err)
	}
	header := make(textproto.MIMEHeader)
	header.Set("X-Spam-Score", score)
	header.Set("Date", "Thu, 24 Dec 2026 16:01:45 +0000")
	data := sieve.NewRuntimeData(script, interp.DummyPolicy{},
		interp.EnvelopeStatic{From: "sender@example.com", To: "recipient@example.com"},
		interp.MessageStatic{Header: header, Size: 100})
	if err := script.Execute(context.Background(), data); err != nil {
		t.Fatalf("execute %s: %v", test, err)
	}
	return len(data.Mailboxes) == 1
}

// RFC 4790 §9.1.1, i;ascii-numeric: "Before converting from string to integer,
// the input string is truncated at the first non-digit character. All input is
// valid; strings that do not start with a digit represent positive infinity."
//
// :value with it (RFC 5231 §4.1) took every string that is not digits only for
// infinity instead. A spam score such as 4.90 was then "ge" any threshold, so a
// rule for messages with a score of at least 5 matched all of them.
func TestNumericValueTruncatesAtFirstNonDigit(t *testing.T) {
	const less, equal, greater = -1, 0, 1
	for _, tc := range []struct {
		score string
		order int // of score to the key, 5
	}{
		// Decimals, as spam filters write scores.
		{"0.00", less},
		{"4.90", less},
		{"5.00", equal},
		{"5.99", equal},
		{"6.15", greater},
		{"10.2", greater},
		// Any other text after the digits.
		{"4 / 15", less},
		{"4 (threshold 99)", less},
		// ASCII digits only: the Arabic-Indic digit four ends the number.
		{"4\u0664", less},
		// Digits only.
		{"4", less},
		{"05", equal},
		{"6", greater},
		// No digit first: positive infinity. A minus sign is no digit.
		{"-1.20", greater},
		{"none", greater},
		{".5", greater},
	} {
		for op, want := range map[string]bool{
			"lt": tc.order < 0,
			"le": tc.order <= 0,
			"eq": tc.order == 0,
			"ne": tc.order != 0,
			"ge": tc.order >= 0,
			"gt": tc.order > 0,
		} {
			for _, key := range []string{"5", "${five}", "5.75"} {
				test := fmt.Sprintf(`header :value %q :comparator "i;ascii-numeric" "X-Spam-Score" %q`, op, key)
				t.Run(fmt.Sprintf("%s %s %s", tc.score, op, key), func(t *testing.T) {
					if got := runNumeric(t, test, tc.score); got != want {
						t.Errorf("%s with X-Spam-Score: %s is %v, want %v", test, tc.score, got, want)
					}
				})
			}
		}
	}
}

// :is and :value "eq" are the same comparison with i;ascii-numeric.
func TestNumericIsAgreesWithValueEq(t *testing.T) {
	for _, score := range []string{"4.90", "5", "5.00", "5.99", "5\u0665", "6.15", "-1.20", "none"} {
		for _, key := range []string{"5", "5.75", "none"} {
			is := runNumeric(t, fmt.Sprintf(`header :is :comparator "i;ascii-numeric" "X-Spam-Score" %q`, key), score)
			eq := runNumeric(t, fmt.Sprintf(`header :value "eq" :comparator "i;ascii-numeric" "X-Spam-Score" %q`, key), score)
			if is != eq {
				t.Errorf(`X-Spam-Score: %s, key %q: :is is %v, :value "eq" is %v`, score, key, is, eq)
			}
		}
	}
}

// The other tests that take a match type compare the same way.
func TestNumericValueTruncatesInOtherTests(t *testing.T) {
	for _, tc := range []struct {
		test string
		want bool
	}{
		{`string :value "ge" :comparator "i;ascii-numeric" "4.90" "5"`, false},
		{`string :value "lt" :comparator "i;ascii-numeric" "4.90" "5"`, true},
		{`date :value "gt" :comparator "i;ascii-numeric" "date" "date" "2030"`, false}, // 2026-12-24
		{`date :value "eq" :comparator "i;ascii-numeric" "date" "date" "2026"`, true},
	} {
		if got := runNumeric(t, tc.test, "0"); got != tc.want {
			t.Errorf("%s is %v, want %v", tc.test, got, tc.want)
		}
	}
}
