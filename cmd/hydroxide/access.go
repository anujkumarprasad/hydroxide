package main

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/emersion/hydroxide/auth"
	"github.com/emersion/hydroxide/config"
)

const groupUsage = "usage: hydroxide group list | show <group> | create <group> | delete <group> | add <group> <username>... | remove <group> <username>..."
const endpointUsage = "usage: hydroxide endpoint list | add <name> <imap|smtp|carddav> <IP:port> <group> | set-group <name> <group> | remove <name> | use-defaults"
const accountUsage = "usage: hydroxide account list | show <username> | add <username> | remove <username>"

func runGroup(args []string) error {
	if len(args) == 0 {
		return errors.New(groupUsage)
	}
	switch args[0] {
	case "list", "show":
		if (args[0] == "list" && len(args) != 1) || (args[0] == "show" && len(args) != 2) {
			return errors.New(groupUsage)
		}
		a, err := config.LoadAccess()
		if err != nil {
			return err
		}
		names := slices.Sorted(maps.Keys(a.Groups))
		if args[0] == "show" {
			if _, ok := a.Groups[args[1]]; !ok {
				return fmt.Errorf("unknown group %q", args[1])
			}
			names = args[1:]
		}
		if len(names) == 0 {
			fmt.Println("No groups configured.")
		}
		for _, name := range names {
			fmt.Printf("%s (%d member(s))\n", name, len(a.Groups[name]))
			for _, username := range a.Groups[name] {
				fmt.Printf("  - %s\n", username)
			}
		}
		return nil
	case "create", "delete":
		if len(args) != 2 {
			return errors.New(groupUsage)
		}
	case "add", "remove":
		if len(args) < 3 {
			return errors.New(groupUsage)
		}
	default:
		return errors.New(groupUsage)
	}
	err := config.UpdateAccess(func(a *config.Access) error {
		action, group := args[0], args[1]
		members, exists := a.Groups[group]
		if action == "create" {
			if exists {
				return fmt.Errorf("group %q already exists", group)
			}
			a.Groups[group] = []string{}
			return nil
		}
		if !exists {
			return fmt.Errorf("unknown group %q", group)
		}
		switch action {
		case "delete":
			for name, e := range a.Endpoints {
				if e.Group == group {
					return fmt.Errorf("group %q is used by endpoint %q; remove or reassign the endpoint first", group, name)
				}
			}
			delete(a.Groups, group)
		case "add":
			saved, err := auth.ListUsernames()
			if err != nil {
				return err
			}
			for _, username := range args[2:] {
				if !slices.Contains(saved, username) {
					return fmt.Errorf("no saved account %q; run hydroxide account add first", username)
				}
				if !slices.Contains(members, username) {
					members = append(members, username)
				}
			}
			slices.Sort(members)
			a.Groups[group] = members
		case "remove":
			a.Groups[group] = slices.DeleteFunc(members, func(u string) bool { return slices.Contains(args[2:], u) })
		}
		return nil
	})
	return reportPolicyChange(err, "Running group-only listeners apply membership changes automatically.")
}

func runEndpoint(args []string) error {
	if len(args) == 0 {
		return errors.New(endpointUsage)
	}
	if args[0] == "list" {
		if len(args) != 1 {
			return errors.New(endpointUsage)
		}
		a, err := config.LoadAccess()
		if err != nil {
			return err
		}
		if !a.Managed {
			fmt.Println("Default listeners enabled; groups are not enforced.")
		} else if len(a.Endpoints) == 0 {
			fmt.Println("No endpoints configured; default listeners are disabled.")
		}
		for _, name := range slices.Sorted(maps.Keys(a.Endpoints)) {
			e := a.Endpoints[name]
			fmt.Printf("%s\t%s\t%s\tgroup: %s\n", name, e.Protocol, e.Address, e.Group)
		}
		return nil
	}
	err := config.UpdateAccess(func(a *config.Access) error {
		switch {
		case args[0] == "add" && len(args) == 5:
			if _, ok := a.Endpoints[args[1]]; ok {
				return fmt.Errorf("endpoint %q already exists", args[1])
			}
			a.Endpoints[args[1]] = config.Endpoint{Protocol: args[2], Address: args[3], Group: args[4]}
			a.Managed = true
		case args[0] == "set-group" && len(args) == 3:
			e, ok := a.Endpoints[args[1]]
			if !ok {
				return fmt.Errorf("unknown endpoint %q", args[1])
			}
			e.Group = args[2]
			a.Endpoints[args[1]] = e
		case args[0] == "remove" && len(args) == 2:
			if _, ok := a.Endpoints[args[1]]; !ok {
				return fmt.Errorf("unknown endpoint %q", args[1])
			}
			delete(a.Endpoints, args[1])
		case args[0] == "use-defaults" && len(args) == 1:
			if len(a.Endpoints) != 0 {
				return errors.New("remove all managed endpoints before enabling default listeners")
			}
			a.Managed = false
		default:
			return errors.New(endpointUsage)
		}
		return nil
	})
	switch args[0] {
	case "set-group":
		return reportPolicyChange(err, "Running group-only listeners apply group changes automatically.")
	case "remove":
		return reportPolicyChange(err, "Running group-only listeners revoke access automatically; restart to release the port.")
	default:
		return reportPolicyChange(err, "Restart Hydroxide to apply listener binding changes.")
	}
}

func reportPolicyChange(err error, message string) error {
	if err == nil {
		fmt.Println("Saved.", message)
	}
	return err
}

func showAccount(username string) error {
	a, err := config.LoadAccess()
	if err != nil {
		return err
	}
	users, err := auth.ListUsernames()
	if err != nil {
		return err
	}
	if !slices.Contains(users, username) {
		return fmt.Errorf("no saved account %q", username)
	}
	fmt.Printf("%s (saved)\n", username)
	for _, name := range slices.Sorted(maps.Keys(a.Groups)) {
		if a.Allows(name, username) {
			fmt.Printf("  group: %s\n", name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(a.Endpoints)) {
		e := a.Endpoints[name]
		if a.Allows(e.Group, username) {
			fmt.Printf("  endpoint: %s (%s %s)\n", name, e.Protocol, e.Address)
		}
	}
	return nil
}
