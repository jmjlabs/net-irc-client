package irc

import (
	"errors"
	"fmt"
	"strings"
)

const (
	// MaxLineBytes is the classic RFC 1459 512-byte wire frame limit (including trailing CRLF).
	MaxLineBytes = 512
)

// Prefix represents the optional ":nick!user@host" or ":server.name" origin on an IRC frame.
type Prefix struct {
	Raw  string `json:"raw"`
	Nick string `json:"nick"`
	User string `json:"user,omitempty"`
	Host string `json:"host,omitempty"`
}

// Message models a parsed RFC 1459 / RFC 2812 / IRCv3 wire frame.
type Message struct {
	Tags    map[string]string `json:"tags,omitempty"`
	Prefix  Prefix            `json:"prefix"`
	Command string            `json:"command"`
	Params  []string          `json:"params,omitempty"`
}

// Trailing returns the final parameter of the IRC message, or empty if none exist.
func (m Message) Trailing() string {
	if len(m.Params) == 0 {
		return ""
	}
	return m.Params[len(m.Params)-1]
}

// ParseLine parses a single CRLF-stripped or CRLF-terminated IRC wire frame.
func ParseLine(raw string) (Message, error) {
	line := strings.TrimRight(raw, "\r\n")
	if strings.TrimSpace(line) == "" {
		return Message{}, errors.New("empty irc line")
	}

	var msg Message

	// Optional IRCv3 message tags: @k1=v1;k2=v2 <rest>
	if strings.HasPrefix(line, "@") {
		sp := strings.IndexByte(line, ' ')
		if sp <= 1 {
			return Message{}, errors.New("malformed ircv3 tag block")
		}
		tagBlock := line[1:sp]
		msg.Tags = make(map[string]string)
		for _, pair := range strings.Split(tagBlock, ";") {
			if pair == "" {
				continue
			}
			if eq := strings.IndexByte(pair, '='); eq >= 0 {
				msg.Tags[pair[:eq]] = unescapeTagValue(pair[eq+1:])
			} else {
				msg.Tags[pair] = ""
			}
		}
		line = strings.TrimLeft(line[sp+1:], " ")
	}

	// Optional prefix: :nick!user@host <rest>
	if strings.HasPrefix(line, ":") {
		sp := strings.IndexByte(line, ' ')
		if sp <= 1 {
			return Message{}, errors.New("malformed irc prefix")
		}
		msg.Prefix = parsePrefix(line[1:sp])
		line = strings.TrimLeft(line[sp+1:], " ")
	}

	if line == "" {
		return Message{}, errors.New("missing irc command")
	}

	// Extract command and up to 15 parameters (trailing starts with ':')
	var trailing string
	hasTrailing := false
	if idx := strings.Index(line, " :"); idx >= 0 {
		trailing = line[idx+2:]
		line = line[:idx]
		hasTrailing = true
	}

	fields := strings.Fields(line)
	if len(fields) == 0 {
		return Message{}, errors.New("missing irc command verb")
	}
	msg.Command = strings.ToUpper(fields[0])
	if len(fields) > 1 {
		msg.Params = append(msg.Params, fields[1:]...)
	}
	if hasTrailing {
		msg.Params = append(msg.Params, trailing)
	}

	return msg, nil
}

// Serialize formats m as a CRLF-terminated wire string, stripping any injected CR/LF bytes
// and truncating payload bytes safely within RFC 1459's 512-byte ceiling.
func (m Message) Serialize() (string, error) {
	cmd := sanitizeToken(strings.ToUpper(strings.TrimSpace(m.Command)))
	if cmd == "" {
		return "", errors.New("irc command cannot be empty")
	}

	var sb strings.Builder
	if m.Prefix.Raw != "" {
		sb.WriteByte(':')
		sb.WriteString(sanitizeToken(m.Prefix.Raw))
		sb.WriteByte(' ')
	}
	sb.WriteString(cmd)

	for i, p := range m.Params {
		clean := sanitizeLineText(p)
		isLast := i == len(m.Params)-1
		if isLast && (clean == "" || strings.ContainsRune(clean, ' ') || strings.HasPrefix(clean, ":")) {
			sb.WriteString(" :")
			sb.WriteString(clean)
		} else {
			sb.WriteByte(' ')
			sb.WriteString(sanitizeToken(clean))
		}
	}

	raw := sb.String()
	if len(raw) > MaxLineBytes-2 {
		raw = raw[:MaxLineBytes-2]
	}
	return raw + "\r\n", nil
}

// FormatCTCP wraps an extended CTCP command (e.g., ACTION or VERSION) in 0x01 delimiters.
func FormatCTCP(tag string, text string) string {
	t := strings.ToUpper(strings.TrimSpace(tag))
	if text == "" {
		return fmt.Sprintf("\x01%s\x01", t)
	}
	return fmt.Sprintf("\x01%s %s\x01", t, text)
}

// ParseCTCP extracts (tag, text, true) if s is framed with CTCP 0x01 bytes.
func ParseCTCP(s string) (string, string, bool) {
	if len(s) < 2 || s[0] != '\x01' || s[len(s)-1] != '\x01' {
		return "", "", false
	}
	inner := s[1 : len(s)-1]
	sp := strings.IndexByte(inner, ' ')
	if sp < 0 {
		return strings.ToUpper(inner), "", true
	}
	return strings.ToUpper(inner[:sp]), inner[sp+1:], true
}

func parsePrefix(raw string) Prefix {
	p := Prefix{Raw: raw, Nick: raw}
	at := strings.IndexByte(raw, '@')
	bang := strings.IndexByte(raw, '!')
	if bang > 0 && at > bang {
		p.Nick = raw[:bang]
		p.User = raw[bang+1 : at]
		p.Host = raw[at+1:]
	} else if at > 0 {
		p.Nick = raw[:at]
		p.Host = raw[at+1:]
	}
	return p
}

func sanitizeLineText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == 0 {
			return -1
		}
		return r
	}, s)
}

func sanitizeToken(s string) string {
	clean := sanitizeLineText(s)
	return strings.ReplaceAll(clean, " ", "")
}

func unescapeTagValue(v string) string {
	r := strings.NewReplacer(
		`\:`, ";",
		`\s`, " ",
		`\\`, `\`,
		`\r`, "\r",
		`\n`, "\n",
	)
	return r.Replace(v)
}
