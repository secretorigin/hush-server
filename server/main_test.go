package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestRoundtrip(t *testing.T) {
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if e := os.Chdir(t.TempDir()); e != nil {
		t.Fatal(e)
	}
	key := strings.Repeat("a", 40)
	reader := strings.Repeat("b", 40)
	api := api(key, reader)
	id := "12345678-1234-1234-1234-000000000001"
	path := "/v1/notes/" + id
	audio := "example audio file"
	check := func(method, url, k, body string, want int) string {
		req := httptest.NewRequest(method, url, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+k)
		req.Header.Set("X-Created", "12345678")
		h := sha256.Sum256([]byte(body))
		req.Header.Set("X-SHA256", hex.EncodeToString(h[:]))
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s got %d want %d", method, url, w.Code, want)
		}
		return w.Body.String()
	}
	check("GET", path, "", "", 401)
	check("PUT", path, reader, audio, 401)
	check("GET", "/v1/notes/..", key, "", 404)
	check("PUT", path, key, audio, 201)
	check("PUT", path, key, audio, 204)
	check("PUT", path, key, audio+"other", 409)
	if check("GET", path, reader, "", 200) != audio {
		t.Fatal("audio mismatch")
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, _, err := r.FormFile("audio_file")
		if err != nil {
			t.Error(err)
			return
		}
		defer f.Close()
		b, _ := io.ReadAll(f)
		if string(b) != audio {
			t.Error("bad upload")
		}
		io.WriteString(w, `{"text":"Встреча с командой"}`)
	}))
	defer mock.Close()
	n, _ := read(id)
	if !transcribe(n, mock.URL) {
		t.Fatal("ASR")
	}
	if !strings.Contains(check("GET", "/v1/notes?q=встреча", reader, "", 200), "командой") {
		t.Fatal("missing result")
	}
	if strings.TrimSpace(check("GET", "/v1/notes?q=missing", key, "", 200)) != "[]" {
		t.Fatal("unexpected result")
	}
}

func TestOnlySummary(t *testing.T) {
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	n := Note{ID: "12345678-1234-1234-1234-000000000003", State: "ready", Text: "Исходный текст", Language: "ru"}
	if err := save(n); err != nil {
		t.Fatal(err)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/json" {
			t.Error("expected only text")
		}
		io.WriteString(w, `{"text":"Длинный итог","title":"Тема обсуждения","brief":"Короткий итог"}`)
	}))
	defer mock.Close()
	t.Setenv("SUMMARY_URL", mock.URL)
	key := strings.Repeat("x", 40)
	handler := api(key, "")
	for _, code := range []int{202, 409} {
		r := httptest.NewRequest("POST", "/v1/notes/"+n.ID+"/reprocess?only=summary", nil)
		r.Header.Set("Authorization", "Bearer "+key)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatal(w.Code)
		}
	}
	if !summaryJob(n.ID) || summaryJob(n.ID) {
		t.Fatal("summary must run once")
	}
	saved, _ := read(n.ID)
	if saved.Text != n.Text || saved.Brief != "Короткий итог" || saved.Summary != "Длинный итог" || saved.Title != "Тема обсуждения" {
		t.Fatal(saved)
	}
}

func TestRecordingLanguageHints(t *testing.T) {
	if speechLanguage("auto") != "auto" || language("auto") != "" {
		t.Fatal("automatic detection is for speech only")
	}
	for _, code := range []string{"es", "fr", "ja", "uk", "yue", "de", "ru", "en"} {
		if speechLanguage(code) != code || language(code) != code {
			t.Fatal(code)
		}
	}
	if speechLanguage("unknown") != "" || speechLanguage("") != "ru" {
		t.Fatal("unexpected fallback")
	}
}
