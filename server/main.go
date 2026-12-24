package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Note struct {
	Brief           string `json:"brief"`
	Title           string `json:"title"`
	Language        string `json:"language"`
	SummaryLanguage string `json:"summaryLanguage"`
	Summary         string `json:"summary"`
	SummaryState    string `json:"summaryState"`
	ID              string `json:"id"`
	Created         int64  `json:"created"`
	Text            string `json:"text"`
	State           string `json:"state"`
	Hash            string `json:"hash"`
}

var mu sync.Mutex
var idPattern = regexp.MustCompile("^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")

func save(n Note) error {
	b, _ := json.Marshal(n)
	if db != nil {
		_, err := db.Exec("INSERT INTO hush_notes VALUES($1,$2) ON CONFLICT(id) DO UPDATE SET note=excluded.note", n.ID, string(b))
		return err
	}
	p := n.ID + ".json"
	if err := os.WriteFile(p+".tmp", b, 0600); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}
func read(id string) (n Note, ok bool) {
	n, ok = readRaw(id)
	return n, ok && n.State != "deleted"
}
func readRaw(id string) (n Note, ok bool) {
	if db != nil {
		return databaseNote(id)
	}
	b, e := os.ReadFile(id + ".json")
	return n, e == nil && json.Unmarshal(b, &n) == nil && n.ID == id
}
func list() []Note {
	if db != nil {
		return databaseList("note->>'state'<>'deleted'")
	}
	a := []Note{}
	files, _ := os.ReadDir(".")
	for _, f := range files {
		if strings.HasSuffix(f.Name(), ".json") {
			if id := strings.TrimSuffix(f.Name(), ".json"); !idPattern.MatchString(id) {
				continue
			}
			if n, ok := read(strings.TrimSuffix(f.Name(), ".json")); ok {
				a = append(a, n)
			}
		}
	}
	sort.Slice(a, func(i, j int) bool { return a[i].Created > a[j].Created })
	return a
}
func validTokens(owner, reader, writer string) bool {
	if owner == "" {
		return false
	}
	seen := map[string]bool{}
	for _, token := range []string{owner, reader, writer} {
		if token == "" {
			continue
		}
		if len(token) < 32 || seen[token] || strings.ContainsAny(token, " \t\n\r") {
			return false
		}
		seen[token] = true
	}
	return true
}
func api(key, reader string) http.Handler {
	writer := os.Getenv("WRITE_TOKEN")
	valid := validTokens(key, reader, writer)
	origin := os.Getenv("MCP_ORIGIN")

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		auth := func(k string) bool {
			return len(k) >= 32 && subtle.ConstantTimeCompare([]byte("Bearer "+k), []byte(r.Header.Get("Authorization"))) == 1
		}
		if !valid || len(r.Header.Values("Authorization")) != 1 {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/search" {
			if !auth(key) && !auth(reader) {
				w.WriteHeader(401)
				return
			}
			serveSearch(w, r)
			return
		}
		if r.URL.Path == "/v1/ask" {
			if !auth(key) && !auth(reader) {
				w.WriteHeader(401)
				return
			}
			serveAsk(w, r)
			return
		}
		if r.URL.Path == "/mcp" {
			if !auth(reader) {
				w.WriteHeader(401)
				return
			}
			serveMCP(w, r, origin)
			return
		}
		if r.URL.Path == "/v1/watch-config" {
			if !auth(key) {
				w.WriteHeader(401)
				return
			}
			if r.Method != "GET" {
				w.WriteHeader(405)
				return
			}
			if writer == "" {
				w.WriteHeader(503)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]string{"writeToken": writer})
			return
		}
		noteID, isNote := strings.CutPrefix(r.URL.Path, "/v1/notes/")
		exactNote := isNote && idPattern.MatchString(noteID)
		canRead := r.Method == "GET" && (r.URL.Path == "/v1/notes" || exactNote) && auth(reader)
		canWrite := r.Method == "PUT" && exactNote && auth(writer)
		if !auth(key) && !canRead && !canWrite {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/notes" && r.Method == "GET" {
			since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
			a := list()
			q := strings.ToLower(r.URL.Query().Get("q"))
			out := []Note{}
			for _, n := range a {
				if strings.Contains(strings.ToLower(n.Title+" "+n.Brief+" "+n.Summary+" "+n.Text), q) {
					if r.URL.Query().Get("catalog") == "1" || n.Created < since {
						n.Text = ""
						n.Summary = ""
					}
					out = append(out, n)
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(out)
			return
		}
		id, ok := strings.CutPrefix(r.URL.Path, "/v1/notes/")
		id, manual := strings.CutSuffix(id, "/reprocess")
		if !ok || !idPattern.MatchString(id) {
			w.WriteHeader(404)
			return
		}
		lang, summary := speechLanguage(r.Header.Get("X-Language")), language(r.Header.Get("X-Summary-Language"))
		if lang == "" || summary == "" {
			w.WriteHeader(400)
			return
		}
		if !manual && r.Method == "DELETE" {
			mu.Lock()
			defer mu.Unlock()
			n, found := readRaw(id)
			if !found {
				w.WriteHeader(404)
				return
			}
			// Replace metadata first so interrupted deletes remain private and cannot be re-uploaded.
			if n.State != "deleted" && save(Note{ID: id, Hash: n.Hash, State: "deleted"}) != nil {
				w.WriteHeader(500)
				return
			}
			if !removeAudio(id) {
				w.WriteHeader(500)
				return
			}
			w.WriteHeader(204)
			return
		}
		if manual {
			if r.Method != "POST" {
				w.WriteHeader(405)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			n, exists := readRaw(id)
			if exists && n.State == "deleted" {
				w.WriteHeader(410)
				return
			}
			if !exists {
				w.WriteHeader(404)
				return
			}
			if n.State == "queued" || n.State == "processing" || n.SummaryState == "processing" || n.SummaryState == "queued" {
				w.WriteHeader(409)
				return
			}
			if r.URL.Query().Get("only") == "summary" {
				if n.State != "ready" || n.Text == "" || os.Getenv("SUMMARY_URL") == "" {
					w.WriteHeader(422)
					return
				}
				n.SummaryLanguage, n.SummaryState = summary, "queued"
			} else {
				n.Language, n.SummaryLanguage, n.State = lang, summary, "queued"
			}
			if save(n) != nil {
				w.WriteHeader(500)
				return
			}
			w.WriteHeader(202)
			return
		}
		p := id + ".m4a"
		if r.Method == "GET" {
			n, ok := readRaw(id)
			if ok && n.State == "deleted" {
				w.WriteHeader(410)
				return
			}
			if !ok {
				w.WriteHeader(404)
				return
			}
			if r.URL.Query().Get("details") == "1" {
				w.Header().Set("Content-Type", "application/json")
				json.NewEncoder(w).Encode(n)
				return
			}
			w.Header().Set("Content-Type", "audio/mp4")
			http.ServeFile(w, r, p)
			return
		}
		if r.Method != "PUT" {
			w.WriteHeader(405)
			return
		}
		date, e := strconv.ParseInt(r.Header.Get("X-Created"), 10, 64)
		if e != nil || date < 0 || date > 4102444800 {
			w.WriteHeader(400)
			return
		}
		f, e := os.CreateTemp(".", "incoming-")
		if e != nil {
			w.WriteHeader(500)
			return
		}
		defer os.Remove(f.Name())
		h := sha256.New()
		size, e := io.Copy(io.MultiWriter(f, h), http.MaxBytesReader(w, r.Body, 512<<20))
		syncErr := f.Sync()
		f.Close()
		if e != nil || size < 12 {
			w.WriteHeader(400)
			return
		}
		if syncErr != nil {
			w.WriteHeader(500)
			return
		}
		hash := fmtHash(h.Sum(nil))
		if hash != r.Header.Get("X-SHA256") {
			w.WriteHeader(422)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if old, ok := readRaw(id); ok {
			if old.State == "deleted" {
				if old.Hash == hash {
					w.Header().Set("X-Hush-SHA256", hash)
				}
				w.WriteHeader(410)
				return
			}
			if old.Hash != hash {
				w.WriteHeader(409)
				return
			}
			w.Header().Set("X-Hush-SHA256", hash)
			w.WriteHeader(204)
			return
		}
		if os.Rename(f.Name(), p) != nil || save(Note{ID: id, Created: date, State: "queued", Hash: hash, Language: lang, SummaryLanguage: summary, SummaryState: "disabled"}) != nil {
			w.WriteHeader(500)
			return
		}
		w.Header().Set("X-Hush-SHA256", hash)
		w.WriteHeader(201)
	})
}
func fmtHash(b []byte) string { return hex.EncodeToString(b) }
func speechLanguage(s string) string {
	if s == "auto" {
		return s
	}
	return language(s)
}
func language(s string) string {
	switch s {
	case "":
		return "ru"
	case "aa",
		"ab",
		"ae",
		"af",
		"ak",
		"am",
		"an",
		"ar",
		"as",
		"ast",
		"av",
		"ay",
		"az",
		"ba",
		"be",
		"bg",
		"bh",
		"bho",
		"bi",
		"bm",
		"bn",
		"bo",
		"br",
		"brx",
		"bs",
		"ca",
		"ce",
		"ceb",
		"ch",
		"co",
		"cr",
		"cs",
		"cu",
		"cv",
		"cy",
		"da",
		"de",
		"doi",
		"dv",
		"dz",
		"ee",
		"el",
		"en",
		"eo",
		"es",
		"et",
		"eu",
		"fa",
		"ff",
		"fi",
		"fil",
		"fj",
		"fo",
		"fr",
		"fy",
		"ga",
		"gd",
		"gl",
		"gn",
		"gu",
		"gv",
		"ha",
		"haw",
		"he",
		"hi",
		"ho",
		"hr",
		"ht",
		"hu",
		"hy",
		"hz",
		"ia",
		"id",
		"ie",
		"ig",
		"ii",
		"ik",
		"ilo",
		"io",
		"is",
		"it",
		"iu",
		"ja",
		"jv",
		"ka",
		"kg",
		"ki",
		"kj",
		"kk",
		"kl",
		"km",
		"kn",
		"ko",
		"kok",
		"kr",
		"ks",
		"ku",
		"kv",
		"kw",
		"ky",
		"la",
		"lb",
		"lg",
		"li",
		"ln",
		"lo",
		"lt",
		"lu",
		"lv",
		"mai",
		"mg",
		"mh",
		"mi",
		"mk",
		"ml",
		"mn",
		"mni",
		"mr",
		"ms",
		"mt",
		"my",
		"na",
		"nb",
		"nd",
		"ne",
		"ng",
		"nl",
		"nn",
		"no",
		"nr",
		"nv",
		"ny",
		"oc",
		"oj",
		"om",
		"or",
		"os",
		"pa",
		"pi",
		"pl",
		"ps",
		"pt",
		"qu",
		"rm",
		"rn",
		"ro",
		"ru",
		"rw",
		"sa",
		"sat",
		"sc",
		"sd",
		"se",
		"sg",
		"sh",
		"si",
		"sk",
		"sl",
		"sm",
		"sn",
		"so",
		"sq",
		"sr",
		"ss",
		"st",
		"su",
		"sv",
		"sw",
		"ta",
		"te",
		"tg",
		"th",
		"ti",
		"tk",
		"tl",
		"tn",
		"to",
		"tr",
		"ts",
		"tt",
		"tw",
		"ty",
		"ug",
		"uk",
		"ur",
		"uz",
		"ve",
		"vi",
		"vo",
		"wa",
		"wo",
		"xh",
		"yi",
		"yo",
		"yue",
		"za",
		"zh",
		"zu":
		return s
	}
	return ""
}
func recognize(n Note, fallback string) (string, bool) {
	endpoint := os.Getenv("ASR_URL_" + strings.ToUpper(n.Language))
	if endpoint == "" {
		endpoint = fallback
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return "", false
	}
	q := u.Query()
	if n.Language == "" || n.Language == "auto" {
		q.Del("language")
	} else {
		q.Set("language", n.Language)
	}
	u.RawQuery = q.Encode()
	f, e := os.Open(n.ID + ".m4a")
	if e != nil {
		return "", false
	}
	defer f.Close()
	pr, pw := io.Pipe()
	m := multipart.NewWriter(pw)
	defer pr.Close()
	go func() {
		part, e := m.CreateFormFile("audio_file", "recording.m4a")
		if e == nil {
			_, e = io.Copy(part, f)
		}
		if e == nil {
			e = m.Close()
		}
		pw.CloseWithError(e)
	}()
	text, _, _, ok := postText(u.String(), m.FormDataContentType(), pr, 2*time.Hour)
	return text, ok
}
func postText(endpoint, content string, body io.Reader, timeout time.Duration) (string, string, string, bool) {
	client := http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequest("POST", endpoint, body)
	if err != nil {
		return "", "", "", false
	}
	req.Header.Set("Content-Type", content)
	if tok := os.Getenv("WORKER_TOKEN"); tok != "" {
		req.Header.Set("X-Hush-Worker", tok)
	}
	resp, e := client.Do(req)
	if e != nil {
		return "", "", "", false
	}
	defer resp.Body.Close()
	var data struct {
		Text  *string
		Title string
		Brief string
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&data) != nil || data.Text == nil {
		return "", "", "", false
	}
	return strings.TrimSpace(*data.Text), strings.Join(strings.Fields(data.Title), " "), strings.Join(strings.Fields(data.Brief), " "), true
}

// Claim on disk before contacting the model. Interrupted jobs require an explicit POST.
func claim(id string) (Note, bool) {
	mu.Lock()
	defer mu.Unlock()
	n, ok := read(id)
	if !ok || n.State != "queued" {
		return n, false
	}
	n.Language = speechLanguage(n.Language)
	n.SummaryLanguage = language(n.SummaryLanguage)
	n.State = "processing"
	return n, save(n) == nil
}
func commit(n Note) bool {
	mu.Lock()
	defer mu.Unlock()
	if _, ok := read(n.ID); !ok {
		return false
	}
	if save(n) != nil {
		log.Print("metadata write failed")
		return false
	}
	return true
}
func transcribe(job Note, endpoint string) bool {
	n, ok := claim(job.ID)
	if !ok {
		return false
	}
	text, ok := recognize(n, endpoint)
	if !ok || text == "" {
		n.State = "failed"
		if ok {
			n.State = "no_speech"
		}
		commit(n)
		return false
	}
	n.Text = text
	n.State = "ready"
	n.Title = ""
	n.Summary = ""
	n.Brief = ""
	n.SummaryState = "disabled"
	summaryURL := os.Getenv("SUMMARY_URL")
	if summaryURL == "" {
		return commit(n)
	}
	n.SummaryState = "processing"
	if !commit(n) {
		return false
	}
	return generateNotes(n, summaryURL)
}
func summaryJob(id string) bool {
	mu.Lock()
	n, ok := read(id)
	if !ok || n.State != "ready" || n.SummaryState != "queued" {
		mu.Unlock()
		return false
	}
	n.SummaryState = "processing"
	err := save(n)
	mu.Unlock()
	if err != nil {
		return false
	}
	return generateNotes(n, os.Getenv("SUMMARY_URL"))
}
func generateNotes(n Note, summaryURL string) bool {
	payload, _ := json.Marshal(map[string]string{"text": n.Text, "language": n.SummaryLanguage})
	summary, title, brief, ok := postText(summaryURL, "application/json", bytes.NewReader(payload), 20*time.Minute)
	n.SummaryState = "failed"
	if ok && summary != "" {
		n.Title = title
		n.Brief = brief
		n.Summary = summary
		n.SummaryState = "ready"
	}
	return commit(n)
}
func removeAudio(id string) bool {
	for _, suffix := range []string{".m4a", ".json.tmp"} {
		if err := os.Remove(id + suffix); err != nil && !os.IsNotExist(err) {
			return false
		}
	}
	return true
}
func recoverJobs() {
	if db != nil {
		for _, n := range databaseList("note->>'state'='deleted'") {
			if !removeAudio(n.ID) {
				log.Print("cannot remove deleted audio")
			}
		}
	}
	files, _ := os.ReadDir(".")
	for _, file := range files {
		id, ok := strings.CutSuffix(file.Name(), ".json")
		if ok && idPattern.MatchString(id) {
			if n, found := readRaw(id); found && n.State == "deleted" && !removeAudio(id) {
				log.Print("could not finish deleting audio")
			}
		}
	}
	for _, n := range list() {
		changed := false
		if n.State == "processing" || n.State == "retry" {
			n.State = "failed"
			changed = true
		}
		if n.SummaryState == "processing" {
			n.SummaryState = "failed"
			changed = true
		}
		if n.SummaryState == "" {
			n.SummaryState = "disabled"
			changed = true
		}
		if changed && !commit(n) {
			log.Fatal("cannot recover processing state")
		}
	}
}
func worker(endpoint string) {
	for {
		var pending []Note
		if db != nil {
			pending = databaseList("note->>'state'='queued' OR note->>'summaryState'='queued'")
		} else {
			pending = list()
		}
		for _, n := range pending {
			if n.State == "queued" {
				transcribe(n, endpoint)
			} else if n.SummaryState == "queued" {
				summaryJob(n.ID)
			}
		}
		time.Sleep(3 * time.Second)
	}
}
func main() {
	key := os.Getenv("HUSH_TOKEN")
	url := os.Getenv("ASR_URL")
	if !validTokens(key, os.Getenv("READ_TOKEN"), os.Getenv("WRITE_TOKEN")) || url == "" {
		log.Fatal("set ASR_URL and HUSH_TOKEN; all configured API tokens must be distinct, 32+ characters, no spaces")
	}
	if os.Chdir("data") != nil {
		log.Fatal("missing data directory")
	}
	if err := openArchive(); err != nil {
		log.Fatal("cannot open archive, verify PostgreSQL and volume")
	}
	recoverJobs()
	go worker(url)
	s := http.Server{Addr: ":8080", Handler: api(key, os.Getenv("READ_TOKEN")), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Minute, IdleTimeout: 60 * time.Second}
	log.Fatal(s.ListenAndServe())
}
