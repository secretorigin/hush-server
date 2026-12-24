package main

import (
	"encoding/json"
	"net/http"
	"strings"
)

func normalizedSearch(s string) string {
	return strings.ReplaceAll(strings.ToLower(s), "\u0451", "\u0435")
}

// Search only the transcript and metadata. Do not put search terms in URLs
// or return archived transcripts to the client during a search.
func serveSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(405)
		return
	}
	var input struct {
		Query string `json:"query"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input) != nil {
		w.WriteHeader(400)
		return
	}
	words := strings.Fields(normalizedSearch(input.Query))
	if len(words) == 0 || len(words) > 64 {
		w.WriteHeader(400)
		return
	}
	ids := []string{}
	for _, n := range list() {
		text := normalizedSearch(strings.Join([]string{n.Title, n.Brief, n.Summary, n.Text}, " "))
		match := true
		for _, word := range words {
			if !strings.Contains(text, word) {
				match = false
				break
			}
		}
		if match {
			ids = append(ids, n.ID)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ids)
}
