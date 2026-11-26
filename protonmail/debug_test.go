package protonmail

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDebugExcludesRequestAndResponseSecrets(t *testing.T) {
	var logs bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(old) })

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Code":1000,"RefreshToken":"response-secret"}`))
	}))
	defer upstream.Close()
	c := &Client{RootURL: upstream.URL, Debug: true}
	c.setAuthorization("test-uid", "header-secret")
	req, err := c.newJSONRequest(http.MethodPost, "/test?private=query-secret", map[string]string{"RefreshToken": "request-secret"})
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		resp
		RefreshToken string
	}
	if err := c.doJSON(req, &response); err != nil {
		t.Fatal(err)
	}
	if response.RefreshToken != "response-secret" {
		t.Fatal("fixture did not return a token")
	}
	got := logs.String()
	if !strings.Contains(got, "POST status=200") {
		t.Fatalf("missing safe request summary: %q", got)
	}
	for _, secret := range []string{"request-secret", "response-secret", "header-secret", "query-secret", "test-uid"} {
		if strings.Contains(got, secret) {
			t.Fatalf("debug output includes %q: %s", secret, got)
		}
	}
}
