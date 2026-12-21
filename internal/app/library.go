package app

import (
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"
)

type libraryItem struct {
	Kind    string            `json:"kind"`
	Name    string            `json:"name"`
	Filters map[string]string `json:"filters,omitempty"`
}

type observedHost struct {
	Host  string `json:"host"`
	Count int    `json:"count"`
	Last  string `json:"last"`
	Age   int64  `json:"age_seconds"`
}

type collection struct {
	Items []libraryItem  `json:"items"`
	Hosts []observedHost `json:"hosts"`
}

func library(tx *sql.Tx, w string, r *http.Request) (any, error) {
	if r.Method == http.MethodPost {
		var req struct {
			libraryItem
			Remove bool `json:"remove"`
		}
		if err := body(r, &req); err != nil {
			return nil, err
		}
		if err := changeLibrary(tx, w, req.libraryItem, req.Remove); err != nil {
			return nil, err
		}
	} else if r.Method != http.MethodGet {
		return nil, errors.New("unsupported library operation")
	}
	items, err := readRows[libraryItem](tx, "SELECT query FROM saved WHERE w=? ORDER BY name", w)
	if err != nil {
		return nil, err
	}
	// The events index stores UTC timestamps at fixed nanosecond precision.
	// Use event time here, so importing old logs does not imply a live sensor.
	rows, err := tx.Query(`SELECT json_extract(data,'$.host') AS host,count(*),max(ts) AS latest
		FROM events WHERE w=? GROUP BY host ORDER BY latest DESC,host`, w)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	hosts := []observedHost{}
	at := time.Now()
	for rows.Next() {
		var h observedHost
		if err = rows.Scan(&h.Host, &h.Count, &h.Last); err != nil {
			return nil, err
		}
		last, err := time.Parse(time.RFC3339Nano, h.Last)
		if err != nil {
			return nil, err
		}
		h.Last = last.UTC().Format(time.RFC3339Nano)
		h.Age = at.Unix() - last.Unix()
		hosts = append(hosts, h)
	}
	return collection{items, hosts}, rows.Err()
}

func changeLibrary(tx *sql.Tx, w string, item libraryItem, remove bool) error {
	if item.Kind != "bookmark" && item.Kind != "search" {
		return errors.New("choose bookmark or search")
	}
	if item.Kind == "search" {
		item.Name = strings.TrimSpace(item.Name)
	}
	if strings.TrimSpace(item.Name) == "" || len(item.Name) > 512 || strings.IndexFunc(item.Name, unicode.IsControl) >= 0 {
		return errors.New("use a non-empty name of at most 512 bytes")
	}
	// Separate namespaces allow bookmarking an event with the same ID as a
	// saved search name. Scope every operation by workspace, including deletes.
	key := item.Kind + ":" + item.Name
	if remove {
		_, err := tx.Exec("DELETE FROM saved WHERE w=? AND name=?", w, key)
		return err
	}
	if item.Kind == "bookmark" {
		if len(item.Filters) > 0 {
			return errors.New("a bookmark takes only an event ID")
		}
		var found int
		if err := tx.QueryRow("SELECT 1 FROM events WHERE w=? AND id=?", w, item.Name).Scan(&found); err != nil {
			return err
		}
	} else if err := validateFilters(item.Filters); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM saved WHERE w=?", w).Scan(&n); err != nil {
		return err
	}
	if n >= 200 {
		return errors.New("remove an item before adding more than 200 bookmarks and searches")
	}
	result, err := tx.Exec("INSERT INTO saved(w,name,query) VALUES(?,?,?) ON CONFLICT(w,name) DO NOTHING", w, key, encode(item))
	if err != nil {
		return err
	}
	added, err := result.RowsAffected()
	if err == nil && added == 0 && item.Kind == "search" {
		return errors.New("search name already in use")
	}
	return err
}

// Store only portable filters. A page cursor belongs to the current result.
func validateFilters(filters map[string]string) error {
	if len(filters) == 0 {
		return errors.New("choose at least one filter to save")
	}
	q := make(url.Values, len(filters))
	for field, value := range filters {
		if value == "" || len(value) > 512 {
			return errors.New("use 1–512 bytes per filter")
		}
		if field == "cursor" {
			return errors.New("unsupported saved search field")
		}
		q.Set(field, value)
	}
	_, _, err := searchQuery("", q, false)
	return err
}
