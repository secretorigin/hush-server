package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type source struct {
	ID    string `json:"id"`
	Quote string `json:"quote"`
}
type answer struct {
	Answer  string   `json:"answer"`
	Sources []source `json:"sources"`
}

func validQuestion(q string) bool {
	return strings.TrimSpace(q) != "" && utf8.RuneCountInString(q) <= 1000
}
func serveAsk(w http.ResponseWriter, r *http.Request) {
	if r.Method != "POST" {
		w.WriteHeader(405)
		return
	}
	var input struct{ Question string }
	data, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
	if e != nil || json.Unmarshal(data, &input) != nil || !validQuestion(input.Question) {
		w.WriteHeader(400)
		return
	}
	result, ok := ask(r.Context(), input.Question)
	if !ok {
		w.WriteHeader(503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(result)
}
func ragCall(ctx context.Context, route string, payload, target any) bool {
	base := strings.TrimRight(os.Getenv("RAG_URL"), "/")
	if base == "" {
		return false
	}
	b, _ := json.Marshal(payload)
	req, e := http.NewRequestWithContext(ctx, "POST", base+route, bytes.NewReader(b))
	if e != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Hush-Worker", os.Getenv("WORKER_TOKEN"))
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == 200 && json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(target) == nil
}
func embed(ctx context.Context, text []string) ([][]float32, bool) {
	var out struct{ Embeddings [][]float32 }
	if !ragCall(ctx, "/embed", obj{"input": text}, &out) || len(out.Embeddings) != len(text) {
		return nil, false
	}
	for _, v := range out.Embeddings {
		if len(v) == 0 || len(v) > 8192 {
			return nil, false
		}
		var sum float64
		for _, x := range v {
			sum += float64(x) * float64(x)
		}
		if sum == 0 {
			return nil, false
		}
		for i, x := range v {
			v[i] = float32(float64(x) / math.Sqrt(sum))
		}
	}
	return out.Embeddings, true
}

// Split on token boundaries when possible, preserving exact snippets and a short overlap.
func chunks(text string) []string {
	var parts []string
	r := []rune(strings.TrimSpace(text))
	for len(r) > 0 {
		end := min(len(r), 640)
		if end < len(r) {
			for i := end; i >= 480; i-- {
				if unicode.IsSpace(r[i]) {
					end = i
					break
				}
			}
		}
		if q := strings.TrimSpace(string(r[:end])); q != "" {
			parts = append(parts, q)
		}
		if end == len(r) {
			break
		}
		r = r[end-80:]
	}
	return parts
}
func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) })
}
func lexical(question []string, text string) float64 {
	present := map[string]bool{}
	for _, w := range words(strings.ToLower(text)) {
		present[w] = true
	}
	var score float64
	for i, w := range question {
		if utf8.RuneCountInString(w) < 2 || !present[strings.ToLower(w)] {
			continue
		}
		r, _ := utf8.DecodeRuneInString(w)
		if i > 0 && unicode.IsUpper(r) {
			score += 0.7
		}
		score += 0.16
	}
	return math.Min(1.4, score)
}

type hit struct {
	source
	score float64
	hash  [32]byte
}

// Serialize model work on the small host. Only vectors and content hashes survive each request.
var ragSlot = make(chan struct{}, 1)
var vectors = map[[32]byte][][]float32{}

func ask(ctx context.Context, q string) (answer, bool) {
	none := answer{Answer: "There is not enough information in the recordings.", Sources: []source{}}
	select {
	case ragSlot <- struct{}{}:
		defer func() { <-ragSlot }()
	default:
		return none, false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	notes := list()
	active := map[[32]byte]bool{}
	for _, n := range notes {
		if strings.TrimSpace(n.Text) != "" {
			active[sha256.Sum256([]byte(n.Text))] = true
		}
	}
	cached := 0
	for h, v := range vectors {
		if !active[h] {
			delete(vectors, h)
		} else if len(v) > 0 {
			cached += len(v) * len(v[0])
		}
	}
	if len(active) == 0 {
		return none, true
	}
	query, ok := embed(ctx, []string{q})
	if !ok {
		return none, false
	}
	tokens := words(q)
	var best []hit
	for _, n := range notes {
		parts := chunks(n.Text)
		if len(parts) == 0 {
			continue
		}
		hash := sha256.Sum256([]byte(n.Text))
		vec := vectors[hash]
		if len(vec) != len(parts) || len(vec[0]) != len(query[0]) {
			vec = nil
			for i := 0; i < len(parts); i += 8 {
				batch, ok := embed(ctx, parts[i:min(i+8, len(parts))])
				if !ok {
					return none, false
				}
				vec = append(vec, batch...)
			}
			if count := len(vec) * len(vec[0]); len(vectors) < 1024 && cached+count <= 4<<20 {
				cached += count
				vectors[hash] = vec
			}
		}
		for i, p := range parts {
			if len(vec[i]) != len(query[0]) {
				delete(vectors, hash)
				return none, false
			}
			score := lexical(tokens, p)
			for j, x := range vec[i] {
				score += float64(x * query[0][j])
			}
			if score < 0.20 {
				continue
			}
			best = append(best, hit{source{n.ID, p}, score, hash})
			sort.SliceStable(best, func(i, j int) bool { return best[i].score > best[j].score })
			if len(best) > 4 {
				best = best[:4]
			}
		}
	}
	if len(best) == 0 {
		return none, true
	}
	passages := []string{}
	for _, h := range best {
		passages = append(passages, h.Quote)
	}
	var result struct {
		Answer  string
		Sources []int
	}
	if !ragCall(ctx, "/answer", obj{"question": q, "passages": passages}, &result) {
		return none, false
	}
	if strings.TrimSpace(result.Answer) == "" || len(result.Sources) == 0 {
		return none, true
	}
	out := answer{Answer: result.Answer}
	used := map[int]bool{}
	mu.Lock()
	defer mu.Unlock()
	// Discard the whole result if any context changed while the model ran.
	for _, h := range best {
		current, ok := read(h.ID)
		if !ok || sha256.Sum256([]byte(current.Text)) != h.hash {
			delete(vectors, h.hash)
			return none, true
		}
	}
	for _, idx := range result.Sources {
		if idx < 1 || idx > len(best) {
			return none, true
		}
		if !used[idx] {
			out.Sources = append(out.Sources, best[idx-1].source)
			used[idx] = true
		}
	}
	return out, true
}
