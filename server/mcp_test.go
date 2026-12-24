package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestScopesAndMCP(t *testing.T) {
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if e := os.Chdir(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	owner, reader, writer := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	if validTokens(owner, owner, writer) || validTokens(owner, reader, reader) || validTokens(owner, "x", "") || validTokens("", reader, writer) {
		t.Fatal("invalid tokens allowed")
	}
	t.Setenv("WRITE_TOKEN", writer)
	t.Setenv("MCP_ORIGIN", "https://example.com")
	h := api(owner, reader)
	id := "12345678-1234-1234-1234-000000000001"
	path := "/v1/notes/" + id
	audio := "test audio data"
	hash := sha256.Sum256([]byte(audio))
	digest := hex.EncodeToString(hash[:])
	check := func(k, method, url, body, origin string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+k)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-SHA256", digest)
		r.Header.Set("X-Created", "12345")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: wanted %d got %d", method, url, status, w.Code)
		}
		if (status == 201 || status == 204) && w.Header().Get("X-Echo-SHA256") != digest {
			t.Fatal("missing digest")
		}
		return w.Body.String()
	}
	for _, k := range []string{"", reader, writer} {
		check(k, "GET", "/v1/watch-config", "", "", 401)
	}
	if !strings.Contains(check(owner, "GET", "/v1/watch-config", "", "", 200), writer) {
		t.Fatal("missing key")
	}
	check(writer, "PUT", path, audio, "", 201)
	check(writer, "PUT", path, audio, "", 204)
	check(writer, "GET", path, "", "", 401)
	check(writer, "GET", "/v1/notes", "", "", 401)
	check(writer, "POST", path+"/reprocess", "", "", 401)
	for _, k := range []string{"", owner, writer} {
		check(k, "POST", "/mcp", "{}", "", 401)
	}
	check(reader, "GET", "/mcp", "", "", 405)
	check(reader, "POST", "/mcp", "{}", "https://attacker.invalid", 403)
	check(reader, "POST", "/mcp", `{"jsonrpc":"2.0","method":"notifications/initialized"}`, "", 202)
	row, _ := read(id)
	row.Text = "слово"
	row.Title = "Agenda"
	row.Summary = "summary"
	row.State = "ready"
	if err := save(row); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(check(reader, "GET", "/v1/notes?q=agenda", "", "", 200), "Agenda") {
		t.Fatal("missing title")
	}
	for _, test := range []struct{ method, params, expected string }{
		{"initialize", `{"protocolVersion":"2025-06-18"}`, "2025-06-18"},
		{"tools/call", `{"name":"search_notes","arguments":{"query":"agenda"}}`, "Agenda"},
		{"tools/list", "{}", "search_notes"},
		{"tools/call", `{"name":"search_notes","arguments":{"query":"СЛОВО"}}`, id},
		{"tools/call", `{"name":"get_note","arguments":{"id":"` + id + `"}}`, "summary"},
		{"tools/call", `{"name":"get_note","arguments":{"id":"../foo"}}`, "-32602"},
		{"tools/call", `{"name":"delete_note"}`, "-32602"},
	} {
		body := check(reader, "POST", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"`+test.method+`","params":`+test.params+`}`, "https://example.com", 200)
		if !json.Valid([]byte(body)) || !strings.Contains(body, test.expected) || strings.Contains(body, digest) {
			t.Errorf("unexpected response %s", body)
		}
	}
	t.Setenv("WRITE_TOKEN", "")
	h = api(owner, "")
	check(owner, "GET", "/v1/watch-config", "", "", 503)
	check("", "POST", "/mcp", "{}", "", 401)
	check("", "PUT", path, audio, "", 401)
}

func TestDeleteDiscardsStaleResults(t *testing.T) {
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if e := os.Chdir(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	owner, reader, writer := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	t.Setenv("WRITE_TOKEN", writer)
	h := api(owner, reader)
	id := "12345678-1234-1234-1234-000000000001"
	path := "/v1/notes/" + id
	audio := "test audio data"
	hash := sha256.Sum256([]byte(audio))
	digest := hex.EncodeToString(hash[:])
	check := func(k, method, url, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, url, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+k)
		sum := sha256.Sum256([]byte(body))
		r.Header.Set("X-SHA256", hex.EncodeToString(sum[:]))
		r.Header.Set("X-Created", "12345")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s %s: wanted %d got %d", method, url, status, w.Code)
		}
		return w.Header().Get("X-Echo-SHA256")
	}
	check(owner, "DELETE", path, "", 404)
	check(writer, "PUT", path, audio, 201)
	for _, k := range []string{reader, writer, ""} {
		check(k, "DELETE", path, "", 401)
	}
	n, ok := claim(id)
	if !ok {
		t.Fatal("missing job")
	}
	n.Text = "private text"
	n.Title = "private title"
	n.Summary = "private summary"
	if !commit(n) {
		t.Fatal("save")
	}
	check(owner, "DELETE", path, "", 204)
	check(owner, "DELETE", path, "", 204)
	if commit(n) {
		t.Fatal("resurrection")
	}
	recoverJobs()
	if _, err := os.Stat(id + ".m4a"); !os.IsNotExist(err) {
		t.Fatal("audio remains")
	}
	if row, ok := readRaw(id); !ok || row.State != "deleted" || row.Text != "" || row.Title != "" || row.Summary != "" || len(list()) != 0 {
		t.Fatal("bad tombstone")
	}
	check(reader, "GET", path, "", 410)
	check(owner, "POST", path+"/reprocess", "", 410)
	if check(writer, "PUT", path, audio, 410) != digest || check(writer, "PUT", path, audio+"changed", 410) != "" {
		t.Fatal("bad deletion acknowledgement")
	}
}
