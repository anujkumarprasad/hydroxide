package smtp

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/emersion/go-message/mail"

	"github.com/emersion/hydroxide/protonmail"
)

func TestRequireEncryptionChecksAllRecipientsBeforeAnyDraft(t *testing.T) {
	entity, err := openpgp.NewEntity("Sender", "", "sender@example.test", nil)
	if err != nil {
		t.Fatal(err)
	}
	var private, public strings.Builder
	p, err := armor.Encode(&private, openpgp.PrivateKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := entity.SerializePrivate(p, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	p, err = armor.Encode(&public, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := entity.Serialize(p); err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	var mutations atomic.Int64
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/keys" {
			mutations.Add(1)
			http.Error(w, "unexpected upstream operation", http.StatusBadRequest)
			return
		}
		resp := map[string]any{"Code": 1000}
		if r.URL.Query().Get("Email") != "hidden@example.test" {
			resp["Keys"] = []protonmail.PublicKey{{Send: 1, PublicKey: public.String()}}
		}
		json.NewEncoder(w).Encode(resp)
	}))
	defer api.Close()
	c := &protonmail.Client{RootURL: api.URL}
	addrs := []*protonmail.Address{{Email: "sender@example.test", Keys: []*protonmail.PrivateKey{{PrivateKey: private.String()}}}}
	msg := strings.NewReader("From: sender@example.test\r\nTo: visible@example.test\r\nBcc: named@example.test\r\nSubject: fixture\r\n\r\nbody\r\n")
	err = SendEncryptedMail(c, &protonmail.User{}, openpgp.EntityList{entity}, addrs, []string{"visible@example.test", "named@example.test", "hidden@example.test"}, msg)
	if !errors.Is(err, errEncryptionRequired) || mutations.Load() != 0 {
		t.Fatalf("expected strict rejection before writing anything to Proton, got %v (%d mutations)", err, mutations.Load())
	}
	clear, encrypted, err := recipientKeys(c, []*mail.Address{{Address: "visible@example.test"}}, true)
	if err != nil || len(clear) != 0 || encrypted["visible@example.test"] == nil {
		t.Fatalf("usable key not accepted: %v", err)
	}
	clear, _, err = recipientKeys(c, []*mail.Address{{Address: "hidden@example.test"}}, false)
	if err != nil || len(clear) != 1 {
		t.Fatalf("optional mode should keep its cleartext fallback: %v, %v", clear, err)
	}
}
