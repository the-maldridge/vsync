package kv

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/hashicorp/vault/api"

	"github.com/the-maldridge/vsync/config"
)

// fakeVault is a minimal in-memory Vault KV v1/v2 server.
type fakeVault struct {
	mu       sync.Mutex
	version  int
	mount    string
	secrets  map[string]map[string]interface{} // mount-relative path -> data
	failPuts map[string]bool                   // mount-relative path -> respond 500
	srv      *httptest.Server
}

func newFakeVault(t *testing.T, mount string, version int) *fakeVault {
	t.Helper()
	f := &fakeVault{
		version:  version,
		mount:    mount,
		secrets:  map[string]map[string]interface{}{},
		failPuts: map[string]bool{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeVault) client(t *testing.T, label string) *Client {
	t.Helper()
	cfg := api.DefaultConfig()
	cfg.Address = f.srv.URL
	cfg.MaxRetries = 0
	c, err := api.NewClient(cfg)
	if err != nil {
		t.Fatalf("api.NewClient: %v", err)
	}
	c.SetToken("test")
	return NewVaultClient(c, label)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeVault) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	p := strings.TrimPrefix(r.URL.Path, "/v1/")
	rest, ok := strings.CutPrefix(p, f.mount+"/")
	if !ok {
		writeJSON(w, 404, map[string]interface{}{"errors": []string{}})
		return
	}

	isList := r.URL.Query().Get("list") == "true" || r.Method == "LIST"
	var logical string
	switch {
	case f.version == 2 && strings.HasPrefix(rest, "metadata/"):
		logical = strings.TrimPrefix(rest, "metadata/")
	case f.version == 2 && strings.HasPrefix(rest, "data/"):
		logical = strings.TrimPrefix(rest, "data/")
	case f.version == 1:
		logical = rest
	default:
		writeJSON(w, 404, map[string]interface{}{"errors": []string{}})
		return
	}
	logical = strings.Trim(logical, "/")

	if isList {
		seen := map[string]bool{}
		for k := range f.secrets {
			tail, ok := strings.CutPrefix(k, logical+"/")
			if !ok {
				continue
			}
			if i := strings.Index(tail, "/"); i >= 0 {
				tail = tail[:i+1]
			}
			seen[tail] = true
		}
		if len(seen) == 0 {
			writeJSON(w, 404, map[string]interface{}{"errors": []string{}})
			return
		}
		keys := make([]string, 0, len(seen))
		for k := range seen {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		writeJSON(w, 200, map[string]interface{}{"data": map[string]interface{}{"keys": keys}})
		return
	}

	switch r.Method {
	case http.MethodGet:
		data, ok := f.secrets[logical]
		if !ok {
			writeJSON(w, 404, map[string]interface{}{"errors": []string{}})
			return
		}
		if f.version == 2 {
			writeJSON(w, 200, map[string]interface{}{"data": map[string]interface{}{
				"data":     f.secrets[logical],
				"metadata": map[string]interface{}{"version": 1},
			}})
			return
		}
		writeJSON(w, 200, map[string]interface{}{"data": data})
	case http.MethodPut, http.MethodPost:
		if f.failPuts[logical] {
			writeJSON(w, 500, map[string]interface{}{"errors": []string{"boom"}})
			return
		}
		body, _ := io.ReadAll(r.Body)
		var in map[string]interface{}
		if err := json.Unmarshal(body, &in); err != nil {
			writeJSON(w, 400, map[string]interface{}{"errors": []string{err.Error()}})
			return
		}
		if f.version == 2 {
			d, _ := in["data"].(map[string]interface{})
			f.secrets[logical] = d
			writeJSON(w, 200, map[string]interface{}{"data": map[string]interface{}{"version": 1}})
			return
		}
		f.secrets[logical] = in
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}

func (f *fakeVault) snapshot() map[string]map[string]interface{} {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]map[string]interface{}{}
	for k, v := range f.secrets {
		out[k] = v
	}
	return out
}

func testLogger(buf *bytes.Buffer) *slog.Logger {
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// logField returns the value of key in the first log record whose msg matches.
func logField(t *testing.T, buf *bytes.Buffer, msg, key string) interface{} {
	t.Helper()
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		var rec map[string]interface{}
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			continue
		}
		if rec["msg"] == msg {
			return rec[key]
		}
	}
	t.Fatalf("no log record %q in %s", msg, buf.String())
	return nil
}

func seed(f *fakeVault) {
	f.secrets["app/db"] = map[string]interface{}{"user": "u", "pass": "p"}
	f.secrets["app/api"] = map[string]interface{}{"token": "t"}
	f.secrets["app/nested/deep/leaf"] = map[string]interface{}{"k": "v"}
	f.secrets["app/nested/other"] = map[string]interface{}{"x": "y"}
	f.secrets["unrelated/skip"] = map[string]interface{}{"no": "copy"}
}

func TestSyncPrefixRecursesAndCopiesToAllTargets(t *testing.T) {
	for _, version := range []int{1, 2} {
		version := version
		t.Run(map[int]string{1: "v1", 2: "v2"}[version], func(t *testing.T) {
			src := newFakeVault(t, "kv", version)
			seed(src)
			a := newFakeVault(t, "kv", version)
			b := newFakeVault(t, "kv", version)

			var buf bytes.Buffer
			err := SyncPrefix(t.Context(), testLogger(&buf),
				src.client(t, "src"),
				[]*Client{a.client(t, "a"), b.client(t, "b")},
				config.PrefixConfig{Path: "app", KVVersion: version, SourceMount: "kv", TargetMount: "kv"})
			if err != nil {
				t.Fatalf("SyncPrefix: %v", err)
			}

			want := map[string]map[string]interface{}{
				"app/db":               {"user": "u", "pass": "p"},
				"app/api":              {"token": "t"},
				"app/nested/deep/leaf": {"k": "v"},
				"app/nested/other":     {"x": "y"},
			}
			for name, tgt := range map[string]*fakeVault{"a": a, "b": b} {
				if got := tgt.snapshot(); !reflect.DeepEqual(got, want) {
					t.Errorf("target %s = %v, want %v", name, got, want)
				}
			}
			if got := logField(t, &buf, "prefix sync complete", "keys_synced"); got != float64(4) {
				t.Errorf("keys_synced = %v, want 4", got)
			}
		})
	}
}

func TestSyncPrefixPartialTargetFailure(t *testing.T) {
	src := newFakeVault(t, "secret", 2)
	seed(src)
	good := newFakeVault(t, "secret", 2)
	bad := newFakeVault(t, "secret", 2)
	bad.failPuts["app/nested/deep/leaf"] = true

	var buf bytes.Buffer
	err := SyncPrefix(t.Context(), testLogger(&buf),
		src.client(t, "src"),
		[]*Client{good.client(t, "good"), bad.client(t, "bad")},
		config.PrefixConfig{Path: "app", KVVersion: 2, SourceMount: "secret", TargetMount: "secret"})
	if err == nil {
		t.Fatal("SyncPrefix: want error, got nil")
	}
	if !strings.Contains(err.Error(), `target "bad"`) || strings.Contains(err.Error(), `target "good"`) {
		t.Errorf("error should name only the failing target: %v", err)
	}
	if n := len(good.snapshot()); n != 4 {
		t.Errorf("good target has %d secrets, want 4", n)
	}
	if n := len(bad.snapshot()); n != 3 {
		t.Errorf("bad target has %d secrets, want 3", n)
	}
	// The secret that failed on one target must not count as synced.
	if got := logField(t, &buf, "prefix sync complete", "keys_synced"); got != float64(3) {
		t.Errorf("keys_synced = %v, want 3", got)
	}
}

func TestSyncPrefixSkipsUnreadableSecret(t *testing.T) {
	src := newFakeVault(t, "secret", 2)
	seed(src)
	tgt := newFakeVault(t, "secret", 2)

	// Serve a listing entry whose data read 404s, like a v2 secret whose
	// latest version is deleted.
	srv := src.srv.Config.Handler
	src.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/data/app/db") {
			writeJSON(w, 404, map[string]interface{}{"errors": []string{}})
			return
		}
		srv.ServeHTTP(w, r)
	})

	var buf bytes.Buffer
	err := SyncPrefix(t.Context(), testLogger(&buf),
		src.client(t, "src"), []*Client{tgt.client(t, "t")},
		config.PrefixConfig{Path: "app", KVVersion: 2, SourceMount: "secret", TargetMount: "secret"})
	if err != nil {
		t.Fatalf("SyncPrefix: %v", err)
	}
	if _, ok := tgt.snapshot()["app/db"]; ok {
		t.Error("unreadable secret should not be written to target")
	}
	if n := len(tgt.snapshot()); n != 3 {
		t.Errorf("target has %d secrets, want 3", n)
	}
}

func TestSyncAllJoinsPrefixErrors(t *testing.T) {
	src := newFakeVault(t, "secret", 2)
	seed(src)
	tgt := newFakeVault(t, "secret", 2)

	err := SyncAll(t.Context(), testLogger(&bytes.Buffer{}),
		src.client(t, "src"), []*Client{tgt.client(t, "t")},
		[]config.PrefixConfig{
			{Path: "app", KVVersion: 2, SourceMount: "secret", TargetMount: "secret"},
			{Path: "app", KVVersion: 3, SourceMount: "secret", TargetMount: "secret"},
		})
	if err == nil || !strings.Contains(err.Error(), "unsupported KV version 3") {
		t.Fatalf("SyncAll error = %v, want unsupported KV version", err)
	}
	if n := len(tgt.snapshot()); n != 4 {
		t.Errorf("valid prefix should still sync; target has %d secrets, want 4", n)
	}
}
