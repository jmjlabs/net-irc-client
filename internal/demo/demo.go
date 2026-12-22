package demo

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/jmjlabs/net-irc-client/internal/irc"
)

// Request specifies a user script of slash commands and chat lines to run against a virtual IRCd.
type Request struct {
	Nick     string `json:"nick"`
	Commands string `json:"commands"`
}

// Response captures formatted chat events, raw bidirectional RFC 2812 wire traffic, and channel rosters.
type Response struct {
	CurrentNick string             `json:"current_nick"`
	EventsLog   string             `json:"events_log"`
	WireTrace   string             `json:"wire_trace"`
	Channels    []irc.ChannelState `json:"channels"`
	PongsSent   uint64             `json:"pongs_sent"`
}

// Engine executes real irc.Client sessions over net.Pipe against an embedded RFC 2812 test IRCd.
type Engine struct{}

// NewEngine creates an interactive IRC protocol and slash-command playground.
func NewEngine() *Engine {
	return &Engine{}
}

// DispatchJSON handles WebAssembly JSON invocations.
func (e *Engine) DispatchJSON(raw string) string {
	var req Request
	_ = json.Unmarshal([]byte(raw), &req)
	res := e.Execute(req)
	out, _ := json.Marshal(res)
	return string(out)
}

// Execute runs an irc.Client session against a virtual IRC server over net.Pipe.
func (e *Engine) Execute(req Request) Response {
	nick := strings.TrimSpace(req.Nick)
	if nick == "" {
		nick = "jinto"
	}

	cConn, sConn := net.Pipe()
	var evMu sync.Mutex
	var events []string
	var wire []string

	recordWire := func(dir string, line string) {
		evMu.Lock()
		wire = append(wire, dir+" "+strings.TrimRight(line, "\r\n"))
		evMu.Unlock()
	}

	cli, _ := irc.NewClient(cConn, irc.Config{
		Nick: nick,
		OnEvent: func(formatted string, _ irc.Message) {
			evMu.Lock()
			events = append(events, formatted)
			evMu.Unlock()
		},
	})

	srvDone := make(chan struct{})
	go func() {
		defer close(srvDone)
		runVirtualIRCd(sConn, recordWire)
	}()

	clientReadDone := make(chan struct{})
	go func() {
		defer close(clientReadDone)
		_ = cli.ReadLoop()
	}()

	_ = cli.Register()

	normalized := strings.ReplaceAll(req.Commands, "\r\n", "\n")
	hasQuit := false
	for _, ln := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(ln)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(trimmed), "/quit") {
			hasQuit = true
		}
		if err := cli.HandleInput(trimmed); err != nil {
			evMu.Lock()
			events = append(events, "! Error: "+err.Error())
			evMu.Unlock()
		}
	}
	if !hasQuit {
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			_, p, _ := cli.Stats()
			if p >= 1 && len(cli.ChannelsSnapshot()) >= 1 {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		_ = cli.HandleInput("/quit Demo complete")
	}

	<-srvDone
	_ = cConn.Close()
	<-clientReadDone

	_, pongs, _ := cli.Stats()
	return Response{
		CurrentNick: cli.CurrentNick(),
		EventsLog:   strings.Join(events, "\n"),
		WireTrace:   strings.Join(wire, "\n"),
		Channels:    cli.ChannelsSnapshot(),
		PongsSent:   pongs,
	}
}

