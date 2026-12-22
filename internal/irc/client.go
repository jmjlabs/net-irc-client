package irc

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
)

// ChannelState tracks topic and sorted member nicknames for a joined IRC channel.
type ChannelState struct {
	Name    string   `json:"name"`
	Topic   string   `json:"topic"`
	Members []string `json:"members"`
}

// Config defines registration and event parameters for an RFC 2812 IRC Client session.
type Config struct {
	Nick         string
	User         string
	RealName     string
	Password     string
	AutoJoin     []string
	VersionReply string
	OnEvent      func(formatted string, raw Message)
}

// Client manages a concurrent IRC wire connection, registration, PING/PONG keepalive, and channel state.
type Client struct {
	cfg  Config
	conn net.Conn
	bw   *bufio.Writer
	wMu  sync.Mutex

	stMu          sync.RWMutex
	currentNick   string
	activeChannel string
	registered    bool
	nickAttempts  int
	channels      map[string]*channelModel
	pongsSent     uint64
	msgsReceived  uint64
}

type channelModel struct {
	name    string
	topic   string
	members map[string]struct{}
}

// NewClient initializes an IRC Client over an established stream net.Conn.
func NewClient(conn net.Conn, cfg Config) (*Client, error) {
	if conn == nil {
		return nil, errors.New("conn must not be nil")
	}
	if strings.TrimSpace(cfg.Nick) == "" {
		cfg.Nick = "jmjuser"
	}
	if strings.TrimSpace(cfg.User) == "" {
		cfg.User = cfg.Nick
	}
	if strings.TrimSpace(cfg.RealName) == "" {
		cfg.RealName = "jmjlabs net-irc-client"
	}
	if cfg.VersionReply == "" {
		cfg.VersionReply = "net-irc-client 1.0 (Go 1.27)"
	}
	return &Client{
		cfg:         cfg,
		conn:        conn,
		bw:          bufio.NewWriterSize(conn, 4096),
		currentNick: cfg.Nick,
		channels:    make(map[string]*channelModel),
	}, nil
}

// Register sends PASS (if configured), NICK, and USER handshake frames.
func (c *Client) Register() error {
	if c.cfg.Password != "" {
		if err := c.Send(Message{Command: "PASS", Params: []string{c.cfg.Password}}); err != nil {
			return err
		}
	}
	if err := c.Send(Message{Command: "NICK", Params: []string{c.cfg.Nick}}); err != nil {
		return err
	}
	return c.Send(Message{
		Command: "USER",
		Params:  []string{c.cfg.User, "0", "*", c.cfg.RealName},
	})
}

// Send serializes and flushes an outbound IRC Message safely across concurrent callers.
func (c *Client) Send(m Message) error {
	wire, err := m.Serialize()
	if err != nil {
		return err
	}
	c.wMu.Lock()
	defer c.wMu.Unlock()
	if _, err := c.bw.WriteString(wire); err != nil {
		return err
	}
	return c.bw.Flush()
}

// ReadLoop consumes server frames until EOF or connection teardown, updating state and firing OnEvent.
func (c *Client) ReadLoop() error {
	br := bufio.NewReaderSize(c.conn, 8192)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			if msg, pErr := ParseLine(line); pErr == nil {
				c.handleInbound(msg)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
	}
}

// HandleInput translates interactive user slash-commands (/join, /part, /msg, /me, /nick, /topic, /quit)
// or bare chat text into RFC 2812 wire messages.
func (c *Client) HandleInput(input string) error {
	trimmed := strings.TrimRight(input, "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return nil
	}

	if !strings.HasPrefix(trimmed, "/") {
		ch := c.ActiveChannel()
		if ch == "" {
			return errors.New("no active channel; use /join #channel first")
		}
		return c.Send(Message{Command: "PRIVMSG", Params: []string{ch, trimmed}})
	}

	verb, rest := splitFirst(trimmed[1:])
	switch strings.ToLower(verb) {
	case "join", "j":
		if rest == "" {
			return errors.New("usage: /join <#channel> [key]")
		}
		parts := strings.Fields(rest)
		c.setActiveChannel(parts[0])
		return c.Send(Message{Command: "JOIN", Params: parts})

	case "part", "leave":
		target := c.ActiveChannel()
		reason := "Leaving"
		if rest != "" {
			p1, p2 := splitFirst(rest)
			if strings.HasPrefix(p1, "#") || strings.HasPrefix(p1, "&") {
				target = p1
				if p2 != "" {
					reason = p2
				}
			} else {
				reason = rest
			}
		}
		if target == "" {
			return errors.New("usage: /part <#channel> [reason]")
		}
		return c.Send(Message{Command: "PART", Params: []string{target, reason}})

	case "msg", "privmsg", "query":
		target, body := splitFirst(rest)
		if target == "" || body == "" {
			return errors.New("usage: /msg <target> <message>")
		}
		return c.Send(Message{Command: "PRIVMSG", Params: []string{target, body}})

	case "me":
		ch := c.ActiveChannel()
		if ch == "" || rest == "" {
			return errors.New("usage: /me <action> (inside an active channel)")
		}
		return c.Send(Message{Command: "PRIVMSG", Params: []string{ch, FormatCTCP("ACTION", rest)}})

	case "nick":
		if rest == "" {
			return errors.New("usage: /nick <newnick>")
		}
		return c.Send(Message{Command: "NICK", Params: []string{strings.Fields(rest)[0]}})

	case "topic":
		ch := c.ActiveChannel()
		if ch == "" {
			return errors.New("no active channel for /topic")
		}
		if rest == "" {
			return c.Send(Message{Command: "TOPIC", Params: []string{ch}})
		}
		return c.Send(Message{Command: "TOPIC", Params: []string{ch, rest}})

	case "names":
		ch := rest
		if ch == "" {
			ch = c.ActiveChannel()
		}
		if ch == "" {
			return c.Send(Message{Command: "NAMES"})
		}
		return c.Send(Message{Command: "NAMES", Params: []string{ch}})

	case "whois":
		if rest == "" {
			return errors.New("usage: /whois <nick>")
		}
		return c.Send(Message{Command: "WHOIS", Params: []string{strings.Fields(rest)[0]}})

	case "switch", "sw":
		if rest == "" {
			return errors.New("usage: /switch <#channel>")
		}
		c.setActiveChannel(strings.Fields(rest)[0])
		return nil

	case "raw", "quote":
		if rest == "" {
			return errors.New("usage: /raw <IRC COMMAND>")
		}
		parsed, err := ParseLine(rest)
		if err != nil {
			return err
		}
		return c.Send(parsed)

	case "quit":
		reason := rest
		if reason == "" {
			reason = "Client exiting"
		}
		return c.Send(Message{Command: "QUIT", Params: []string{reason}})

	default:
		return fmt.Errorf("unknown slash command: /%s", verb)
	}
}

