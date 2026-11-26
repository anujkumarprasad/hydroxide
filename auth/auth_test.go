package auth

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/emersion/hydroxide/protonmail"
)

func TestRemoveUser(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	if err := RemoveUser("missing"); err == nil {
		t.Fatal("removing a user with no saved logins succeeded")
	}
	if err := saveAuths(map[string]string{"alice": "saved-alice", "bob": "saved-bob"}); err != nil {
		t.Fatal(err)
	}
	if err := RemoveUser("alice"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveUser("alice"); err == nil {
		t.Fatal("removing the same user twice succeeded")
	}
	auths, err := readCachedAuths()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(auths, map[string]string{"bob": "saved-bob"}) {
		t.Fatalf("unexpected saved logins: %v", auths)
	}
	if err := RemoveUser("bob"); err != nil {
		t.Fatal(err)
	}
	if users, err := ListUsernames(); err != nil || len(users) != 0 {
		t.Fatalf("after removing the last user: users = %v, err = %v", users, err)
	}
}

func TestConcurrentAccountUpdates(t *testing.T) {
	if username := os.Getenv("HYDROXIDE_TEST_ADD_USER"); username != "" {
		if err := EncryptAndSave(&CachedAuth{}, username, &[32]byte{}); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	const count = 8
	results := make(chan error, count)
	for i := 0; i < count; i++ {
		go func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestConcurrentAccountUpdates$")
			cmd.Env = append(os.Environ(), fmt.Sprintf("HYDROXIDE_TEST_ADD_USER=user%d", i))
			out, err := cmd.CombinedOutput()
			if err != nil {
				err = fmt.Errorf("%w: %s", err, out)
			}
			results <- err
		}()
	}
	for i := 0; i < count; i++ {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	if users, err := ListUsernames(); err != nil || len(users) != count {
		t.Fatalf("expected %d users, got %v, %v", count, users, err)
	}
}

func TestRefreshCannotRestoreRemovedOrReplacedAccount(t *testing.T) {
	for _, replace := range []bool{false, true} {
		t.Run(fmt.Sprintf("replace=%v", replace), func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			key, password, err := GeneratePassword()
			if err != nil {
				t.Fatal(err)
			}
			if err := EncryptAndSave(&CachedAuth{}, "alice", key); err != nil {
				t.Fatal(err)
			}
			m := NewManager(func() *protonmail.Client { return new(protonmail.Client) })
			calls := 0
			m.authenticate = func(_ *protonmail.Client, _ *CachedAuth, _ string) (openpgp.EntityList, error) {
				calls++
				if calls == 2 {
					// The refresh has already read Alice's original entry.
					if err := RemoveUser("alice"); err != nil {
						t.Fatal(err)
					}
					if replace {
						if err := EncryptAndSave(&CachedAuth{}, "alice", &[32]byte{}); err != nil {
							t.Fatal(err)
						}
					}
				}
				return nil, nil
			}
			c, _, err := m.Auth("alice", password)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.ReAuth(); !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("stale refresh returned %v", err)
			}
			states, err := m.Status()
			if err != nil {
				t.Fatal(err)
			}
			var want State
			if replace {
				want = Saved
			}
			if states["alice"] != want || c.Context.Err() == nil {
				t.Fatalf("states = %v; old context error = %v", states, c.Context.Err())
			}
			restarted := NewManager(m.newClient)
			if _, _, err := restarted.Auth("alice", password); !errors.Is(err, ErrUnauthorized) {
				t.Fatalf("old password accepted after restart: %v", err)
			}
		})
	}
}

func TestStatusNeedsSignIn(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	key, password, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	if err := EncryptAndSave(&CachedAuth{}, "alice", key); err != nil {
		t.Fatal(err)
	}
	m := NewManager(func() *protonmail.Client { return new(protonmail.Client) })
	check := func(want State) {
		t.Helper()
		states, err := m.Status()
		if err != nil || states["alice"] != want {
			t.Fatalf("status = %v, %v; want %q", states, err, want)
		}
	}
	check(Saved)
	m.authenticate = func(*protonmail.Client, *CachedAuth, string) (openpgp.EntityList, error) {
		return nil, errNeedsSignIn
	}
	if _, _, err := m.Auth("alice", password); !errors.Is(err, errNeedsSignIn) {
		t.Fatalf("expected sign-in error, got %v", err)
	}
	check(NeedsSignIn)
	if err := EncryptAndSave(&CachedAuth{}, "alice", key); err != nil {
		t.Fatal(err)
	}
	check(Saved)
	m.authenticate = func(*protonmail.Client, *CachedAuth, string) (openpgp.EntityList, error) {
		return nil, nil
	}
	if _, _, err := m.Auth("alice", password); err != nil {
		t.Fatal(err)
	}
	check(Connected)
}

func TestLegacyAccountSurvivesRefresh(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	key, password, err := GeneratePassword()
	if err != nil {
		t.Fatal(err)
	}
	entry, err := encrypt([]byte(`{"RefreshToken":"legacy-token"}`), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := saveAuths(map[string]string{"alice": entry}); err != nil {
		t.Fatal(err)
	}
	m := NewManager(func() *protonmail.Client { return new(protonmail.Client) })
	m.authenticate = func(_ *protonmail.Client, cached *CachedAuth, _ string) (openpgp.EntityList, error) {
		cached.RefreshToken = "updated-token"
		return nil, nil
	}
	c, _, err := m.Auth("alice", password)
	if err != nil {
		t.Fatal(err)
	}
	states, err := m.Status()
	if err != nil || states["alice"] != Connected || c.Context.Err() != nil {
		t.Fatalf("migrated account not connected: %v, %v", states, err)
	}
	auths, err := readCachedAuths()
	if err != nil {
		t.Fatal(err)
	}
	// The entry remains directly decryptable by older versions.
	if _, err := decrypt(auths["alice"], key); err != nil {
		t.Fatal(err)
	}
}
