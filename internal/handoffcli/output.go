package handoffcli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"unicode/utf16"
	"unicode/utf8"
)

// jsonVersion is the version of the --json envelope.
const jsonVersion = 1

type envelope struct {
	Version int        `json:"version"`
	OK      bool       `json:"ok"`
	Data    any        `json:"data,omitempty"`
	Error   *jsonError `json:"error,omitempty"`
}

type jsonError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// result is what a command hands back: data for --json and text for a person.
// text must pass every stored or outside value through Visible or cell.
type result struct {
	data any
	text func(w io.Writer)
}

// emit writes the outcome of a command and returns the exit code.
func emit(stdout, stderr io.Writer, asJSON bool, res result, err error) int {
	var failure *Error
	if err != nil {
		failure = asError(err)
	}

	if asJSON {
		// Success always has "data", as an empty object when there is none.
		env := envelope{Version: jsonVersion, OK: true, Data: res.data}
		if res.data == nil {
			env.Data = struct{}{}
		}
		if failure != nil {
			env = envelope{Version: jsonVersion, Error: &jsonError{Code: failure.Code, Message: failure.Message}}
		}
		out, mErr := marshal(env)
		if mErr == nil {
			_, mErr = stdout.Write(out)
		}
		if mErr != nil {
			fmt.Fprintf(stderr, "Error: cannot write output: %s\n", Visible(mErr.Error()))
			return exitFailure
		}
	} else if failure != nil {
		fmt.Fprintf(stderr, "Error: %s\n", Visible(failure.Message))
	} else if res.text != nil {
		// In one piece, so that a full disk is seen here as well.
		var text bytes.Buffer
		res.text(&text)
		if _, err := stdout.Write(text.Bytes()); err != nil {
			fmt.Fprintf(stderr, "Error: cannot write output: %s\n", Visible(err.Error()))
			return exitFailure
		}
	}

	if failure != nil {
		return failure.Exit
	}
	return exitOK
}

// marshal encodes v as one JSON line that is safe to print: the exact text,
// with everything that isHidden names escaped, not only the C0 controls that
// encoding/json already escapes.
func marshal(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for len(raw) > 0 {
		r, size := utf8.DecodeRune(raw)
		// Outside strings JSON is plain ASCII, so these only occur inside one.
		if r >= 0x7f && isHidden(r) {
			for _, unit := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(&b, `\u%04x`, unit)
			}
		} else {
			b.Write(raw[:size])
		}
		raw = raw[size:]
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}
