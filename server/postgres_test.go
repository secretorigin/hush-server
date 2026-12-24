package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestFreshArchive(t *testing.T) {
	dsn := os.Getenv("HUSH_TEST_EMPTY_DATABASE")
	if dsn == "" {
		t.Skip("requires disposable postgres")
	}
	t.Setenv("DATABASE_URL", dsn)
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	n := Note{ID: "12345678-abcd-1234-1234-123456789012", Text: "transcript", Summary: "Topics", Brief: "Brief", Title: "Test", Created: 1, State: "ready"}
	if err := save(n); err != nil {
		t.Fatal(err)
	}
	if err := openArchive(); err != nil {
		t.Fatal(err)
	}
	defer func() { db.Close(); db = nil }()
	if len(list()) != 1 || list()[0] != n {
		t.Fatal("migration")
	}
	key := strings.Repeat("x", 40)
	handler := api(key, "")
	get := func(path string) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		req.Header.Set("Authorization", "Bearer "+key)
		handler.ServeHTTP(w, req)
		if w.Code != 200 {
			t.Fatal(w.Code)
		}
		return w.Body.String()
	}
	catalog := get("/v1/notes?since=2")
	if !strings.Contains(catalog, n.Brief) || strings.Contains(catalog, n.Text) || strings.Contains(catalog, n.Summary) {
		t.Fatal(catalog)
	}
	if !strings.Contains(get("/v1/notes/"+n.ID+"?details=1"), n.Text) {
		t.Fatal("details")
	}
	if err := save(Note{ID: n.ID, State: "deleted"}); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db = nil
	if err := openArchive(); err != nil {
		t.Fatal(err)
	}
	if len(list()) != 0 {
		t.Fatal("deleted note resurrected")
	}
}