// CurrentNick returns the client's currently negotiated nickname.
func (c *Client) CurrentNick() string {
	c.stMu.RLock()
	defer c.stMu.RUnlock()
	return c.currentNick
}

// ActiveChannel returns the default target channel for bare chat input.
func (c *Client) ActiveChannel() string {
	c.stMu.RLock()
	defer c.stMu.RUnlock()
	return c.activeChannel
}

// ChannelsSnapshot exports sorted channel topics and member rosters.
func (c *Client) ChannelsSnapshot() []ChannelState {
	c.stMu.RLock()
	defer c.stMu.RUnlock()

	names := make([]string, 0, len(c.channels))
	for k := range c.channels {
		names = append(names, k)
	}
	sort.Strings(names)

	out := make([]ChannelState, 0, len(names))
	for _, k := range names {
		ch := c.channels[k]
		mems := make([]string, 0, len(ch.members))
		for m := range ch.members {
			mems = append(mems, m)
		}
		sort.Strings(mems)
		out = append(out, ChannelState{
			Name:    ch.name,
			Topic:   ch.topic,
			Members: mems,
		})
	}
	return out
}

// Stats returns (messagesReceived, pongsSent, isRegistered).
func (c *Client) Stats() (uint64, uint64, bool) {
	c.stMu.RLock()
	defer c.stMu.RUnlock()
	return c.msgsReceived, c.pongsSent, c.registered
}

func (c *Client) setActiveChannel(ch string) {
	c.stMu.Lock()
	c.activeChannel = ch
	c.stMu.Unlock()
}

func (c *Client) ensureChannelLocked(name string) *channelModel {
	key := strings.ToLower(name)
	ch, ok := c.channels[key]
	if !ok {
		ch = &channelModel{
			name:    name,
			members: make(map[string]struct{}),
		}
		c.channels[key] = ch
	}
	return ch
}

