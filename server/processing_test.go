package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSingleAttemptAndManualRecovery(t *testing.T) {
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	id := "12345678-1234-1234-1234-000000000001"
	n := Note{ID: id, Text: "previous", Title: "old", State: "retry"}
	if err := os.WriteFile(id+".m4a", []byte("test audio"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := save(n); err != nil {
		t.Fatal(err)
	}
	recoverJobs()
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Hush-Worker") != "private" {
			t.Error("missing worker token")
		}
		if r.URL.Path == "/summary" {
			var payload map[string]string
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["text"] != "hello" || payload["language"] != "de" {
				t.Error("bad summary payload")
			}
			if calls.Load() == 3 {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `{"text":"Hallo","title":"  Ein  Test  "}`)
			return
		}
		if r.URL.Query().Get("language") != "en" || r.URL.Path != "/english" {
			t.Error("bad language routing")
		}
		io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			w.WriteHeader(503)
		case 2:
			io.WriteString(w, `{"text":"  "}`)
		default:
			io.WriteString(w, `{"text":"hello"}`)
		}
	}))
	defer mock.Close()
	t.Setenv("WORKER_TOKEN", "private")
	t.Setenv("ASR_URL_EN", mock.URL+"/english?language=ru")
	t.Setenv("SUMMARY_URL", mock.URL+"/summary")
	key, reader := strings.Repeat("x", 40), strings.Repeat("z", 40)
	handler := api(key, reader)
	retry := func(k, lang string, status int) {
		req := httptest.NewRequest("POST", "/v1/notes/"+id+"/reprocess", nil)
		req.Header.Set("Authorization", "Bearer "+k)
		req.Header.Set("X-Language", lang)
		req.Header.Set("X-Summary-Language", "de")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("expected %d got %d", status, w.Code)
		}
	}
	check := func(state, text string) {
		t.Helper()
		row, ok := read(id)
		if !ok || row.State != state || row.Text != text {
			t.Fatalf("bad result %+v", row)
		}
	}
	check("failed", "previous")
	retry(reader, "en", 401)
	retry(key, "invalid", 400)
	retry(key, "en", 202)
	retry(key, "en", 409)
	if _, ok := claim(id); !ok {
		t.Fatal("not claimed")
	}
	recoverJobs()
	check("failed", "previous")
	for i, state := range []string{"failed", "no_speech", "ready", "ready"} {
		retry(key, "en", 202)
		transcribe(n, mock.URL)
		recoverJobs()
		transcribe(n, mock.URL)
		if calls.Load() != int32(i+1) {
			t.Fatal("unexpected retry")
		}
		if i < 2 {
			check(state, "previous")
		} else {
			check(state, "hello")
			row, _ := read(id)
			if i == 2 && (row.SummaryState != "failed" || row.Title != "") || i == 3 && (row.SummaryState != "ready" || row.Summary != "Hallo" || row.Title != "Ein Test") {
				t.Fatalf("bad summary %+v", row)
			}
		}
	}
}
