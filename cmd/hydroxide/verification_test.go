package main

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/emersion/hydroxide/protonmail"
)

type verificationFixture struct {
	auth   func(token, method string) (*protonmail.Auth, error)
	send   func(method, token string) error
	verify func(method, token, code string) (string, error)
}

func (c verificationFixture) AuthWithVerification(_, _ string, _ *protonmail.AuthInfo, token, method string) (*protonmail.Auth, error) {
	return c.auth(token, method)
}
func (c verificationFixture) SendOwnershipCode(method, token string) error {
	return c.send(method, token)
}
func (c verificationFixture) VerifyOwnershipCode(method, token, code string) (string, error) {
	return c.verify(method, token, code)
}

func challengeFor(token string, methods ...string) *protonmail.APIError {
	raw := make([]interface{}, 0, len(methods))
	for _, method := range methods {
		raw = append(raw, method)
	}
	return &protonmail.APIError{Code: 9001, Details: map[string]interface{}{
		"HumanVerificationToken": token, "HumanVerificationMethods": raw,
	}}
}

func TestCaptchaThenOwnershipVerification(t *testing.T) {
	for _, choice := range []string{"ownership-email", "ownership-sms"} {
		t.Run(choice, func(t *testing.T) {
			var output bytes.Buffer
			var sent, verified bool
			f := verificationFixture{
				auth: func(token, method string) (*protonmail.Auth, error) {
					switch {
					case token == "captcha-test" && method == "captcha":
						return nil, challengeFor("ownership-test", "ownership-email", "ownership-sms")
					case token == "completed-proof" && method == choice && sent && verified:
						return &protonmail.Auth{UID: "test-user"}, nil
					default:
						return nil, errors.New("unexpected auth retry")
					}
				},
				send: func(method, token string) error {
					sent = method == choice && token == "ownership-test"
					return nil
				},
				verify: func(method, token, code string) (string, error) {
					verified = method == choice && token == "ownership-test" && code == "123456"
					return "completed-proof", nil
				},
			}
			input := bufio.NewReader(strings.NewReader("\n" + choice + "\n"))
			a, err := followVerification(f, "test-user", "password", nil, challengeFor("captcha-test", "captcha"), input, &output, func(string) ([]byte, error) {
				return []byte("123456"), nil
			})
			if err != nil || a == nil || a.UID != "test-user" || !sent || !verified {
				t.Fatalf("verification failed: %v", err)
			}
			for _, secret := range []string{"ownership-test", "completed-proof", "123456"} {
				if strings.Contains(output.String(), secret) {
					t.Fatalf("verification output leaked %q", secret)
				}
			}
		})
	}
}

func TestVerificationEOFAndRetryLimit(t *testing.T) {
	for _, tc := range []struct {
		lines string
		calls int
	}{{"", 0}, {strings.Repeat("\n", maxVerificationSteps+1), maxVerificationSteps}} {
		calls := 0
		challenge := challengeFor("fixture", "captcha")
		f := verificationFixture{auth: func(_, _ string) (*protonmail.Auth, error) {
			calls++
			return nil, challenge
		}}
		a, err := followVerification(f, "", "", nil, challenge, bufio.NewReader(strings.NewReader(tc.lines)), &bytes.Buffer{}, nil)
		if err == nil || a != nil || calls != tc.calls {
			t.Fatalf("expected %d retries, got %d (%v)", tc.calls, calls, err)
		}
	}
}