func (c *Client) handleInbound(m Message) {
	c.stMu.Lock()
	c.msgsReceived++
	c.stMu.Unlock()

	var formatted string

	switch m.Command {
	case "PING":
		tok := m.Trailing()
		_ = c.Send(Message{Command: "PONG", Params: []string{tok}})
		c.stMu.Lock()
		c.pongsSent++
		c.stMu.Unlock()
		formatted = fmt.Sprintf("* PING %s -> auto-replied PONG", tok)

	case "001": // RPL_WELCOME
		c.stMu.Lock()
		c.registered = true
		if len(m.Params) > 0 {
			c.currentNick = m.Params[0]
		}
		c.stMu.Unlock()
		for _, ch := range c.cfg.AutoJoin {
			if strings.TrimSpace(ch) != "" {
				c.setActiveChannel(ch)
				_ = c.Send(Message{Command: "JOIN", Params: []string{ch}})
			}
		}
		formatted = fmt.Sprintf("[001] %s", m.Trailing())

	case "433": // ERR_NICKNAMEINUSE
		c.stMu.Lock()
		registered := c.registered
		c.nickAttempts++
		fallback := fmt.Sprintf("%s_%d", c.cfg.Nick, c.nickAttempts)
		if !registered {
			c.currentNick = fallback
		}
		c.stMu.Unlock()
		if !registered && c.nickAttempts <= 5 {
			_ = c.Send(Message{Command: "NICK", Params: []string{fallback}})
			formatted = fmt.Sprintf("! Nickname in use; retrying with %s", fallback)
		} else {
			formatted = fmt.Sprintf("[433] %s", m.Trailing())
		}

	case "JOIN":
		chName := m.Trailing()
		if len(m.Params) > 0 {
			chName = m.Params[0]
		}
		nick := m.Prefix.Nick
		c.stMu.Lock()
		ch := c.ensureChannelLocked(chName)
		if nick != "" {
			ch.members[nick] = struct{}{}
		}
		if strings.EqualFold(nick, c.currentNick) {
			c.activeChannel = chName
		}
		c.stMu.Unlock()
		formatted = fmt.Sprintf("--> %s joined %s", nick, chName)

	case "PART":
		if len(m.Params) > 0 {
			chName := m.Params[0]
			nick := m.Prefix.Nick
			c.stMu.Lock()
			key := strings.ToLower(chName)
			if strings.EqualFold(nick, c.currentNick) {
				delete(c.channels, key)
				if strings.EqualFold(c.activeChannel, chName) {
					c.activeChannel = ""
				}
			} else if ch, ok := c.channels[key]; ok {
				delete(ch.members, nick)
			}
			c.stMu.Unlock()
			formatted = fmt.Sprintf("<-- %s left %s (%s)", nick, chName, m.Trailing())
		}

	case "NICK":
		oldNick := m.Prefix.Nick
		newNick := m.Trailing()
		c.stMu.Lock()
		if strings.EqualFold(oldNick, c.currentNick) {
			c.currentNick = newNick
		}
		for _, ch := range c.channels {
			if _, ok := ch.members[oldNick]; ok {
				delete(ch.members, oldNick)
				ch.members[newNick] = struct{}{}
			}
		}
		c.stMu.Unlock()
		formatted = fmt.Sprintf("* %s is now known as %s", oldNick, newNick)

	case "QUIT":
		nick := m.Prefix.Nick
		c.stMu.Lock()
		for _, ch := range c.channels {
			delete(ch.members, nick)
		}
		c.stMu.Unlock()
		formatted = fmt.Sprintf("<-- %s quit (%s)", nick, m.Trailing())

	case "TOPIC", "332": // TOPIC or RPL_TOPIC
		var chName string
		if m.Command == "TOPIC" && len(m.Params) >= 1 {
			chName = m.Params[0]
		} else if m.Command == "332" && len(m.Params) >= 2 {
			chName = m.Params[1]
		}
		topic := m.Trailing()
		if chName != "" {
			c.stMu.Lock()
			ch := c.ensureChannelLocked(chName)
			ch.topic = topic
			c.stMu.Unlock()
		}
		formatted = fmt.Sprintf("* Topic for %s: %s", chName, topic)

	case "353": // RPL_NAMREPLY: <client> <symbol> <channel> :@op +voice user
		if len(m.Params) >= 4 {
			chName := m.Params[2]
			namesRaw := m.Trailing()
			c.stMu.Lock()
			ch := c.ensureChannelLocked(chName)
			for _, rawNick := range strings.Fields(namesRaw) {
				cleanNick := strings.TrimLeft(rawNick, "@+%~&")
				if cleanNick != "" {
					ch.members[cleanNick] = struct{}{}
				}
			}
			c.stMu.Unlock()
			formatted = fmt.Sprintf("[NAMES %s] %s", chName, namesRaw)
		}

	case "PRIVMSG", "NOTICE":
		target := ""
		if len(m.Params) > 0 {
			target = m.Params[0]
		}
		text := m.Trailing()
		if ctcpTag, ctcpBody, isCTCP := ParseCTCP(text); isCTCP {
			if ctcpTag == "ACTION" {
				formatted = fmt.Sprintf("[%s] * %s %s", target, m.Prefix.Nick, ctcpBody)
			} else if ctcpTag == "VERSION" && m.Command == "PRIVMSG" {
				_ = c.Send(Message{
					Command: "NOTICE",
					Params:  []string{m.Prefix.Nick, FormatCTCP("VERSION", c.cfg.VersionReply)},
				})
				formatted = fmt.Sprintf("* CTCP VERSION from %s -> replied %s", m.Prefix.Nick, c.cfg.VersionReply)
			} else {
				formatted = fmt.Sprintf("* CTCP %s from %s: %s", ctcpTag, m.Prefix.Nick, ctcpBody)
			}
		} else {
			formatted = fmt.Sprintf("[%s] <%s> %s", target, m.Prefix.Nick, text)
		}

	default:
		formatted = fmt.Sprintf("[%s] %s", m.Command, strings.Join(m.Params, " "))
	}

	if c.cfg.OnEvent != nil && formatted != "" {
		c.cfg.OnEvent(formatted, m)
	}
}

func splitFirst(s string) (string, string) {
	trimmed := strings.TrimSpace(s)
	idx := strings.IndexByte(trimmed, ' ')
	if idx < 0 {
		return trimmed, ""
	}
	return trimmed[:idx], strings.TrimSpace(trimmed[idx+1:])
}
