// -------------------------------------------------------------------------------
// Masking Output
//
// Author: Alex Freidah
//
// A task's secret values masked in its output as it arrives. Each byte of a
// value becomes an asterisk, newlines kept, so masked output is as long as what
// the task printed and every offset into it still counts from the task's first
// byte. The end of what has arrived waits while it could begin a value, so one
// split across writes is masked whole.
// -------------------------------------------------------------------------------

package job

import (
	"bytes"
	"slices"
)

// maskByte replaces each byte of a secret value in a task's output.
const maskByte = '*'

// Masker masks a task's secret values in output that arrives in pieces. held
// is the end of what arrived that could begin a value, kept back until what
// follows shows whether it does, and marked says which of its bytes a value
// already covers. A nil Masker masks nothing.
type Masker struct {
	values [][]byte
	held   []byte
	marked []bool
}

// Masker masks the values Scrub replaces in the task's output. It is nil when
// the task has none of at least minScrubbed bytes.
func (t *Task) Masker() *Masker {
	var values [][]byte

	for _, value := range t.secrets() {
		if len(value) >= minScrubbed {
			values = append(values, []byte(value))
		}
	}

	if len(values) == 0 {
		return nil
	}

	return &Masker{values: values}
}

// Mask returns what of the output is safe to pass on, p after what was held,
// with every value in it masked. The end that could begin a value is held for
// the next call.
func (m *Masker) Mask(p []byte) []byte {
	if m == nil {
		return p
	}

	m.held = append(m.held, p...)
	m.marked = append(m.marked, make([]bool, len(p))...)
	m.mark(m.held, m.marked)

	cut := len(m.held) - m.holding(m.held)
	out := masked(m.held[:cut], m.marked[:cut])

	// A copy, so a long write's buffer is not kept for the few bytes held
	m.held, m.marked = bytes.Clone(m.held[cut:]), slices.Clone(m.marked[cut:])

	return out
}

// Held is the output held back, masked as far as a value already covers it.
func (m *Masker) Held() []byte {
	if m == nil {
		return nil
	}

	return masked(m.held, m.marked)
}

// Release returns the output held back and holds nothing more, for when no
// more output follows it: the output ended, or what came next was dropped.
func (m *Masker) Release() []byte {
	out := m.Held()

	if m != nil {
		m.held, m.marked = m.held[:0], m.marked[:0]
	}

	return out
}

// Text is text with every value in it masked, as output written whole would
// be, holding nothing back.
func (m *Masker) Text(text string) string {
	if m == nil {
		return text
	}

	buf := []byte(text)
	marked := make([]bool, len(buf))
	m.mark(buf, marked)

	return string(masked(buf, marked))
}

// mark sets in marked every byte of buf a value covers. buf is never changed,
// so overlapping and nested values are all found.
func (m *Masker) mark(buf []byte, marked []bool) {
	for _, value := range m.values {
		for at := 0; ; at++ {
			i := bytes.Index(buf[at:], value)
			if i < 0 {
				break
			}

			at += i

			for k := range value {
				marked[at+k] = true
			}
		}
	}
}

// holding is how many bytes at the end of buf could begin a value: the
// longest end of buf that some value starts with but is longer than.
func (m *Masker) holding(buf []byte) int {
	hold := 0

	for _, value := range m.values {
		for n := min(len(value)-1, len(buf)); n > hold; n-- {
			if bytes.HasSuffix(buf, value[:n]) {
				hold = n

				break
			}
		}
	}

	return hold
}

// masked is a copy of buf with every marked byte but a newline replaced by
// maskByte, so masked output keeps its lines.
func masked(buf []byte, marked []bool) []byte {
	out := bytes.Clone(buf)

	for i, covered := range marked {
		if covered && out[i] != '\n' {
			out[i] = maskByte
		}
	}

	return out
}
