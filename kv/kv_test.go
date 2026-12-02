package kv

import (
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/hashicorp/vault/api"
)

func TestNormalizePath(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"/", ""},
		{"a/b", "a/b"},
		{"/a/b/", "a/b"},
		{"//a/b//", "a/b"},
		{"/a/", "a"},
	}
	for _, tt := range tests {
		if got := NormalizePath(tt.in); got != tt.want {
			t.Errorf("NormalizePath(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestJoinPath(t *testing.T) {
	tests := []struct {
		name     string
		segments []string
		want     string
	}{
		{"none", nil, ""},
		{"empty segment", []string{""}, ""},
		{"single", []string{"a"}, "a"},
		{"two", []string{"a", "b"}, "a/b"},
		{"slash trims", []string{"/a/", "/b/"}, "a/b"},
		{"drops empties", []string{"a", "", "b", ""}, "a/b"},
		{"mount and prefix", []string{"secret", "exports/app-a"}, "secret/exports/app-a"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := JoinPath(tt.segments...); got != tt.want {
				t.Errorf("JoinPath(%v) = %q, want %q", tt.segments, got, tt.want)
			}
		})
	}
}

func TestListPath(t *testing.T) {
	tests := []struct {
		name    string
		mount   string
		prefix  string
		version int
		want    string
	}{
		{"v1 basic", "secret", "exports/app-a", 1, "secret/exports/app-a"},
		{"v2 basic", "secret", "exports/app-a", 2, "secret/metadata/exports/app-a"},
		{"v1 empty prefix", "secret", "", 1, "secret"},
		{"v2 empty prefix", "secret", "", 2, "secret/metadata"},
		{"v1 slashes trimmed", "kv", "/legacy/creds/", 1, "kv/legacy/creds"},
		{"v2 slashes trimmed", "kv", "/legacy/creds/", 2, "kv/metadata/legacy/creds"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := listPath(tt.mount, tt.prefix, tt.version); got != tt.want {
				t.Errorf("listPath(%q, %q, %d) = %q, want %q", tt.mount, tt.prefix, tt.version, got, tt.want)
			}
		})
	}
}

func TestLeafPath(t *testing.T) {
	tests := []struct {
		prefix string
		leaf   string
		want   string
	}{
		{"exports/app-a", "db", "exports/app-a/db"},
		{"", "db", "db"},
		{"/exports/app-a/", "/db/", "exports/app-a/db"},
		{"exports/app-a", "db/inner", "exports/app-a/db/inner"},
	}
	for _, tt := range tests {
		if got := leafPath(tt.prefix, tt.leaf); got != tt.want {
			t.Errorf("leafPath(%q, %q) = %q, want %q", tt.prefix, tt.leaf, got, tt.want)
		}
	}
}

func TestParseListResult(t *testing.T) {
	tests := []struct {
		name       string
		secret     *api.Secret
		wantLeaves []string
		wantSubs   []string
	}{
		{
			name:       "nil secret",
			secret:     nil,
			wantLeaves: nil,
			wantSubs:   nil,
		},
		{
			name:       "nil data",
			secret:     &api.Secret{},
			wantLeaves: nil,
			wantSubs:   nil,
		},
		{
			name:       "empty data",
			secret:     &api.Secret{Data: map[string]interface{}{}},
			wantLeaves: nil,
			wantSubs:   nil,
		},
		{
			name: "leaves and subdirs",
			secret: &api.Secret{Data: map[string]interface{}{
				"keys": []interface{}{"db", "sub/", "api"},
			}},
			wantLeaves: []string{"db", "api"},
			wantSubs:   []string{"sub"},
		},
		{
			name: "subdirs only",
			secret: &api.Secret{Data: map[string]interface{}{
				"keys": []interface{}{"a/", "b/"},
			}},
			wantLeaves: nil,
			wantSubs:   []string{"a", "b"},
		},
		{
			name: "leaves only",
			secret: &api.Secret{Data: map[string]interface{}{
				"keys": []interface{}{"db"},
			}},
			wantLeaves: []string{"db"},
			wantSubs:   nil,
		},
		{
			name: "non-string elements ignored",
			secret: &api.Secret{Data: map[string]interface{}{
				"keys": []interface{}{"db", 42, nil, "api", "sub/", 7},
			}},
			wantLeaves: []string{"db", "api"},
			wantSubs:   []string{"sub"},
		},
		{
			name: "wrong type ignored",
			secret: &api.Secret{Data: map[string]interface{}{
				"keys": "db",
			}},
			wantLeaves: nil,
			wantSubs:   nil,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			leaves, subs := parseListResult(tt.secret)
			if !reflect.DeepEqual(leaves, tt.wantLeaves) {
				t.Errorf("leaves = %v, want %v", leaves, tt.wantLeaves)
			}
			if !reflect.DeepEqual(subs, tt.wantSubs) {
				t.Errorf("subdirs = %v, want %v", subs, tt.wantSubs)
			}
		})
	}
}

func TestToStringSlice(t *testing.T) {
	if got := toStringSlice(nil); got != nil {
		t.Errorf("toStringSlice(nil) = %v, want nil", got)
	}
	if got := toStringSlice("x"); got != nil {
		t.Errorf("toStringSlice(string) = %v, want nil", got)
	}
	if got := toStringSlice([]interface{}{"a", 1, "b"}); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("toStringSlice = %v, want [a b]", got)
	}
}

func TestIsNotFound(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain error", errors.New("boom"), false},
		{"404 direct", &api.ResponseError{StatusCode: 404}, true},
		{"403 direct", &api.ResponseError{StatusCode: 403}, false},
		{"500 direct", &api.ResponseError{StatusCode: 500}, false},
		{"wrapped 404", fmt.Errorf("outer: %w", &api.ResponseError{StatusCode: 404}), true},
		{"wrapped 500", fmt.Errorf("outer: %w", &api.ResponseError{StatusCode: 500}), false},
		{"wrapped plain", fmt.Errorf("outer: %w", errors.New("inner")), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isNotFound(tt.err); got != tt.want {
				t.Errorf("isNotFound(%v) = %v, want %v", tt.err, got, tt.want)
			}
		})
	}
}

func TestKVFor(t *testing.T) {
	client, err := api.NewClient(&api.Config{Address: "http://127.0.0.1:8200"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	for _, version := range []int{1, 2} {
		kc, err := kvFor(client, "secret", version)
		if err != nil {
			t.Errorf("kvFor version %d: unexpected error %v", version, err)
		}
		if kc == nil {
			t.Errorf("kvFor version %d: nil client", version)
		}
	}
	for _, version := range []int{0, 3, -1} {
		if _, err := kvFor(client, "secret", version); err == nil {
			t.Errorf("kvFor version %d: expected error", version)
		}
	}
}

func TestNewVaultClient(t *testing.T) {
	client, err := api.NewClient(&api.Config{Address: "http://127.0.0.1:8200"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	vc := NewVaultClient(client, "vault-a")
	if vc.Label() != "vault-a" {
		t.Errorf("Label() = %q, want %q", vc.Label(), "vault-a")
	}
	if vc.client != client {
		t.Error("wrapped client mismatch")
	}
}
