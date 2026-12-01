package protonmail

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
)

var challengeToken = regexp.MustCompile(`^[A-Za-z0-9_-]{1,512}$`)
var ownershipCode = regexp.MustCompile(`^[0-9]{4,12}$`)

// Ownership verification follows Proton's WebClients verification API.
func (c *Client) ownershipVerification(method, token, code string) (string, error) {
	if (method != "ownership-email" && method != "ownership-sms") || !challengeToken.MatchString(token) {
		return "", errors.New("invalid Proton ownership challenge")
	}
	path := "/core/v4/verification/" + method + "/" + token
	if code != "" {
		if !ownershipCode.MatchString(code) {
			return "", errors.New("enter the numeric verification code from Proton")
		}
		path += "/" + code
	}
	req, err := c.newRequest(http.MethodPost, path, nil)
	if err != nil {
		return "", errors.New("cannot create Proton ownership verification request")
	}
	var result struct {
		resp
		Token string
	}
	if err := c.doJSON(req, &result); err != nil {
		// HTTP errors may include the request URL, which contains the
		// challenge token and (on confirmation) the one-time code.
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			return "", fmt.Errorf("Proton rejected ownership verification (code %d)", apiErr.Code)
		}
		return "", errors.New("Proton ownership verification request failed")
	}
	return result.Token, nil
}

func (c *Client) SendOwnershipCode(method, token string) error {
	_, err := c.ownershipVerification(method, token, "")
	return err
}

func (c *Client) VerifyOwnershipCode(method, token, code string) (string, error) {
	if !ownershipCode.MatchString(code) {
		return "", errors.New("enter the numeric verification code from Proton")
	}
	proof, err := c.ownershipVerification(method, token, code)
	if err == nil && proof == "" {
		return "", errors.New("Proton did not return verification proof")
	}
	return proof, err
}
