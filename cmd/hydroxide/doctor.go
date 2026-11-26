package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"slices"

	"github.com/emersion/hydroxide/config"
	"github.com/emersion/hydroxide/metrics"
)

func runDoctor(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: hydroxide doctor")
	}
	a, err := config.LoadAccess()
	if err != nil {
		return err
	}
	servers, err := readServerStatuses()
	if err != nil {
		return err
	}
	if len(servers) == 0 {
		fmt.Println("No running server reported status in this config directory.")
	}
	active := make(map[string][]liveEndpoint)
	for _, s := range servers {
		status := "not ready"
		if s.Ready {
			status = "ready"
		}
		fmt.Printf("Server %d (%s): %s\n", s.PID, s.Mode, status)
		for _, e := range s.Endpoints {
			group := e.Group
			if !e.Accepting {
				group = "disabled by policy"
			} else if group == "" {
				group = "unrestricted"
			}
			fmt.Printf("  Active: %s %s %s (%s)\n", e.Name, e.Protocol, e.Address, group)
			active[e.ConfiguredAddress] = append(active[e.ConfiguredAddress], e)
		}
	}
	if !a.Managed {
		fmt.Println("Policy: default listeners (actual addresses depend on server flags).")
		if len(servers) != 0 {
			return nil
		}
		a.Endpoints = map[string]config.Endpoint{
			"imap":    {Protocol: "imap", Address: "127.0.0.1:1143"},
			"smtp":    {Protocol: "smtp", Address: "127.0.0.1:1025"},
			"carddav": {Protocol: "carddav", Address: "127.0.0.1:8080"},
		}
	}
	if len(a.Endpoints) == 0 {
		fmt.Println("No mail endpoints configured.")
	}
	var probes []net.Listener
	defer func() {
		for _, l := range probes {
			l.Close()
		}
	}()
	conflict := false
	for _, name := range slices.Sorted(maps.Keys(a.Endpoints)) {
		e := a.Endpoints[name]
		fmt.Printf("Configured: %s %s %s", name, e.Protocol, e.Address)
		if e.Group != "" {
			fmt.Printf(" (group %q)", e.Group)
		}
		if entries := active[e.Address]; len(entries) != 0 {
			matching := slices.ContainsFunc(entries, func(f liveEndpoint) bool {
				return f.Name == name && f.Protocol == e.Protocol && f.Group == e.Group && f.Accepting
			})
			if matching {
				fmt.Println(" — active")
			} else {
				fmt.Println(" — active binding differs from saved policy")
			}
			continue
		}
		l, err := net.Listen("tcp", e.Address)
		if err != nil {
			fmt.Printf(" — cannot bind: %v\n", err)
			conflict = true
		} else {
			probes = append(probes, l)
			fmt.Println(" — not active; bind available")
		}
	}
	if conflict {
		return errors.New("one or more configured endpoints cannot bind")
	}
	return nil
}

func printMetrics(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: hydroxide metrics")
	}
	servers, err := readServerStatuses()
	if err != nil {
		return err
	}
	type row struct {
		PID     int              `json:"pid"`
		Mode    string           `json:"mode"`
		Metrics metrics.Snapshot `json:"metrics"`
	}
	rows := make([]row, 0, len(servers))
	for _, s := range servers {
		rows = append(rows, row{s.PID, s.Mode, s.Metrics})
	}
	encoder := json.NewEncoder(os.Stdout)
	encoder.SetIndent("", "  ")
	return encoder.Encode(rows)
}
