package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	_ "github.com/lib/pq"
	"log"
	"os"
	"strings"
)

var db *sql.DB

// Never interpret an unavailable archive as an empty one.
func checkDB(err error) {
	if err != nil {
		log.Fatal("archive unavailable, stopping to protect originals")
	}
}

func openArchive() error {
	dsn := os.Getenv("DATABASE_URL")
	marker := ".postgres-archive"
	_, statErr := os.Stat(marker)
	if dsn == "" {
		if !os.IsNotExist(statErr) {
			return errors.New("DATABASE_URL required for migrated archive")
		}
		return nil
	}
	conn, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	conn.SetMaxOpenConns(5)
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`CREATE TABLE IF NOT EXISTS echo_notes(id uuid PRIMARY KEY, note jsonb NOT NULL CHECK(note->>'id'=id::text));
 CREATE TABLE IF NOT EXISTS echo_store(singleton bool PRIMARY KEY CHECK(singleton), archive text NOT NULL);
 CREATE INDEX IF NOT EXISTS echo_created ON echo_notes (((note->>'created')::bigint) DESC)`); err != nil {
		return err
	}
	var archive string
	err = tx.QueryRow("SELECT archive FROM echo_store WHERE singleton").Scan(&archive)
	if errors.Is(err, sql.ErrNoRows) && os.IsNotExist(statErr) {
		if err = tx.QueryRow("INSERT INTO echo_store VALUES(true,gen_random_uuid()::text) RETURNING archive").Scan(&archive); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if statErr == nil {
		data, e := os.ReadFile(marker)
		if e != nil || string(data) != archive {
			return fmt.Errorf("archive mismatch")
		}
	} else if !os.IsNotExist(statErr) {
		return statErr
	}
	files, err := os.ReadDir(".")
	if err != nil {
		return err
	}
	var migrated []string
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || !idPattern.MatchString(id) {
			continue
		}
		data, e := os.ReadFile(f.Name())
		var n Note
		if e != nil || json.Unmarshal(data, &n) != nil || n.ID != id {
			return fmt.Errorf("invalid metadata")
		}
		if _, e = tx.Exec("INSERT INTO echo_notes VALUES($1,$2) ON CONFLICT DO NOTHING", id, string(data)); e != nil {
			return e
		}
		migrated = append(migrated, f.Name())
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if statErr != nil {
		if err = os.WriteFile(marker+".tmp", []byte(archive), 0600); err != nil {
			return err
		}
		if err = os.Rename(marker+".tmp", marker); err != nil {
			return err
		}
	}
	db = conn
	for _, path := range migrated {
		if err = os.Remove(path); err != nil {
			return err
		}
	}
	log.Printf("PostgreSQL ready, imported %d metadata files", len(migrated))
	return nil
}
func databaseNote(id string) (n Note, ok bool) {
	var raw []byte
	err := db.QueryRow("SELECT note FROM echo_notes WHERE id=$1", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return n, false
	}
	checkDB(err)
	checkDB(json.Unmarshal(raw, &n))
	return n, true
}
func databaseList(filter string) []Note {
	rows, err := db.Query("SELECT note FROM echo_notes WHERE " + filter + " ORDER BY (note->>'created')::bigint DESC,id")
	checkDB(err)
	defer rows.Close()
	var notes []Note
	for rows.Next() {
		var raw []byte
		checkDB(rows.Scan(&raw))
		var n Note
		checkDB(json.Unmarshal(raw, &n))
		notes = append(notes, n)
	}
	checkDB(rows.Err())
	return notes
}
