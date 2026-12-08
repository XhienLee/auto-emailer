package store

import (
	"database/sql"
	"errors"
	"strconv"
	"time"
)

// The four things the Health page watches.
const (
	CheckSignin = "signin"
	CheckForms  = "forms"
	CheckSend   = "send"
	CheckData   = "data"
)

var CheckNames = []string{CheckSignin, CheckForms, CheckSend, CheckData}

const healthSchema = `
CREATE TABLE IF NOT EXISTS health_days(
  check_name TEXT NOT NULL, day TEXT NOT NULL, ok INTEGER NOT NULL DEFAULT 0, fail INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(check_name, day));
CREATE TABLE IF NOT EXISTS health_state(
  check_name TEXT PRIMARY KEY, fails INTEGER NOT NULL DEFAULT 0, incident_id INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS incidents(
  id INTEGER PRIMARY KEY, check_name TEXT NOT NULL, started INTEGER NOT NULL, ended INTEGER NOT NULL DEFAULT 0,
  detail TEXT NOT NULL);
`

// Event says a check just went down or came back. Kind is "" when nothing changed.
type Event struct {
	Kind     string // "", "down", "up"
	Check    string
	Detail   string
	Duration time.Duration
}

// FailsToDown is how many failed checks in a row mark a check down (setting "health_fails", 1 to 3, default 2).
func (s *Store) FailsToDown() int {
	n, err := strconv.Atoi(s.Setting("health_fails"))
	if err != nil || n < 1 || n > 3 {
		return 2
	}
	return n
}

// Record stores one check result. A check goes down only after FailsToDown failures in a row, so a single
// slow answer does not raise an alarm, and comes back on the first success.
func (s *Store) Record(check string, ok bool, detail string, now time.Time) (Event, error) {
	valid := false
	for _, c := range CheckNames {
		valid = valid || c == check
	}
	if !valid {
		return Event{}, errors.New("unknown check")
	}
	if len(detail) > 300 {
		detail = detail[:300]
	}
	threshold := s.FailsToDown()
	tx, err := s.db.Begin()
	if err != nil {
		return Event{}, err
	}
	defer tx.Rollback()
	col := "fail"
	if ok {
		col = "ok"
	}
	if _, err := tx.Exec(`INSERT INTO health_days(check_name,day,`+col+`) VALUES(?,?,1)
		ON CONFLICT(check_name,day) DO UPDATE SET `+col+`=`+col+`+1`, check, now.Format("2006-01-02")); err != nil {
		return Event{}, err
	}
	var fails int
	var inc int64
	err = tx.QueryRow(`SELECT fails,incident_id FROM health_state WHERE check_name=?`, check).Scan(&fails, &inc)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return Event{}, err
	}
	ev := Event{Check: check, Detail: detail}
	if ok {
		fails = 0
		if inc != 0 {
			var started int64
			if err := tx.QueryRow(`SELECT started FROM incidents WHERE id=?`, inc).Scan(&started); err == nil {
				ev.Duration = now.Sub(time.Unix(started, 0))
			}
			if _, err := tx.Exec(`UPDATE incidents SET ended=? WHERE id=?`, now.Unix(), inc); err != nil {
				return Event{}, err
			}
			inc = 0
			ev.Kind = "up"
		}
	} else {
		fails++
		if inc != 0 {
			_, _ = tx.Exec(`UPDATE incidents SET detail=? WHERE id=?`, detail, inc) // keep the latest reason
		} else if fails >= threshold {
			res, err := tx.Exec(`INSERT INTO incidents(check_name,started,detail) VALUES(?,?,?)`, check, now.Unix(), detail)
			if err != nil {
				return Event{}, err
			}
			inc, _ = res.LastInsertId()
			ev.Kind = "down"
		}
	}
	if _, err := tx.Exec(`INSERT INTO health_state(check_name,fails,incident_id) VALUES(?,?,?)
		ON CONFLICT(check_name) DO UPDATE SET fails=excluded.fails, incident_id=excluded.incident_id`, check, fails, inc); err != nil {
		return Event{}, err
	}
	return ev, tx.Commit()
}

type Day struct {
	Date string  `json:"date"`
	Pct  float64 `json:"pct"` // -1 means no data that day
}

type CheckStatus struct {
	Key    string  `json:"key"`
	Down   bool    `json:"down"`
	Detail string  `json:"detail"`
	Uptime float64 `json:"uptime"` // over days that have data; -1 if none
	Days   []Day   `json:"days"`   // 90 days, oldest first
}

type Incident struct {
	Check   string `json:"check"`
	Started int64  `json:"started"`
	Ended   int64  `json:"ended"` // 0 while still down
	Detail  string `json:"detail"`
}

// Health returns the 90-day picture and the 20 most recent problems.
func (s *Store) Health(now time.Time) ([]CheckStatus, []Incident, error) {
	first := now.AddDate(0, 0, -89).Format("2006-01-02")
	type c struct{ ok, fail int }
	counts := map[string]map[string]c{}
	rows, err := s.db.Query(`SELECT check_name,day,ok,fail FROM health_days WHERE day>=?`, first)
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var n, d string
		var x c
		if err := rows.Scan(&n, &d, &x.ok, &x.fail); err != nil {
			rows.Close()
			return nil, nil, err
		}
		if counts[n] == nil {
			counts[n] = map[string]c{}
		}
		counts[n][d] = x
	}
	rows.Close()
	open := map[string]string{}
	irows, err := s.db.Query(`SELECT check_name,detail FROM incidents WHERE ended=0`)
	if err != nil {
		return nil, nil, err
	}
	for irows.Next() {
		var n, d string
		_ = irows.Scan(&n, &d)
		open[n] = d
	}
	irows.Close()

	var out []CheckStatus
	for _, name := range CheckNames {
		cs := CheckStatus{Key: name, Uptime: -1, Days: make([]Day, 0, 90)}
		cs.Detail, cs.Down = open[name]
		var sum float64
		var n int
		for i := 89; i >= 0; i-- {
			d := now.AddDate(0, 0, -i).Format("2006-01-02")
			x, has := counts[name][d]
			pct := -1.0
			if has && x.ok+x.fail > 0 {
				pct = float64(x.ok) * 100 / float64(x.ok+x.fail)
				sum += pct
				n++
			}
			cs.Days = append(cs.Days, Day{Date: d, Pct: pct})
		}
		if n > 0 {
			cs.Uptime = sum / float64(n)
		}
		out = append(out, cs)
	}
	var incs []Incident
	r2, err := s.db.Query(`SELECT check_name,started,ended,detail FROM incidents ORDER BY started DESC, id DESC LIMIT 20`)
	if err != nil {
		return nil, nil, err
	}
	defer r2.Close()
	for r2.Next() {
		var i Incident
		if err := r2.Scan(&i.Check, &i.Started, &i.Ended, &i.Detail); err != nil {
			return nil, nil, err
		}
		incs = append(incs, i)
	}
	if incs == nil {
		incs = []Incident{}
	}
	return out, incs, r2.Err()
}

// OpenProblems counts checks that are down right now.
func (s *Store) OpenProblems() int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM incidents WHERE ended=0`).Scan(&n)
	return n
}

// Ping is the "saved data" check: the database answers a query.
func (s *Store) Ping() error {
	var one int
	return s.db.QueryRow(`SELECT 1`).Scan(&one)
}
