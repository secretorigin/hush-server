package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestAsk(t *testing.T) {
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if e := os.Chdir(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	owner, reader, writer := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	t.Setenv("WRITE_TOKEN", writer)
	t.Setenv("WORKER_TOKEN", "test")
	h := api(owner, reader)
	n := Note{ID: "12345678-1234-1234-1234-000000000001", Text: strings.Repeat("record ", 500) + "Team planning session.", Summary: "secret summary"}
	if err := save(n); err != nil {
		t.Fatal(err)
	}
	var indexed atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Hush-Worker") != "test" {
			t.Error("token")
		}
		var req struct {
			Input    []string
			Question string
			Passages []string
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("decode")
			return
		}
		if r.URL.Path == "/embed" {
			var v [][]float32
			for _, s := range req.Input {
				if strings.Contains(n.Text, s) {
					indexed.Add(1)
				}
				v = append(v, []float32{1, 1})
			}
			json.NewEncoder(w).Encode(obj{"embeddings": v})
			return
		}
		if r.URL.Path != "/answer" || len(req.Passages) == 0 || !strings.Contains(req.Passages[0], "Team") || len([]rune(strings.Join(req.Passages, ""))) > 2700 {
			t.Error("passages")
		}
		if req.Question == "Where is the team?" {
			json.NewEncoder(w).Encode(obj{"answer": "unsupported", "sources": []int{42}})
			return
		}
		if req.Question == "When does the team meet?" {
			rr := httptest.NewRequest("DELETE", "/v1/notes/"+n.ID, nil)
			rr.Header.Set("Authorization", "Bearer "+owner)
			h.ServeHTTP(httptest.NewRecorder(), rr)
		}
		json.NewEncoder(w).Encode(obj{"answer": "result", "sources": []int{1, 1}})
	}))
	defer mock.Close()
	t.Setenv("RAG_URL", mock.URL)
	request := func(k, path, body string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+k)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("status %d", w.Code)
		}
		return w.Body.String()
	}
	payload := `{"question":"What is the team planning?"}`
	request(writer, "/v1/ask", payload, 401)
	request(reader, "/v1/ask", "{}", 400)
	var a answer
	if json.Unmarshal([]byte(request(reader, "/v1/ask", payload, 200)), &a) != nil || len(a.Sources) != 1 || a.Sources[0].ID != n.ID || !strings.Contains(n.Text, a.Sources[0].Quote) {
		t.Fatal("source")
	}
	count := indexed.Load()
	if count == 0 || !strings.Contains(request(reader, "/mcp", `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ask_notes","arguments":`+payload+`}}`, 200), "result") || indexed.Load() != count {
		t.Fatal("cache")
	}
	if strings.Contains(request(owner, "/v1/ask", `{"question":"Where is the team?"}`, 200), "unsupported") {
		t.Fatal("invalid source")
	}
	if strings.Contains(request(owner, "/v1/ask", `{"question":"When does the team meet?"}`, 200), "result") {
		t.Fatal("deleted")
	}
	request(reader, "/v1/ask", payload, 200)
	if len(vectors) > 0 {
		t.Fatal("invalidation")
	}
	if err := save(n); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAG_URL", "")
	request(reader, "/v1/ask", payload, 503)
}
