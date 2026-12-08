package store

import (
	"database/sql"
	"errors"
	"time"

	"autoemailer/internal/plugins"
)

var ErrStale = errors.New("the code changed after you opened it")

const pluginSchema = `
CREATE TABLE IF NOT EXISTS plugins(
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  code TEXT NOT NULL,
  approved_hash TEXT NOT NULL DEFAULT '',
  approved_code TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL DEFAULT 0,
  last_error TEXT NOT NULL DEFAULT '',
  created_at INTEGER NOT NULL);
`

type Plugin struct {
	ID           int64
	Name         string
	Description  string
	Code         string
	ApprovedHash string
	ApprovedCode string
	Enabled      bool
	LastError    string
}

// Status is "new" (never approved), "ok" (the approved code is exactly this code) or "changed".
func (p Plugin) Status() string {
	switch {
	case p.ApprovedHash == "":
		return "new"
	case p.ApprovedHash == plugins.Fingerprint(p.Code):
		return "ok"
	}
	return "changed"
}

// Runnable plugins are on and still match what the person approved.
func (p Plugin) Runnable() bool { return p.Enabled && p.Status() == "ok" }

const pluginCols = `id,name,description,code,approved_hash,approved_code,enabled,last_error`

func scanPlugin(sc interface{ Scan(...any) error }) (Plugin, error) {
	var p Plugin
	var en int
	err := sc.Scan(&p.ID, &p.Name, &p.Description, &p.Code, &p.ApprovedHash, &p.ApprovedCode, &en, &p.LastError)
	p.Enabled = en != 0
	return p, err
}

func (s *Store) Plugins() ([]Plugin, error) {
	rows, err := s.db.Query(`SELECT ` + pluginCols + ` FROM plugins ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Plugin{}
	for rows.Next() {
		p, err := scanPlugin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Store) Plugin(id int64) (Plugin, error) {
	p, err := scanPlugin(s.db.QueryRow(`SELECT `+pluginCols+` FROM plugins WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return p, ErrNotFound
	}
	return p, err
}

// AddPlugin saves a new plugin. It starts unapproved and off.
func (s *Store) AddPlugin(name, desc, code string) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO plugins(name,description,code,created_at) VALUES(?,?,?,?)`, name, desc, code, time.Now().Unix())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// UpdatePlugin changes the name and code. Approval stays recorded, but the plugin stops running because the
// fingerprint no longer matches, and the person must review the change.
func (s *Store) UpdatePlugin(id int64, name, code string) error {
	res, err := s.db.Exec(`UPDATE plugins SET name=?, code=?, last_error='' WHERE id=?`, name, code, id)
	return oneRow(res, err)
}

func (s *Store) SetPluginEnabled(id int64, on bool) error {
	res, err := s.db.Exec(`UPDATE plugins SET enabled=? WHERE id=?`, b2i(on), id)
	return oneRow(res, err)
}

// ApprovePlugin records approval of exactly the code the person reviewed. It fails with ErrStale if the stored
// code is no longer the code with that fingerprint.
func (s *Store) ApprovePlugin(id int64, fingerprint string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var code string
	if err := tx.QueryRow(`SELECT code FROM plugins WHERE id=?`, id).Scan(&code); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	if plugins.Fingerprint(code) != fingerprint {
		return ErrStale
	}
	if _, err := tx.Exec(`UPDATE plugins SET approved_hash=?, approved_code=? WHERE id=?`, fingerprint, code, id); err != nil {
		return err
	}
	return tx.Commit()
}

// RejectPlugin removes approval and turns the plugin off.
func (s *Store) RejectPlugin(id int64) error {
	res, err := s.db.Exec(`UPDATE plugins SET approved_hash='', approved_code='', enabled=0 WHERE id=?`, id)
	return oneRow(res, err)
}

func (s *Store) DeletePlugin(id int64) error {
	res, err := s.db.Exec(`DELETE FROM plugins WHERE id=?`, id)
	return oneRow(res, err)
}

func (s *Store) SetPluginError(id int64, msg string) {
	if len(msg) > 300 {
		msg = msg[:300]
	}
	_, _ = s.db.Exec(`UPDATE plugins SET last_error=? WHERE id=?`, msg, id)
}

func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