func runVirtualIRCd(conn net.Conn, recordWire func(dir, line string)) {
	br := bufio.NewReader(conn)
	nick := "guest"
	gotUser := false
	welcomed := false

	defer conn.Close()
	sendCh := make(chan string, 64)
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		for line := range sendCh {
			_ = conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
			_, _ = io.WriteString(conn, line+"\r\n")
		}
	}()
	defer func() {
		close(sendCh)
		<-writerDone
	}()

	sendLine := func(s string) {
		recordWire("S->C", s)
		sendCh <- s
	}

	for {
		ln, err := br.ReadString('\n')
		if err != nil {
			return
		}
		clean := strings.TrimRight(ln, "\r\n")
		recordWire("C->S", clean)

		msg, pErr := irc.ParseLine(clean)
		if pErr != nil {
			continue
		}

		switch msg.Command {
		case "NICK":
			candidate := msg.Trailing()
			if strings.EqualFold(candidate, "taken") {
				sendLine(":irc.jmjlabs.local 433 * taken :Nickname is already in use")
				continue
			}
			if welcomed {
				sendLine(fmt.Sprintf(":%s!user@jmjlabs.io NICK :%s", nick, candidate))
			}
			nick = candidate
			if gotUser && !welcomed {
				welcomed = true
				sendLine(fmt.Sprintf(":irc.jmjlabs.local 001 %s :Welcome to the jmjlabs Systems IRC Network, %s", nick, nick))
				sendLine("PING :irc.jmjlabs.local")
			}

		case "USER":
			gotUser = true
			if nick != "taken" && !welcomed {
				welcomed = true
				sendLine(fmt.Sprintf(":irc.jmjlabs.local 001 %s :Welcome to the jmjlabs Systems IRC Network, %s", nick, nick))
				sendLine("PING :irc.jmjlabs.local")
			}

		case "JOIN":
			ch := msg.Trailing()
			sendLine(fmt.Sprintf(":%s!user@jmjlabs.io JOIN %s", nick, ch))
			sendLine(fmt.Sprintf(":irc.jmjlabs.local 332 %s %s :@jmjlabs Distributed Systems & Go 1.27 Engineering", nick, ch))
			sendLine(fmt.Sprintf(":irc.jmjlabs.local 353 %s = %s :@sysbot +arch %s", nick, ch, nick))
			sendLine(fmt.Sprintf(":irc.jmjlabs.local 366 %s %s :End of /NAMES list.", nick, ch))

		case "TOPIC":
			if len(msg.Params) >= 2 {
				sendLine(fmt.Sprintf(":%s!user@jmjlabs.io TOPIC %s :%s", nick, msg.Params[0], msg.Params[1]))
			}

		case "PRIVMSG":
			if len(msg.Params) >= 2 {
				target, text := msg.Params[0], msg.Params[1]
				sendLine(fmt.Sprintf(":%s!user@jmjlabs.io PRIVMSG %s :%s", nick, target, text))
				if strings.HasPrefix(target, "#") {
					sendLine(fmt.Sprintf(":sysbot!bot@jmjlabs.local PRIVMSG %s :ack %s (%d bytes)", target, nick, len(text)))
				} else if strings.EqualFold(target, "sysbot") {
					sendLine(fmt.Sprintf(":sysbot!bot@jmjlabs.local PRIVMSG %s :direct whisper received!", nick))
				}
			}

		case "WHOIS":
			who := msg.Trailing()
			sendLine(fmt.Sprintf(":irc.jmjlabs.local 311 %s %s bot jmjlabs.local * :Systems Automation Bot", nick, who))
			sendLine(fmt.Sprintf(":irc.jmjlabs.local 318 %s %s :End of /WHOIS list.", nick, who))

		case "PART":
			if len(msg.Params) >= 1 {
				sendLine(fmt.Sprintf(":%s!user@jmjlabs.io PART %s :%s", nick, msg.Params[0], msg.Trailing()))
			}

		case "QUIT":
			sendLine(fmt.Sprintf("ERROR :Closing Link: %s (%s)", nick, msg.Trailing()))
			go func() {
				_, _ = io.Copy(io.Discard, conn)
			}()
			return
		}
	}
}

// RunCLI executes a scripted RFC 2812 IRC registration, nick-collision fallback, channel chat, and CTCP ACTION walkthrough.
func RunCLI(w io.Writer) error {
	eng := NewEngine()
	_, _ = fmt.Fprintln(w, "=== net-irc-client RFC 2812 / IRCv3 Client & Slash-Command Engine Demonstration ===")

	script := strings.Join([]string{
		"/join #systems",
		"Deploying Go 1.27 networking suite!",
		"/me runs go test -race ./...",
		"/topic Go 1.27 Networking Catalog Live",
		"/msg sysbot status check",
	}, "\n")

	res := eng.Execute(Request{Nick: "taken", Commands: script})
	_, _ = fmt.Fprintf(w, "\n--- Formatted Client Event Stream (Final Nick: %s | PONGs: %d) ---\n%s\n",
		res.CurrentNick, res.PongsSent, res.EventsLog)
	_, _ = fmt.Fprintf(w, "\n--- Raw RFC 2812 Wire Transcript ---\n%s\n", res.WireTrace)
	return nil
}
