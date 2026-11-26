// Package protonmail implements a ProtonMail API client.
package protonmail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/ioutil"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"

	"github.com/emersion/hydroxide/metrics"
)

const Version = 3

const headerAPIVersion = "X-Pm-Apiversion"

// Use the default transport's connection pool, but bound the complete request,
// including reading the body. Callers may supply their own HTTPClient.
var defaultHTTPClient = &http.Client{Timeout: 45 * time.Second}

type resp struct {
	Code int
	*RawAPIError
}

type RawAPIError struct {
	Message string                 `json:"Error"`
	Details map[string]interface{} `json:"Details,omitempty"`
}

type APIError struct {
	Code    int
	Message string
	Details map[string]interface{}
}

func (r *resp) Err() error {
	if err := r.RawAPIError; err != nil {
		return &APIError{
			Code:    r.Code,
			Message: err.Message,
			Details: err.Details,
		}
	}
	return nil
}

type maybeError interface {
	Err() error
}

func (err *APIError) Error() string {
	msg := fmt.Sprintf("[%v] %v", err.Code, err.Message)
	if err.Code == 9001 {
		methodsStr := "captcha"
		if rawMethods, ok := err.Details["HumanVerificationMethods"].([]interface{}); ok && len(rawMethods) > 0 {
			var mList []string
			for _, m := range rawMethods {
				if s, ok := m.(string); ok {
					mList = append(mList, s)
				}
			}
			if len(mList) > 0 {
				methodsStr = strings.Join(mList, ",")
			}
		}
		if token, ok := err.Details["HumanVerificationToken"].(string); ok && token != "" {
			msg += fmt.Sprintf("\nVerification URL: https://verify.proton.me/?methods=%s&token=%s", methodsStr, token)
		} else {
			msg += "\nVerification URL: https://mail.proton.me"
		}
	}
	return msg
}

type Timestamp int64

func (t Timestamp) Time() time.Time {
	return time.Unix(int64(t), 0)
}

// Client is a ProtonMail API client.
type Client struct {
	RootURL    string
	AppVersion string
	Debug      bool

	HTTPClient *http.Client
	ReAuth     func() error
	// Context is set before use and can cancel all requests for a bridge login.
	Context context.Context

	authMu      sync.RWMutex
	refreshMu   sync.Mutex
	uid         string
	accessToken string
	keyRing     openpgp.EntityList
}

func (c *Client) setRequestAuthorization(req *http.Request) {
	c.authMu.RLock()
	defer c.authMu.RUnlock()
	if c.uid != "" && c.accessToken != "" {
		req.Header.Set("X-Pm-Uid", c.uid)
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	} else {
		req.Header.Del("X-Pm-Uid")
		req.Header.Del("Authorization")
	}
}

func (c *Client) setAuthorization(uid, token string) {
	c.authMu.Lock()
	c.uid, c.accessToken = uid, token
	c.authMu.Unlock()
}

// CopyAuthorization installs credentials obtained with a separate refresh client.
func (c *Client) CopyAuthorization(other *Client) {
	other.authMu.RLock()
	uid, token := other.uid, other.accessToken
	other.authMu.RUnlock()
	c.setAuthorization(uid, token)
}

func (c *Client) newRequest(method, path string, body io.Reader) (*http.Request, error) {
	ctx := c.Context
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, method, c.RootURL+path, body)
	if err != nil {
		return nil, err
	}

	req.Header.Set("X-Pm-Appversion", c.AppVersion)
	req.Header.Set(headerAPIVersion, strconv.Itoa(Version))
	c.setRequestAuthorization(req)
	return req, nil
}

func (c *Client) newJSONRequest(method, path string, body interface{}) (*http.Request, error) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		return nil, err
	}
	b := buf.Bytes()

	req, err := c.newRequest(method, path, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/json")
	req.GetBody = func() (io.ReadCloser, error) {
		return ioutil.NopCloser(bytes.NewReader(b)), nil
	}
	return req, nil
}

func (c *Client) do(req *http.Request) (result *http.Response, resultErr error) {
	start := time.Now()
	defer func() {
		status := 0
		if result != nil {
			status = result.StatusCode
		}
		metrics.ProtonAPI.Observe(start, resultErr != nil || status >= 400)
		if c.Debug {
			log.Printf("Proton API %s status=%d duration=%s", req.Method, status, time.Since(start).Round(time.Millisecond))
		}
	}()
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64; rv:101.0) Gecko/20100101 Firefox/101.0")

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = defaultHTTPClient
	}

	resp, err := httpClient.Do(req)
	if err != nil {
		return resp, err
	}

	// Check if access token has expired
	previousAuth := req.Header.Get("Authorization")
	canRetry := req.Body == nil || req.GetBody != nil
	if resp.StatusCode == http.StatusUnauthorized && previousAuth != "" && c.ReAuth != nil && canRetry {
		resp.Body.Close()
		c.refreshMu.Lock()
		c.setRequestAuthorization(req)
		var err error
		if req.Header.Get("Authorization") == previousAuth {
			err = c.ReAuth()
			c.setRequestAuthorization(req)
		}
		c.refreshMu.Unlock()
		if err != nil {
			return nil, err
		}
		if req.Body != nil {
			body, err := req.GetBody()
			if err != nil {
				return resp, err
			}
			req.Body = body
		}
		return httpClient.Do(req)
	}

	return resp, nil
}

func (c *Client) doJSON(req *http.Request, respData interface{}) error {
	req.Header.Set("Accept", "application/json")

	if respData == nil {
		respData = new(resp)
	}

	resp, err := c.do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if err := json.NewDecoder(resp.Body).Decode(respData); err != nil {
		metrics.ProtonJSONErrors.Add(1)
		return err
	}

	if maybeError, ok := respData.(maybeError); ok {
		if err := maybeError.Err(); err != nil {
			metrics.ProtonJSONErrors.Add(1)
			return err
		}
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Proton API returned HTTP %d", resp.StatusCode)
	}
	return nil
}
