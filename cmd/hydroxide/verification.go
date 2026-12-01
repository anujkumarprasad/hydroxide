package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"regexp"
	"strings"

	"golang.org/x/term"

	"github.com/emersion/hydroxide/protonmail"
)

const maxVerificationSteps = 5

var captchaToken = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)

type verificationClient interface {
	AuthWithVerification(username, password string, info *protonmail.AuthInfo, token, method string) (*protonmail.Auth, error)
	SendOwnershipCode(method, token string) error
	VerifyOwnershipCode(method, token, code string) (string, error)
}

func verifyInteractively(c verificationClient, username, password string, info *protonmail.AuthInfo) (*protonmail.Auth, error) {
	a, err := c.AuthWithVerification(username, password, info, "", "")
	var challenge *protonmail.APIError
	if !errors.As(err, &challenge) || challenge.Code != 9001 {
		return a, err
	}
	f := os.Stdin
	if !term.IsTerminal(int(f.Fd())) {
		f, err = os.Open("/dev/tty")
		if err != nil {
			return nil, errors.New("Proton verification needs an interactive terminal; use podman exec -it")
		}
		defer f.Close()
	}
	return followVerification(c, username, password, info, challenge, bufio.NewReader(f), os.Stderr, askPass)
}

func followVerification(c verificationClient, username, password string, info *protonmail.AuthInfo, challenge *protonmail.APIError, input *bufio.Reader, output io.Writer, readCode func(string) ([]byte, error)) (*protonmail.Auth, error) {
	readLine := func() (string, error) {
		line, err := input.ReadString('\n')
		if err != nil {
			return "", errors.New("Proton verification interrupted; start account add again")
		}
		return strings.TrimSpace(line), nil
	}
	for step := 0; step < maxVerificationSteps; step++ {
		token, _ := challenge.Details["HumanVerificationToken"].(string)
		if !captchaToken.MatchString(token) {
			return nil, errors.New("Proton did not provide a usable verification challenge; sign in at https://mail.proton.me and try again")
		}
		methods, _ := challenge.Details["HumanVerificationMethods"].([]interface{})
		var offered []string
		options := []string{"captcha", "ownership-email", "ownership-sms"}
		for _, option := range options {
			for _, raw := range methods {
				if method, ok := raw.(string); ok && method == option {
					offered = append(offered, option)
					break
				}
			}
		}
		if len(offered) == 0 {
			return nil, errors.New("Proton requires a verification method this client does not support; sign in at https://mail.proton.me and try again")
		}
		fmt.Fprintln(output, "\nProton requires human verification.")
		method := offered[0]
		if len(offered) > 1 || method != "captcha" {
			fmt.Fprintf(output, "Choose a method (%s), or press Enter to cancel: ", strings.Join(offered, ", "))
			selected, err := readLine()
			if err != nil {
				return nil, err
			}
			if !containsMethod(offered, selected) {
				return nil, errors.New("Proton verification cancelled or invalid method")
			}
			method = selected
		}
		proof := token
		if method == "captcha" {
			query := url.Values{"methods": {method}, "token": {token}}
			fmt.Fprintf(output, "Complete the CAPTCHA in your browser:\nhttps://verify.proton.me/?%s\nPress Enter after Proton confirms completion: ", query.Encode())
			if _, err := readLine(); err != nil {
				return nil, err
			}
		} else {
			if err := c.SendOwnershipCode(method, token); err != nil {
				return nil, err
			}
			code, err := readCode("Proton ownership verification code")
			if err != nil {
				return nil, errors.New("could not read the Proton verification code")
			}
			proof, err = c.VerifyOwnershipCode(method, token, strings.TrimSpace(string(code)))
			if err != nil {
				return nil, err
			}
		}
		fmt.Fprintln(output, "\nContinuing Proton sign-in...")
		a, err := c.AuthWithVerification(username, password, info, proof, method)
		var next *protonmail.APIError
		if !errors.As(err, &next) || next.Code != 9001 {
			return a, err
		}
		challenge = next
	}
	return nil, errors.New("Proton still requires verification after several attempts; sign in at https://mail.proton.me and try again")
}

func containsMethod(methods []string, want string) bool {
	for _, method := range methods {
		if want == method {
			return true
		}
	}
	return false
}
