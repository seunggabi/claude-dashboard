package mcpserver

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// parseError is the answer of JSON-RPC to what is no JSON, which has no ID to name.
const parseError = `{"jsonrpc":"2.0","id":null,"error":{"code":-32700,"message":"parse error: this line is not valid JSON"}}` + "\n"

// lineReader passes on the lines that are JSON and answers the others with an error. The
// SDK ends the connection at the first broken one.
//
// Limits: a message is one line, as MCP asks for it, so JSON over several lines gets an
// error for each line that is not JSON by itself. JSON that is no message, such as {},
// still ends the server.
type lineReader struct {
	io.Closer
	lines *bufio.Scanner
	out   io.Writer // gets each error in one Write, which an *os.File does not mix with others
	rest  []byte    // of the current line
}

func newLineReader(in io.ReadCloser, out io.Writer) *lineReader {
	lines := bufio.NewScanner(in)
	lines.Buffer(nil, mcp.DefaultMaxLineLength)
	return &lineReader{Closer: in, lines: lines, out: out}
}

func (r *lineReader) Read(p []byte) (int, error) {
	for len(r.rest) == 0 {
		if !r.lines.Scan() {
			if err := r.lines.Err(); err != nil {
				return 0, err
			}
			return 0, io.EOF
		}
		line := bytes.TrimSpace(r.lines.Bytes())
		switch {
		case len(line) == 0:
		case json.Valid(line):
			r.rest = append(line, '\n')
		default:
			if _, err := io.WriteString(r.out, parseError); err != nil {
				return 0, err
			}
		}
	}
	n := copy(p, r.rest)
	r.rest = r.rest[n:]
	return n, nil
}
