// -------------------------------------------------------------------------------
// Masking Output Tests
//
// Author: Alex Freidah
//
// What a task's output looks like once its secret values are masked: each
// value as long as it was and every line kept, however the writes split it,
// nested in or starting another value, with only what could begin a value held
// back and given up once nothing follows it.
// -------------------------------------------------------------------------------

package job

import (
	"strings"
	"testing"
)

// masker masks values given to a task as rendered variables.
func masker(t *testing.T, values ...string) *Masker {
	t.Helper()

	env := make(map[string]string, len(values))
	for i, value := range values {
		env[string(rune('A'+i))] = value
	}

	return (&Task{}).WithRendered(Rendered{Env: env}).Masker()
}

// Output split anywhere comes out masked as if written whole, each value as
// long as it was, its lines kept, and the start of a value that never came
// whole given up as it was.
func TestMasker_Mask(t *testing.T) {
	tests := []struct {
		name   string
		values []string
		writes []string
		want   string
	}{
		{"within one write", []string{"tok-123456"}, []string{"use tok-123456 now\n"}, "use ********** now\n"},
		{"across two writes", []string{"tok-123456"}, []string{"use tok-1", "23456 now\n"}, "use ********** now\n"},
		{"across three writes", []string{"tok-123456"}, []string{"use to", "k-12", "3456 now\n"}, "use ********** now\n"},
		{"shorter than the minimum", []string{"abc"}, []string{"abc abc\n"}, "abc abc\n"},
		{"nested in another", []string{"token", "my-token-value"}, []string{"my-token-value, token\n"}, "**************, *****\n"},
		{"starting another", []string{"abcd", "abcdefgh"}, []string{"x abcd", "efgh y\n"}, "x ******** y\n"},
		{"overlapping itself", []string{"aaaa"}, []string{"aaaaa\n"}, "*****\n"},
		{"over lines", []string{"BEGIN\nkey\nEND"}, []string{"BEGIN\nk", "ey\nEND\n"}, "*****\n***\n***\n"},
		{"never whole", []string{"tok-123456"}, []string{"cut tok-1234"}, "cut tok-1234"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := masker(t, tc.values...)

			var out strings.Builder
			for _, w := range tc.writes {
				out.Write(m.Mask([]byte(w)))
			}

			out.Write(m.Release())

			if out.String() != tc.want {
				t.Errorf("masked %q, want %q", out.String(), tc.want)
			}
		})
	}
}

// Only the end that could begin a value waits; the rest passes at once, and a
// release leaves nothing held.
func TestMasker_HoldsOnlyWhatCouldBeginAValue(t *testing.T) {
	m := masker(t, "tok-123456")

	if got := string(m.Mask([]byte("plain output\n"))); got != "plain output\n" || len(m.Held()) != 0 {
		t.Errorf("Mask() = %q holding %q, want all of it passed on", got, m.Held())
	}

	if got := string(m.Mask([]byte("then tok"))); got != "then " || string(m.Held()) != "tok" {
		t.Errorf("Mask() = %q holding %q, want the possible start held", got, m.Held())
	}

	if got := string(m.Release()); got != "tok" || len(m.Held()) != 0 {
		t.Errorf("Release() = %q holding %q, want what was held, then nothing", got, m.Held())
	}
}

// Text masks every value in text with nothing held, and a task without secret
// values of at least four bytes has no masker, which changes nothing.
func TestMasker_Text(t *testing.T) {
	if got := masker(t, "tok-123456").Text("TOKEN=tok-123456 tok"); got != "TOKEN=********** tok" {
		t.Errorf("Text() = %q, want the value masked and the rest kept", got)
	}

	m := masker(t, "abc")
	if m != nil {
		t.Fatalf("Masker() = %+v for a value under four bytes, want nil", m)
	}

	if got := string(m.Mask([]byte("abc"))); got != "abc" || m.Text("abc") != "abc" || m.Release() != nil {
		t.Errorf("a nil Masker changed %q to %q", "abc", got)
	}
}
