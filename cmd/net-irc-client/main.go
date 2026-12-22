package main

import (
	"bufio"
	"crypto/tls"
	"flag"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jmjlabs/net-irc-client/internal/demo"
	"github.com/jmjlabs/net-irc-client/internal/irc"
)

func main() {
	runDemo := flag.Bool("demo", false, "run self-contained RFC 2812 IRC session walkthrough and exit")
	serverAddr := flag.String("server", "irc.libera.chat:6697", "IRC server host:port")
	useTLS := flag.Bool("tls", true, "connect over TLS (RFC 7194 port 6697)")
	insecure := flag.Bool("insecure", false, "skip TLS certificate verification")
	nick := flag.String("nick", "jmjguest", "desired IRC nickname")
	user := flag.String("user", "", "IRC username (defaults to -nick)")
	realName := flag.String("realname", "jmjlabs net-irc-client", "IRC realname / gecos")
	pass := flag.String("pass", "", "optional server password (PASS)")
	channelsCSV := flag.String("channels", "", "comma-separated channels to auto-join after 001 welcome")
	timeout := flag.Duration("timeout", 15*time.Second, "TCP/TLS dial timeout")
	flag.Parse()

	if *runDemo {
		if err := demo.RunCLI(os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}

	var conn net.Conn
	var err error
	dialer := &net.Dialer{Timeout: *timeout}
	if *useTLS {
		host, _, sErr := net.SplitHostPort(*serverAddr)
		if sErr != nil {
			host = *serverAddr
		}
		conn, err = tls.DialWithDialer(dialer, "tcp", *serverAddr, &tls.Config{
			ServerName:         host,
			InsecureSkipVerify: *insecure,
		})
	} else {
		conn, err = dialer.Dial("tcp", *serverAddr)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "net-irc-client: dial failed: %v\n", err)
		os.Exit(1)
	}
	defer conn.Close()

	var autoJoin []string
	for _, ch := range strings.Split(*channelsCSV, ",") {
		if clean := strings.TrimSpace(ch); clean != "" {
			autoJoin = append(autoJoin, clean)
		}
	}

	client, err := irc.NewClient(conn, irc.Config{
		Nick:     *nick,
		User:     *user,
		RealName: *realName,
		Password: *pass,
		AutoJoin: autoJoin,
		OnEvent: func(formatted string, _ irc.Message) {
			fmt.Println(formatted)
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "net-irc-client: %v\n", err)
		os.Exit(1)
	}

	if err := client.Register(); err != nil {
		fmt.Fprintf(os.Stderr, "net-irc-client: register failed: %v\n", err)
		os.Exit(1)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		_ = client.HandleInput("/quit Caught interrupt signal")
		_ = conn.Close()
	}()

	readDone := make(chan error, 1)
	go func() {
		readDone <- client.ReadLoop()
	}()

	go func() {
		scanner := bufio.NewScanner(os.Stdin)
		for scanner.Scan() {
			line := scanner.Text()
			if err := client.HandleInput(line); err != nil {
				fmt.Fprintf(os.Stderr, "! %v\n", err)
			}
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "/quit") {
				return
			}
		}
	}()

	if rErr := <-readDone; rErr != nil {
		fmt.Fprintf(os.Stderr, "net-irc-client: connection closed: %v\n", rErr)
		os.Exit(1)
	}
}
