package main

import (
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"net"
	"slices"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

type benchmarkAccount struct{ username, password string }
type benchmarkResult struct {
	login, inbox time.Duration
	failedStage  string
}

func benchmarkInbox(addr string, encrypted bool, account benchmarkAccount) benchmarkResult {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	var c net.Conn
	var err error
	if encrypted {
		c, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{MinVersion: tls.VersionTLS12})
	} else {
		c, err = dialer.Dial("tcp", addr)
	}
	if err != nil {
		return benchmarkResult{failedStage: "connect"}
	}
	defer c.Close()
	if !encrypted && !c.RemoteAddr().(*net.TCPAddr).IP.IsLoopback() {
		return benchmarkResult{failedStage: "plaintext non-loopback refused"}
	}
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	imapClient, err := client.New(c)
	if err != nil {
		return benchmarkResult{failedStage: "greeting"}
	}
	start := time.Now()
	if err := imapClient.Login(account.username, account.password); err != nil {
		return benchmarkResult{failedStage: "login"}
	}
	result := benchmarkResult{login: time.Since(start)}
	start = time.Now()
	if _, err := imapClient.Select(imap.InboxName, true); err != nil {
		result.failedStage = "read-only inbox open"
		return result
	}
	result.inbox = time.Since(start)
	return result
}

func runBenchmark(args []string) error {
	cmd := flag.NewFlagSet("bench", flag.ContinueOnError)
	addr := cmd.String("addr", "127.0.0.1:1143", "IMAP address")
	encrypted := cmd.Bool("tls", false, "Use implicit TLS and validate the server certificate")
	n := cmd.Int("n", 20, "Total attempts")
	workers := cmd.Int("concurrency", 2, "Concurrent IMAP clients")
	if err := cmd.Parse(args); err != nil {
		return err
	}
	if cmd.NArg() == 0 || *n < cmd.NArg() || *n > 10000 || *workers < 1 || *workers > 128 || *workers > *n {
		return errors.New("usage: hydroxide bench [-addr HOST:PORT] [-tls] [-n 1..10000] [-concurrency 1..128] <username>...")
	}
	if _, _, err := net.SplitHostPort(*addr); err != nil {
		return fmt.Errorf("invalid IMAP address: %w", err)
	}
	accounts := make([]benchmarkAccount, 0, cmd.NArg())
	for _, username := range cmd.Args() {
		var password string
		if cmd.NArg() == 1 {
			var err error
			password, err = askBridgePass()
			if err != nil {
				return err
			}
		} else {
			b, err := askPass(fmt.Sprintf("Bridge password for %q", username))
			if err != nil {
				return err
			}
			password = string(b)
		}
		accounts = append(accounts, benchmarkAccount{username, password})
	}
	jobs := make(chan benchmarkAccount, *n)
	results := make(chan benchmarkResult, *workers)
	for i := 0; i < *n; i++ {
		jobs <- accounts[i%len(accounts)]
	}
	close(jobs)
	start := time.Now()
	for i := 0; i < *workers; i++ {
		go func() {
			for a := range jobs {
				results <- benchmarkInbox(*addr, *encrypted, a)
			}
		}()
	}
	var login, inbox []time.Duration
	failures := make(map[string]int)
	for i := 0; i < *n; i++ {
		r := <-results
		if r.failedStage != "" {
			failures[r.failedStage]++
		}
		if r.login != 0 {
			login = append(login, r.login)
		}
		if r.inbox != 0 {
			inbox = append(inbox, r.inbox)
		}
	}
	fmt.Printf("Completed %d/%d inbox opens in %s with up to %d concurrent clients\n", len(inbox), *n, time.Since(start).Round(time.Millisecond), *workers)
	printLatency("IMAP login", login)
	printLatency("Read-only inbox open", inbox)
	if len(failures) != 0 {
		stages := []string{"connect", "plaintext non-loopback refused", "greeting", "login", "read-only inbox open"}
		for _, stage := range stages {
			if count := failures[stage]; count != 0 {
				fmt.Printf("Failures at %s: %d\n", stage, count)
			}
		}
		return errors.New("some IMAP benchmark attempts failed")
	}
	return nil
}

func printLatency(label string, samples []time.Duration) {
	if len(samples) == 0 {
		return
	}
	slices.Sort(samples)
	p := func(percent int) time.Duration {
		return samples[(len(samples)*percent+99)/100-1].Round(time.Microsecond)
	}
	fmt.Printf("%s: p50=%s p95=%s p99=%s\n", label, p(50), p(95), p(99))
}
