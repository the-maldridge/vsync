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

	failDeletes map[string]bool
	puts        map[string]int // mount-relative path -> successful writes
	srv         *httptest.Server
}

func newFakeVault(t *testing.T, mount string, version int) *fakeVault {
	t.Helper()
	f := &fakeVault{
		version:  version,
		mount:    mount,
		secrets:  map[string]map[string]interface{}{},
		failPuts: map[string]bool{},

		failDeletes: map[string]bool{},
		puts:        map[string]int{},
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
			f.puts[logical]++
			writeJSON(w, 200, map[string]interface{}{"data": map[string]interface{}{"version": 1}})
			return
		}
		f.secrets[logical] = in
		f.puts[logical]++
		w.WriteHeader(204)
	case http.MethodDelete:
		if f.failDeletes[logical] {
			writeJSON(w, 500, map[string]interface{}{"errors": []string{"boom"}})
			return
		}
		delete(f.secrets, logical)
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

func seedExtras(f *fakeVault) {
	f.secrets["app/stale"] = map[string]interface{}{"old": "1"}
	f.secrets["app/nested/deep/gone"] = map[string]interface{}{"old": "2"}
	f.secrets["app/oldtree/a"] = map[string]interface{}{"old": "3"}
	f.secrets["elsewhere/keep"] = map[string]interface{}{"mine": "yes"} // outside the prefix
}

func pruneCfg(version int, prune bool) config.PrefixConfig {
	return config.PrefixConfig{Path: "app", KVVersion: version, SourceMount: "kv", TargetMount: "kv", Prune: prune}
}

func TestPruneRemovesSecretsAbsentFromSource(t *testing.T) {
	for _, version := range []int{1, 2} {
		version := version
		t.Run(map[int]string{1: "v1", 2: "v2"}[version], func(t *testing.T) {
			src := newFakeVault(t, "kv", version)
			seed(src)
			a := newFakeVault(t, "kv", version)
			b := newFakeVault(t, "kv", version)
			seedExtras(a)
			seedExtras(b)

			var buf bytes.Buffer
			err := SyncPrefix(t.Context(), testLogger(&buf), src.client(t, "src"),
				[]*Client{a.client(t, "a"), b.client(t, "b")}, pruneCfg(version, true))
			if err != nil {
				t.Fatalf("SyncPrefix: %v", err)
			}

			want := map[string]map[string]interface{}{
				"app/db":               {"user": "u", "pass": "p"},
				"app/api":              {"token": "t"},
				"app/nested/deep/leaf": {"k": "v"},
				"app/nested/other":     {"x": "y"},
				"elsewhere/keep":       {"mine": "yes"},
			}
			for name, tgt := range map[string]*fakeVault{"a": a, "b": b} {
				if got := tgt.snapshot(); !reflect.DeepEqual(got, want) {
					t.Errorf("target %s = %v, want %v", name, got, want)
				}
			}
			// Three stale secrets on each of two targets.
			if got := logField(t, &buf, "prefix sync complete", "keys_pruned"); got != float64(6) {
				t.Errorf("keys_pruned = %v, want 6", got)
			}
		})
	}
}

func TestPruneOffLeavesExtras(t *testing.T) {
	src := newFakeVault(t, "kv", 2)
	seed(src)
	tgt := newFakeVault(t, "kv", 2)
	seedExtras(tgt)

	if err := SyncPrefix(t.Context(), testLogger(&bytes.Buffer{}), src.client(t, "src"),
		[]*Client{tgt.client(t, "t")}, pruneCfg(2, false)); err != nil {
		t.Fatalf("SyncPrefix: %v", err)
	}
	for _, p := range []string{"app/stale", "app/nested/deep/gone", "app/oldtree/a"} {
		if _, ok := tgt.snapshot()[p]; !ok {
			t.Errorf("%s was deleted with prune off", p)
		}
	}
}

func TestPruneSkippedWhenSourceListingFails(t *testing.T) {
	src := newFakeVault(t, "kv", 2)
	seed(src)
	tgt := newFakeVault(t, "kv", 2)
	seedExtras(tgt)

	// Listing one subdirectory on the source fails, so the source view
	// is incomplete and nothing may be deleted on the target.
	inner := src.srv.Config.Handler
	src.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/metadata/app/nested") {
			writeJSON(w, 500, map[string]interface{}{"errors": []string{"boom"}})
			return
		}
		inner.ServeHTTP(w, r)
	})

	var buf bytes.Buffer
	err := SyncPrefix(t.Context(), testLogger(&buf), src.client(t, "src"),
		[]*Client{tgt.client(t, "t")}, pruneCfg(2, true))
	if err == nil {
		t.Fatal("want the listing error reported")
	}
	if n := len(tgt.snapshot()); n < 4 {
		t.Errorf("target lost secrets (%d left) despite incomplete source listing", n)
	}
	if _, ok := tgt.snapshot()["app/stale"]; !ok {
		t.Error("app/stale was pruned despite incomplete source listing")
	}
	if got := logField(t, &buf, "prefix sync complete", "keys_pruned"); got != float64(0) {
		t.Errorf("keys_pruned = %v, want 0", got)
	}
}

