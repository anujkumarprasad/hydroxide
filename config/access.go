package config

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"time"

	"go.etcd.io/bbolt"
)

// Access is the saved listener and group policy. Bindings are set at startup;
// running managed listeners can reload their membership and group assignments.
type Access struct {
	Managed   bool
	Groups    map[string][]string
	Endpoints map[string]Endpoint
}

type Endpoint struct {
	Protocol string
	Address  string
	Group    string
}

func emptyAccess() *Access {
	return &Access{Groups: make(map[string][]string), Endpoints: make(map[string]Endpoint)}
}

var (
	accessBucket = []byte("access")
	accessKey    = []byte("policy")
	policyName   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)
)

func decodeAccess(tx *bbolt.Tx) (*Access, error) {
	a := emptyAccess()
	if b := tx.Bucket(accessBucket); b != nil {
		if data := b.Get(accessKey); data != nil {
			if err := json.Unmarshal(data, a); err != nil {
				return nil, fmt.Errorf("read access policy: %w", err)
			}
		}
	}
	if err := a.validate(); err != nil {
		return nil, err
	}
	return a, nil
}

func LoadAccess() (*Access, error) {
	path, err := Path("access.db")
	if err != nil {
		return nil, err
	}
	db, err := bbolt.Open(path, 0600, &bbolt.Options{ReadOnly: true, Timeout: 5 * time.Second})
	if os.IsNotExist(err) {
		return emptyAccess(), nil
	}
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var a *Access
	err = db.View(func(tx *bbolt.Tx) error {
		a, err = decodeAccess(tx)
		return err
	})
	return a, err
}

// UpdateAccess serializes changes across processes and commits them atomically.
func UpdateAccess(edit func(*Access) error) error {
	path, err := Path("access.db")
	if err != nil {
		return err
	}
	db, err := bbolt.Open(path, 0600, &bbolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return err
	}
	defer db.Close()
	return db.Update(func(tx *bbolt.Tx) error {
		a, err := decodeAccess(tx)
		if err != nil {
			return err
		}
		if err := edit(a); err != nil {
			return err
		}
		if err := a.validate(); err != nil {
			return err
		}
		data, err := json.Marshal(a)
		if err != nil {
			return err
		}
		b, err := tx.CreateBucketIfNotExists(accessBucket)
		if err != nil {
			return err
		}
		return b.Put(accessKey, data)
	})
}

func (a *Access) validate() error {
	if a.Groups == nil || a.Endpoints == nil || (!a.Managed && len(a.Endpoints) != 0) {
		return fmt.Errorf("invalid listener policy")
	}
	addresses := make(map[netip.AddrPort]string)
	for name := range a.Groups {
		if !policyName.MatchString(name) {
			return fmt.Errorf("invalid group name %q: use 1–64 letters, digits, hyphens or underscores, starting with a letter or digit", name)
		}
	}
	for name, e := range a.Endpoints {
		if !policyName.MatchString(name) {
			return fmt.Errorf("invalid endpoint name %q: use 1–64 letters, digits, hyphens or underscores, starting with a letter or digit", name)
		}
		if _, ok := a.Groups[e.Group]; !ok {
			return fmt.Errorf("endpoint %q refers to unknown group %q", name, e.Group)
		}
		switch e.Protocol {
		case "imap", "smtp", "carddav":
		default:
			return fmt.Errorf("endpoint %q: protocol must be imap, smtp, or carddav", name)
		}
		addr, err := netip.ParseAddrPort(e.Address)
		if err != nil || addr.Port() == 0 {
			return fmt.Errorf("endpoint %q: address must be an IP and nonzero port, e.g. 127.0.0.1:2143", name)
		}
		addr = netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
		if other, ok := addresses[addr]; ok {
			return fmt.Errorf("endpoints %q and %q use the same address", other, name)
		}
		addresses[addr] = name
	}
	return nil
}

func (a *Access) Allows(group, username string) bool {
	return slices.Contains(a.Groups[group], username)
}
