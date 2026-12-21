package app

import (
	"database/sql"
	"errors"
)

var errFleetPair = errors.New("Fleet registry and evidence do not match. Restore the paired private receiver directory and database")

// This optional extension is installed transactionally only on a receiver
// database. The Lite backup includes both tables. No key material enters it.
func pairFleet(tx *sql.Tx, w, authority, known string, revoked []string) (string, []string, error) {
	if _, err := tx.Exec(`
 CREATE TABLE IF NOT EXISTS fleet_links(w TEXT PRIMARY KEY REFERENCES spaces(w),authority TEXT NOT NULL,link TEXT UNIQUE NOT NULL);
 CREATE TABLE IF NOT EXISTS fleet_denied(w TEXT REFERENCES fleet_links(w),device TEXT,PRIMARY KEY(w,device));
 `); err != nil {
		return "", nil, err
	}
	var ca, link string
	err := tx.QueryRow("SELECT authority,link FROM fleet_links WHERE w=?", w).Scan(&ca, &link)
	if errors.Is(err, sql.ErrNoRows) && known == "" {
		link = hash(encode([]string{w, authority, uid()}))
		_, err = tx.Exec("INSERT INTO fleet_links VALUES(?,?,?)", w, authority, link)
	} else if errors.Is(err, sql.ErrNoRows) || err == nil && (ca != authority || known != "" && link != known) {
		return "", nil, errFleetPair
	}
	if err != nil {
		return "", nil, err
	}
	for _, id := range revoked {
		if _, err := tx.Exec("INSERT OR IGNORE INTO fleet_denied VALUES(?,?)", w, id); err != nil {
			return "", nil, err
		}
	}
	deny, err := readRows[string](tx, "SELECT json_quote(device) FROM fleet_denied WHERE w=?", w)
	return link, deny, err
}