func TestPruneRefusesToEmptyTargetsWhenSourceIsEmpty(t *testing.T) {
	src := newFakeVault(t, "kv", 2) // nothing under app/
	tgt := newFakeVault(t, "kv", 2)
	seedExtras(tgt)

	if err := SyncPrefix(t.Context(), testLogger(&bytes.Buffer{}), src.client(t, "src"),
		[]*Client{tgt.client(t, "t")}, pruneCfg(2, true)); err != nil {
		t.Fatalf("SyncPrefix: %v", err)
	}
	if n := len(tgt.snapshot()); n != 4 {
		t.Errorf("target has %d secrets, want all 4 untouched", n)
	}
}

func TestPruneKeepsSecretsThatAreListedButUnreadable(t *testing.T) {
	src := newFakeVault(t, "kv", 2)
	seed(src)
	tgt := newFakeVault(t, "kv", 2)
	seedExtras(tgt)
	tgt.secrets["app/db"] = map[string]interface{}{"user": "old"}

	// app/db is listed on the source but its data read 404s (deleted
	// latest version). It still exists there, so prune must not remove it.
	inner := src.srv.Config.Handler
	src.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/data/app/db") {
			writeJSON(w, 404, map[string]interface{}{"errors": []string{}})
			return
		}
		inner.ServeHTTP(w, r)
	})

	if err := SyncPrefix(t.Context(), testLogger(&bytes.Buffer{}), src.client(t, "src"),
		[]*Client{tgt.client(t, "t")}, pruneCfg(2, true)); err != nil {
		t.Fatalf("SyncPrefix: %v", err)
	}
	if _, ok := tgt.snapshot()["app/db"]; !ok {
		t.Error("app/db pruned although it is still listed on the source")
	}
	if _, ok := tgt.snapshot()["app/stale"]; ok {
		t.Error("app/stale should have been pruned")
	}
}

func TestPruneDeleteFailureIsReportedAndOthersContinue(t *testing.T) {
	src := newFakeVault(t, "kv", 1)
	seed(src)
	tgt := newFakeVault(t, "kv", 1)
	seedExtras(tgt)
	tgt.failDeletes["app/stale"] = true

	err := SyncPrefix(t.Context(), testLogger(&bytes.Buffer{}), src.client(t, "src"),
		[]*Client{tgt.client(t, "t")}, pruneCfg(1, true))
	if err == nil || !strings.Contains(err.Error(), `delete "app/stale" on target "t"`) {
		t.Fatalf("error = %v, want delete failure for app/stale", err)
	}
	snap := tgt.snapshot()
	if _, ok := snap["app/stale"]; !ok {
		t.Error("app/stale should remain after failed delete")
	}
	if _, ok := snap["app/oldtree/a"]; ok {
		t.Error("app/oldtree/a should still have been pruned")
	}
}

func (f *fakeVault) putCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.puts {
		n += c
	}
	return n
}

func skipCfg(version int, always bool) config.PrefixConfig {
	return config.PrefixConfig{Path: "app", KVVersion: version, SourceMount: "kv", TargetMount: "kv", AlwaysWrite: always}
}

