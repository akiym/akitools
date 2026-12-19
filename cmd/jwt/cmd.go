package jwt

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"github.com/akiym/akitools/internal/util"
)

var Cmd = &cobra.Command{
	Use:   "jwt",
	Short: "",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return run()
	},
}

func run() error {
	stdin, err := util.StdinOrClipboard()
	if err != nil {
		return err
	}
	token, err := io.ReadAll(stdin)
	if err != nil {
		return err
	}
	color := isatty.IsTerminal(os.Stdout.Fd()) && os.Getenv("NO_COLOR") == ""
	out, err := inspect(string(token), time.Local, color)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(out)
	return err
}

// inspect decodes the token without verifying its signature.
func inspect(token string, loc *time.Location, color bool) ([]byte, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return nil, errors.New("jwt: expected three dot-separated segments")
	}
	header, err := decodeSegment(parts[0])
	if err != nil {
		return nil, fmt.Errorf("jwt: header: %w", err)
	}
	payload, err := decodeSegment(parts[1])
	if err != nil {
		return nil, fmt.Errorf("jwt: payload: %w", err)
	}
	annotateTimestamps(payload, loc)

	var buf bytes.Buffer
	p := printer{w: &buf, color: color}
	p.value(map[string]any{"header": header, "payload": payload}, 0)
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

// The palette follows jq's defaults, which this command used to pipe through.
const (
	colorKey    = "\x1b[34;1m"
	colorString = "\x1b[0;32m"
	colorNull   = "\x1b[1;30m"
	colorPunct  = "\x1b[1;39m"
	colorReset  = "\x1b[0m"
)

type printer struct {
	w     *bytes.Buffer
	color bool
}

func (p *printer) paint(color, s string) {
	if p.color {
		s = color + s + colorReset
	}
	p.w.WriteString(s)
}

func (p *printer) newline(depth int) {
	p.w.WriteByte('\n')
	p.w.WriteString(strings.Repeat("  ", depth))
}

func (p *printer) value(v any, depth int) {
	switch v := v.(type) {
	case map[string]any:
		if len(v) == 0 {
			p.paint(colorPunct, "{}")
			return
		}
		p.paint(colorPunct, "{")
		for i, k := range slices.Sorted(maps.Keys(v)) {
			if i > 0 {
				p.paint(colorPunct, ",")
			}
			p.newline(depth + 1)
			p.paint(colorKey, quote(k))
			p.paint(colorPunct, ":")
			p.w.WriteByte(' ')
			p.value(v[k], depth+1)
		}
		p.newline(depth)
		p.paint(colorPunct, "}")
	case []any:
		if len(v) == 0 {
			p.paint(colorPunct, "[]")
			return
		}
		p.paint(colorPunct, "[")
		for i, e := range v {
			if i > 0 {
				p.paint(colorPunct, ",")
			}
			p.newline(depth + 1)
			p.value(e, depth+1)
		}
		p.newline(depth)
		p.paint(colorPunct, "]")
	case string:
		p.paint(colorString, quote(v))
	case nil:
		p.paint(colorNull, "null")
	default:
		// json.Number and bool print as their literal form.
		fmt.Fprint(p.w, v)
	}
}

func quote(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	// Encoding a string cannot fail.
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

func decodeSegment(seg string) (map[string]any, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(seg, "="))
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	// Without this, large integer claims would be reprinted as floats.
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

// Only integers in a plausible epoch-seconds range are treated as timestamps,
// so that small counters and IDs are left alone.
func annotateTimestamps(payload map[string]any, loc *time.Location) {
	for k, v := range payload {
		n, ok := v.(json.Number)
		if !ok {
			continue
		}
		sec, err := n.Int64()
		if err != nil || sec < 1000000000 || sec > 2100000000 {
			continue
		}
		payload[k] = fmt.Sprintf("[*] %s (%d)", time.Unix(sec, 0).In(loc).Format("2006-01-02T15:04:05-0700"), sec)
	}
}
