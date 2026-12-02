package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/hashicorp/vault/api"

	"github.com/the-maldridge/vsync/config"
)

func newLoginServer(t *testing.T, logins *atomic.Int32, lastBody *atomic.Value, noToken bool) *api.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/auth/pki/login" || r.Method != http.MethodPut && r.Method != http.MethodPost {
			w.WriteHeader(404)
			return
		}
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		lastBody.Store(body)
		n := logins.Add(1)
		tok := "token-" + strconv.Itoa(int(n))
		if noToken {
			tok = ""
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"auth": map[string]interface{}{"client_token": tok},
		})
	}))
	t.Cleanup(srv.Close)

	cfg := api.DefaultConfig()
	cfg.Address = srv.URL
	cfg.MaxRetries = 0
	c, err := api.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestLoginSetsAndReplacesToken(t *testing.T) {
	var logins atomic.Int32
	var last atomic.Value
	c := newLoginServer(t, &logins, &last, false)
	v := config.VaultConfig{Cert: config.CertConfig{MountPath: "pki", Role: "vsync"}}

	if err := Login(t.Context(), c, v); err != nil {
		t.Fatalf("first Login: %v", err)
	}
	if got := c.Token(); got != "token-1" {
		t.Errorf("token = %q, want token-1", got)
	}
	if body, _ := last.Load().(map[string]interface{}); body["name"] != "vsync" {
		t.Errorf("login body = %v, want role name vsync", body)
	}

	// A second login must replace the token (this is the renewal path).
	if err := Login(t.Context(), c, v); err != nil {
		t.Fatalf("second Login: %v", err)
	}
	if got := c.Token(); got != "token-2" {
		t.Errorf("token after relogin = %q, want token-2", got)
	}
}

func TestLoginRejectsMissingToken(t *testing.T) {
	var logins atomic.Int32
	var last atomic.Value
	c := newLoginServer(t, &logins, &last, true)
	v := config.VaultConfig{Cert: config.CertConfig{MountPath: "pki"}}
	if err := Login(t.Context(), c, v); err == nil {
		t.Fatal("Login: want error when Vault returns no token")
	}
}

func TestLoginFailure(t *testing.T) {
	var logins atomic.Int32
	var last atomic.Value
	c := newLoginServer(t, &logins, &last, false)
	// Wrong mount path: the fake only serves auth/pki/login.
	v := config.VaultConfig{Name: "x", Cert: config.CertConfig{MountPath: "cert"}}
	if err := Login(t.Context(), c, v); err == nil {
		t.Fatal("Login: want error for unknown mount")
	}
}

func TestLabel(t *testing.T) {
	if got := Label(config.VaultConfig{Name: "n", Address: "a"}); got != "n" {
		t.Errorf("Label = %q, want n", got)
	}
	if got := Label(config.VaultConfig{Address: "a"}); got != "a" {
		t.Errorf("Label = %q, want a", got)
	}
}
