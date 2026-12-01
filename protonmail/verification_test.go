package protonmail

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOwnershipCodeRoutesAndRedirectProtection(t *testing.T) {
	var leaked atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(true)
	}))
	defer target.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("unexpected method %s", r.Method)
		}
		switch r.URL.Path {
		case "/core/v4/verification/ownership-email/challenge":
			w.Write([]byte(`{"Code":1000}`))
		case "/core/v4/verification/ownership-email/challenge/123456":
			w.Write([]byte(`{"Code":1000,"Token":"completed-proof"}`))
		case "/core/v4/verification/ownership-sms/challenge/111111":
			http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
		default:
			t.Errorf("unexpected route")
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()
	c := &Client{RootURL: upstream.URL}
	if err := c.SendOwnershipCode("ownership-email", "challenge"); err != nil {
		t.Fatal(err)
	}
	if proof, err := c.VerifyOwnershipCode("ownership-email", "challenge", "123456"); err != nil || proof != "completed-proof" {
		t.Fatalf("valid code not accepted: %v", err)
	}
	if _, err := c.VerifyOwnershipCode("ownership-sms", "challenge", "111111"); err == nil || strings.Contains(err.Error(), "111111") || leaked.Load() {
		t.Fatalf("redirect followed or sensitive error returned: %v", err)
	}
	if err := c.SendOwnershipCode("ownership-email", "../untrusted"); err == nil {
		t.Fatal("invalid token accepted")
	}
}

func TestHumanVerificationErrorOmitsChallenge(t *testing.T) {
	err := &APIError{Code: 9001, Message: "secret", Details: map[string]interface{}{"HumanVerificationToken": "secret"}}
	if strings.Contains(err.Error(), "secret") {
		t.Fatal("challenge secret leaked")
	}
}
