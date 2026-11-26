package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/config"
	"github.com/emersion/hydroxide/metrics"
)

type serverStatus struct {
	Mode      string
	Accounts  map[string]auth.State
	PID       int
	Ready     bool
	Endpoints []liveEndpoint
	Metrics   metrics.Snapshot
}

type liveEndpoint struct {
	Name, Protocol, Address, ConfiguredAddress, Group string
	Accepting                                         bool
}

type runtimeState struct {
	mu        sync.Mutex
	ready     bool
	endpoints map[string]liveEndpoint
}

type runtimeKey struct{}

func updateRuntimeEndpoint(ctx context.Context, e boundEndpoint, group string, accepting bool) {
	if rt, ok := ctx.Value(runtimeKey{}).(*runtimeState); ok {
		rt.mu.Lock()
		rt.endpoints[e.name] = liveEndpoint{e.name, e.Protocol, e.Addr().String(), e.Address, group, accepting}
		rt.mu.Unlock()
	}
}

func setRuntimeReady(ctx context.Context) {
	if rt, ok := ctx.Value(runtimeKey{}).(*runtimeState); ok {
		rt.mu.Lock()
		rt.ready = true
		rt.mu.Unlock()
	}
}

func (rt *runtimeState) snapshot() (bool, []liveEndpoint) {
	if rt == nil {
		return false, nil
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	endpoints := make([]liveEndpoint, 0, len(rt.endpoints))
	accepting := false
	for _, e := range rt.endpoints {
		endpoints = append(endpoints, e)
		accepting = accepting || e.Accepting
	}
	sort.Slice(endpoints, func(i, j int) bool { return endpoints[i].Name < endpoints[j].Name })
	return rt.ready && accepting, endpoints
}

// The private Unix socket reports runtime state only; there is no remote admin API.
func statusListener(mode string, manager *auth.Manager, rt *runtimeState) (net.Listener, error) {
	name := "status-" + strconv.Itoa(os.Getpid()) + "-" + strconv.FormatInt(time.Now().UnixNano(), 36) + ".sock"
	path, err := config.Path(name)
	if err != nil {
		return nil, err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		return nil, err
	}
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.SetWriteDeadline(time.Now().Add(time.Second))
			states, _ := manager.Status()
			ready, endpoints := rt.snapshot()
			_ = json.NewEncoder(conn).Encode(serverStatus{
				Mode: mode, Accounts: states, PID: os.Getpid(), Ready: ready,
				Endpoints: endpoints, Metrics: metrics.Read(),
			})
			conn.Close()
		}
	}()
	return l, nil
}

func readServerStatuses() ([]serverStatus, error) {
	path, err := config.Path("status.sock")
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var statuses []serverStatus
	for _, entry := range entries {
		name := entry.Name()
		if entry.Type()&os.ModeSocket == 0 || !strings.HasPrefix(name, "status-") || !strings.HasSuffix(name, ".sock") {
			continue
		}
		conn, err := net.DialTimeout("unix", filepath.Join(dir, name), time.Second)
		if err != nil {
			continue // A stopped server may have left a socket after a hard kill.
		}
		conn.SetReadDeadline(time.Now().Add(time.Second))
		var status serverStatus
		if err := json.NewDecoder(conn).Decode(&status); err == nil {
			statuses = append(statuses, status)
		}
		conn.Close()
	}
	return statuses, nil
}

func printStatus() error {
	usernames, err := auth.ListUsernames()
	if err != nil {
		return err
	}
	if len(usernames) == 0 {
		fmt.Println("No saved accounts.")
		return nil
	}
	statuses, err := readServerStatuses()
	if err != nil {
		return err
	}
	fmt.Printf("%d saved account(s):\n", len(usernames))
	for _, username := range usernames {
		fmt.Printf("- %s", username)
		if len(statuses) == 0 {
			fmt.Printf(" — %s (no server status available)", auth.Saved)
		}
		for _, status := range statuses {
			state := status.Accounts[username]
			if state == "" {
				state = auth.Saved
			}
			fmt.Printf(" — %s: %s", status.Mode, state)
		}
		fmt.Println()
	}
	return nil
}

func runServer(mode string, run func(context.Context, *auth.Manager) error) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rt := &runtimeState{endpoints: make(map[string]liveEndpoint)}
	runCtx := context.WithValue(ctx, runtimeKey{}, rt)
	manager := auth.NewManager(newClient)
	go manager.Watch(ctx)
	l, err := statusListener(mode, manager, rt)
	if err != nil {
		log.Printf("runtime status unavailable: %v", err)
	} else {
		defer l.Close()
	}
	done := make(chan error, 1)
	go func() { done <- run(runCtx, manager) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return nil
	}
}
