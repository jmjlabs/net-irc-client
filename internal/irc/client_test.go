package irc_test

import (
	"bufio"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/jmjlabs/net-irc-client/internal/irc"
)

func TestParseAndSerializeIRCv3AndCRLFInjectionGuard(t *testing.T) {
	raw := "@time=2026-12-22T10:00:00Z;msgid=abc\\s123 :jinto!arch@jmjlabs.io PRIVMSG #systems :hello world!\r\n"
	msg, err := irc.ParseLine(raw)
	if err != nil {
		t.Fatalf("ParseLine: %v", err)
	}
	if msg.Tags["msgid"] != "abc 123" || msg.Prefix.Nick != "jinto" || msg.Prefix.Host != "jmjlabs.io" {
		t.Fatalf("unexpected parsed metadata: %+v", msg)
	}
	if msg.Command != "PRIVMSG" || len(msg.Params) != 2 || msg.Trailing() != "hello world!" {
		t.Fatalf("unexpected command/params: %+v", msg)
	}

	// Injected CRLF in user message must be stripped so client cannot smuggle raw IRC commands
	evil := irc.Message{
		Command: "PRIVMSG",
		Params:  []string{"#systems", "hi\r\nQUIT :pwned"},
	}
	wire, err := evil.Serialize()
	if err != nil {
		t.Fatalf("Serialize: %v", err)
	}
	if strings.Count(wire, "\n") != 1 || strings.Contains(wire, "\r\nQUIT") {
		t.Fatalf("CRLF injection was not neutralized: %q", wire)
	}
}

func TestNickCollisionPingPongRosterAndCTCP(t *testing.T) {
	cConn, sConn := net.Pipe()
	defer cConn.Close()

	var eventsMu sync.Mutex
	var events []string

	cli, err := irc.NewClient(cConn, irc.Config{
		Nick:     "jinto",
		AutoJoin: []string{"#systems"},
		OnEvent: func(formatted string, _ irc.Message) {
			eventsMu.Lock()
			events = append(events, formatted)
			eventsMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	serverDone := make(chan struct{})
	go func() {
		defer close(serverDone)
		defer sConn.Close()
		br := bufio.NewReader(sConn)

		readMsg := func() irc.Message {
			ln, rErr := br.ReadString('\n')
			if rErr != nil {
				return irc.Message{}
			}
			m, _ := irc.ParseLine(ln)
			return m
		}
		writeRaw := func(line string) {
			_, _ = sConn.Write([]byte(line + "\r\n"))
		}

		// 1. Initial NICK + USER -> reject "jinto" with 433 ERR_NICKNAMEINUSE
		m1 := readMsg()
		m2 := readMsg()
		if m1.Command != "NICK" || m2.Command != "USER" {
			t.Errorf("expected NICK then USER, got %s / %s", m1.Command, m2.Command)
			return
		}
		writeRaw(":irc.jmjlabs.local 433 * jinto :Nickname is already in use")

		// 2. Client must auto-retry with jinto_1 -> welcome with 001
		retry := readMsg()
		if retry.Command != "NICK" || retry.Params[0] != "jinto_1" {
			t.Errorf("expected fallback NICK jinto_1, got %+v", retry)
			return
		}
		writeRaw(":irc.jmjlabs.local 001 jinto_1 :Welcome to jmjlabs IRC")

		// 3. AutoJoin #systems
		joinMsg := readMsg()
		if joinMsg.Command != "JOIN" || joinMsg.Params[0] != "#systems" {
			t.Errorf("expected auto-JOIN #systems, got %+v", joinMsg)
			return
		}
		writeRaw(":jinto_1!jinto@127.0.0.1 JOIN #systems")
		writeRaw(":irc.jmjlabs.local 332 jinto_1 #systems :Go 1.27 Distributed Systems")
		writeRaw(":irc.jmjlabs.local 353 jinto_1 = #systems :@bot +alice jinto_1")

		// 4. Server PING -> client must reply PONG
		writeRaw("PING :keepalive-42")
		pong := readMsg()
		if pong.Command != "PONG" || pong.Trailing() != "keepalive-42" {
			t.Errorf("expected PONG keepalive-42, got %+v", pong)
			return
		}

		// 5. Server sends CTCP VERSION -> client replies NOTICE VERSION
		writeRaw(":bot!srv@jmjlabs.local PRIVMSG jinto_1 :\x01VERSION\x01")
		verReply := readMsg()
		if verReply.Command != "NOTICE" || !strings.Contains(verReply.Trailing(), "VERSION") {
			t.Errorf("expected CTCP VERSION NOTICE, got %+v", verReply)
			return
		}
	}()

	readDone := make(chan error, 1)
	go func() {
		readDone <- cli.ReadLoop()
	}()

	if err := cli.Register(); err != nil {
		t.Fatalf("Register: %v", err)
	}

	<-serverDone
	<-readDone

	if cli.CurrentNick() != "jinto_1" {
		t.Fatalf("expected currentNick jinto_1, got %q", cli.CurrentNick())
	}
	chs := cli.ChannelsSnapshot()
	if len(chs) != 1 || chs[0].Topic != "Go 1.27 Distributed Systems" || len(chs[0].Members) != 3 {
		t.Fatalf("unexpected channel state snapshot: %+v", chs)
	}
	_, pongs, reg := cli.Stats()
	if pongs != 1 || !reg {
		t.Fatalf("expected 1 pong and registered=true, got pongs=%d reg=%v", pongs, reg)
	}
}
