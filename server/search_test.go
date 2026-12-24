package main

import (
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSearchNotes(t *testing.T) {
	wd, _ := os.Getwd()
	defer os.Chdir(wd)
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	id := "12345678-1234-1234-1234-000000000001"
	if err := save(Note{ID: id, Title: "Тест", Text: "Купили ёлку", Summary: "Подарок", Brief: "Декабрь", State: "ready"}); err != nil {
		t.Fatal(err)
	}
	writer, reader := strings.Repeat("w", 40), strings.Repeat("r", 40)
	t.Setenv("WRITE_TOKEN", writer)
	handler := api(strings.Repeat("a", 40), reader)
	for _, tc := range []struct {
		token, q string
		code     int
		want     string
	}{
		{reader, "  елку  ТЕСТ декабрь подарок ", 200, `["` + id + `"]`},
		{reader, "елку май", 200, "[]"},
		{reader, " ", 400, ""},
		{writer, "Тест", 401, ""},
		{"", "Тест", 401, ""},
	} {
		r := httptest.NewRequest("POST", "/v1/search", strings.NewReader(`{"query":"`+tc.q+`"}`))
		r.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.code || strings.TrimSpace(w.Body.String()) != tc.want {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
}