func TestUnchangedSecretsAreNotRewritten(t *testing.T) {
	for _, version := range []int{1, 2} {
		version := version
		t.Run(map[int]string{1: "v1", 2: "v2"}[version], func(t *testing.T) {
			src := newFakeVault(t, "kv", version)
			seed(src)
			a := newFakeVault(t, "kv", version)
			b := newFakeVault(t, "kv", version)
			source, targets := src.client(t, "src"), []*Client{a.client(t, "a"), b.client(t, "b")}

			var buf bytes.Buffer
			if err := SyncPrefix(t.Context(), testLogger(&buf), source, targets, skipCfg(version, false)); err != nil {
				t.Fatalf("first sync: %v", err)
			}
			if a.putCount() != 4 || b.putCount() != 4 {
				t.Fatalf("first sync wrote %d/%d, want 4/4", a.putCount(), b.putCount())
			}

			// Nothing changed: the second pass must not write.
			buf.Reset()
			if err := SyncPrefix(t.Context(), testLogger(&buf), source, targets, skipCfg(version, false)); err != nil {
				t.Fatalf("second sync: %v", err)
			}
			if a.putCount() != 4 || b.putCount() != 4 {
				t.Errorf("second sync wrote again: %d/%d puts, want 4/4", a.putCount(), b.putCount())
			}
			if got := logField(t, &buf, "prefix sync complete", "writes"); got != float64(0) {
				t.Errorf("writes = %v, want 0", got)
			}
			if got := logField(t, &buf, "prefix sync complete", "skipped_unchanged"); got != float64(8) {
				t.Errorf("skipped_unchanged = %v, want 8", got)
			}
			if got := logField(t, &buf, "prefix sync complete", "keys_synced"); got != float64(4) {
				t.Errorf("keys_synced = %v, want 4 (unchanged still counts as synced)", got)
			}

			// One source change, one drifted target, one removed key.
			src.secrets["app/api"] = map[string]interface{}{"token": "rotated"}
			a.secrets["app/db"] = map[string]interface{}{"user": "u", "pass": "p", "extra": "x"}
			if err := SyncPrefix(t.Context(), testLogger(&buf), source, targets, skipCfg(version, false)); err != nil {
				t.Fatalf("third sync: %v", err)
			}
			// api rewritten on both targets, db rewritten on a only.
			if a.puts["app/api"] != 2 || b.puts["app/api"] != 2 {
				t.Errorf("app/api puts a=%d b=%d, want 2/2", a.puts["app/api"], b.puts["app/api"])
			}
			if a.puts["app/db"] != 2 || b.puts["app/db"] != 1 {
				t.Errorf("app/db puts a=%d b=%d, want 2/1", a.puts["app/db"], b.puts["app/db"])
			}
			if got := a.snapshot()["app/db"]; !reflect.DeepEqual(got, map[string]interface{}{"user": "u", "pass": "p"}) {
				t.Errorf("drifted secret not restored: %v", got)
			}
		})
	}
}

func TestAlwaysWriteRewritesEverything(t *testing.T) {
	src := newFakeVault(t, "kv", 2)
	seed(src)
	tgt := newFakeVault(t, "kv", 2)
	source, targets := src.client(t, "src"), []*Client{tgt.client(t, "t")}

	for i := 0; i < 2; i++ {
		if err := SyncPrefix(t.Context(), testLogger(&bytes.Buffer{}), source, targets, skipCfg(2, true)); err != nil {
			t.Fatal(err)
		}
	}
	if got := tgt.putCount(); got != 8 {
		t.Errorf("puts = %d, want 8 (4 secrets x 2 passes)", got)
	}
}

func TestUnreadableTargetFallsBackToWriting(t *testing.T) {
	src := newFakeVault(t, "kv", 2)
	seed(src)
	tgt := newFakeVault(t, "kv", 2)

	// The target token can write but not read.
	inner := tgt.srv.Config.Handler
	tgt.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Query().Get("list") != "true" {
			writeJSON(w, 403, map[string]interface{}{"errors": []string{"permission denied"}})
			return
		}
		inner.ServeHTTP(w, r)
	})

	var buf bytes.Buffer
	source, targets := src.client(t, "src"), []*Client{tgt.client(t, "t")}
	for i := 0; i < 2; i++ {
		if err := SyncPrefix(t.Context(), testLogger(&buf), source, targets, skipCfg(2, false)); err != nil {
			t.Fatalf("pass %d: %v", i, err)
		}
	}
	if got := tgt.putCount(); got != 8 {
		t.Errorf("puts = %d, want 8: unreadable target must be written every pass", got)
	}
	if n := strings.Count(buf.String(), "cannot read target to compare"); n != 2 {
		t.Errorf("warned %d times over 2 passes, want once per pass (2)", n)
	}
}
