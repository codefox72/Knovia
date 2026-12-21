package knovia

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"
)

const backupScheduleSchema = `
CREATE TABLE IF NOT EXISTS backup_schedule(
 id INTEGER PRIMARY KEY CHECK(id=1), target TEXT NOT NULL DEFAULT '',
 host TEXT NOT NULL DEFAULT '', enabled INTEGER NOT NULL DEFAULT 0,
 weekday INTEGER NOT NULL DEFAULT -1, minutes INTEGER NOT NULL DEFAULT 120,
 retention INTEGER NOT NULL DEFAULT 7, revision INTEGER NOT NULL DEFAULT 0,
 failures INTEGER NOT NULL DEFAULT 0, next_at INTEGER NOT NULL DEFAULT 0
);
INSERT OR IGNORE INTO backup_schedule(id) VALUES(1);
CREATE TABLE IF NOT EXISTS backup_runs(
 id INTEGER PRIMARY KEY AUTOINCREMENT, target TEXT NOT NULL, host TEXT NOT NULL,
 name TEXT NOT NULL UNIQUE, state TEXT NOT NULL, actor INTEGER NOT NULL,
 started INTEGER NOT NULL, finished INTEGER NOT NULL DEFAULT 0,
 bytes INTEGER NOT NULL DEFAULT 0, mtime INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS backup_runs_rotation ON backup_runs(host,state,id DESC);
CREATE UNIQUE INDEX IF NOT EXISTS single_backup_job ON backup_runs((1)) WHERE state IN ('queued','running');
`

var backupZone = time.FixedZone("UTC+8", 8*3600)
var backupAlias = regexp.MustCompile(`^[\pL\pN_-]{1,48}$`)
var ownedBackup = regexp.MustCompile(`^knovia-[0-9]{8}-[0-9]{6}-[A-Z2-7]{26}\.zip$`)
var backupConflict = problem{409, "备份设置或运行状态已变化，请刷新"}
var backupUnavailable = problem{400, "备份目标不可用，请检查目录、权限和可用空间"}

type backupScheduler struct {
	server  *Server
	targets map[string]string
	done    chan struct{}
	wake    chan struct{}
	run     func(context.Context, string) error
}

type backupPlan struct {
	Enabled   bool   `json:"enabled"`
	Target    string `json:"target"`
	Weekday   int    `json:"weekday"`
	At        string `json:"at"`
	Retention int    `json:"retention"`
	Revision  int64  `json:"revision"`
	Next      int64  `json:"next"`
	Failures  int    `json:"failures"`
	host      string
	minutes   int
}

type backupRecord struct {
	State    string `json:"state"`
	Target   string `json:"target"`
	Started  int64  `json:"started"`
	Finished int64  `json:"finished"`
	Bytes    int64  `json:"bytes"`
}

type backupStatus struct {
	backupPlan
	Targets     []string      `json:"targets"`
	UserID      int64         `json:"userId"`
	Paused      bool          `json:"paused"`
	Last        *backupRecord `json:"last,omitempty"`
	VerifiedRun *backupRecord `json:"verifiedRun,omitempty"`
}

func nextBackupTime(now time.Time, weekday, minutes int) time.Time {
	local := now.In(backupZone)
	candidate := time.Date(local.Year(), local.Month(), local.Day(), minutes/60, minutes%60, 0, 0, backupZone)
	if !candidate.After(local) {
		candidate = candidate.AddDate(0, 0, 1)
	}
	if weekday >= 0 {
		candidate = candidate.AddDate(0, 0, (weekday-int(candidate.Weekday())+7)%7)
	}
	return candidate
}

func readBackupPlan(q reader) (backupPlan, error) {
	var p backupPlan
	err := q.QueryRow("SELECT enabled,target,weekday,minutes,retention,revision,next_at,failures,host FROM backup_schedule WHERE id=1").
		Scan(&p.Enabled, &p.Target, &p.Weekday, &p.minutes, &p.Retention, &p.Revision, &p.Next, &p.Failures, &p.host)
	p.At = fmt.Sprintf("%02d:%02d", p.minutes/60, p.minutes%60)
	return p, err
}

// The local activation ID is deliberately outside the database and the ZIP.
// Restoring a backup alone must never activate its old schedule or retention.
func (b *backupScheduler) binding(alias string, create bool) (string, error) {
	path, ok := b.targets[alias]
	if !ok || !backupAlias.MatchString(alias) || !filepath.IsAbs(path) {
		return "", backupUnavailable
	}
	filename := filepath.Join(filepath.Dir(b.server.database), ".backup-host")
	if create {
		file, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err == nil {
			id, e := token()
			if e == nil {
				_, e = file.WriteString(id)
			}
			if e == nil {
				e = file.Sync()
			}
			if file.Close() != nil || e != nil {
				_ = os.Remove(filename)
				return "", backupUnavailable
			}
		} else if !os.IsExist(err) {
			return "", backupUnavailable
		}
	}
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 64 {
		return "", backupUnavailable
	}
	id, err := os.ReadFile(filename)
	if err != nil || !documentVersion.Match(id) {
		return "", backupUnavailable
	}
	return impactToken(string(id), alias, path), nil
}

func (b *backupScheduler) checkTarget(ctx context.Context, alias string) (string, error) {
	target, ok := b.targets[alias]
	if !ok || !backupAlias.MatchString(alias) || !filepath.IsAbs(target) {
		return "", backupUnavailable
	}
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil || filepath.Clean(target) != resolved {
		return "", backupUnavailable
	}
	data, err := filepath.EvalSymlinks(filepath.Dir(b.server.database))
	if err != nil {
		return "", backupUnavailable
	}
	data, err = filepath.Abs(data)
	if err != nil {
		return "", backupUnavailable
	}
	for _, pair := range [][2]string{{data, resolved}, {resolved, data}} {
		ancestor, err := os.Stat(pair[0])
		if err != nil {
			return "", backupUnavailable
		}
		for dir := pair[1]; ; dir = filepath.Dir(dir) {
			info, err := os.Stat(dir)
			if err != nil || os.SameFile(info, ancestor) {
				return "", backupUnavailable
			}
			if filepath.Dir(dir) == dir {
				break
			}
		}
	}
	if err := backupPreflight(ctx, b.server.readers, os.TempDir(), target); err != nil {
		return "", backupUnavailable
	}
	probe, err := os.CreateTemp(target, ".knovia-check-")
	if err != nil {
		return "", backupUnavailable
	}
	closeErr := probe.Close()
	if os.Remove(probe.Name()) != nil || closeErr != nil {
		return "", backupUnavailable
	}
	return target, nil
}

func (b *backupScheduler) status(tx *sql.Tx, actor int64) (backupStatus, error) {
	out := backupStatus{UserID: actor, Targets: []string{}}
	for alias := range b.targets {
		if backupAlias.MatchString(alias) {
			out.Targets = append(out.Targets, alias)
		}
	}
	slices.Sort(out.Targets)
	p, err := readBackupPlan(tx)
	if err != nil {
		return out, err
	}
	out.backupPlan = p
	if p.Target != "" {
		host, err := b.binding(p.Target, false)
		out.Paused = err != nil || host != p.host
		if out.Paused {
			out.Next = 0
		}
	}
	last := func(where string) (*backupRecord, error) {
		var record backupRecord
		err := tx.QueryRow("SELECT state,target,started,finished,bytes FROM backup_runs "+where+" ORDER BY id DESC LIMIT 1").
			Scan(&record.State, &record.Target, &record.Started, &record.Finished, &record.Bytes)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &record, nil
	}
	out.Last, err = last("")
	if err == nil {
		out.VerifiedRun, err = last("WHERE state IN ('verified','rotation')")
	}
	return out, err
}

func (s *Server) backupSettings(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	b := s.backups
	change := r.Method == http.MethodPut || r.Method == http.MethodPost
	manual := r.Method == http.MethodPost
	var in struct {
		backupPlan
		UserID int64 `json:"userId"`
	}
	var host string
	if change {
		if err := read(w, r, &in); err != nil {
			return err
		}
		if in.UserID != u.ID {
			return backupConflict
		}
		if !manual {
			at, err := time.Parse("15:04", in.At)
			if err != nil || at.Format("15:04") != in.At || in.Weekday < -1 || in.Weekday > 6 || in.Retention < 1 || in.Retention > 365 {
				return problem{400, "请检查备份时间和保留份数"}
			}
			in.minutes = at.Hour()*60 + at.Minute()
			if in.Target != "" || in.Enabled {
				if _, err = b.checkTarget(r.Context(), in.Target); err != nil {
					return err
				}
			}
		}
	}
	tx, err := s.db.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: !change})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, true); err != nil {
		return err
	}
	code := 200
	if change {
		current, err := b.status(tx, u.ID)
		if err != nil {
			return err
		}
		if current.Revision != in.Revision || current.Last != nil && (current.Last.State == "running" || current.Last.State == "queued") {
			return backupConflict
		}
		action := "backup.settings"
		if manual {
			if current.Paused || current.Target == "" || in.Target != current.Target {
				return backupConflict
			}
			if err = queueBackup(tx, current.backupPlan, u.ID); err != nil {
				return err
			}
			// A delayed duplicate POST must not queue another run after completion.
			if _, err = tx.Exec("UPDATE backup_schedule SET revision=revision+1 WHERE id=1"); err != nil {
				return err
			}
			action = "backup.request"
			code = 202
		} else {
			if in.Target != "" {
				if host, err = b.binding(in.Target, true); err != nil {
					return err
				}
			}
			next := int64(0)
			if in.Enabled {
				next = nextBackupTime(time.Now(), in.Weekday, in.minutes).Unix()
			}
			_, err = tx.Exec(`UPDATE backup_schedule SET target=?,host=?,enabled=?,weekday=?,minutes=?,retention=?,revision=revision+1,next_at=? WHERE id=1`,
				in.Target, host, in.Enabled, in.Weekday, in.minutes, in.Retention, next)
			if err != nil {
				return err
			}
		}
		if _, err = tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
   VALUES(?,0,?,'web','workspace',1,?,'success',?,'backup')`, rand.Text(), u.ID, action, rand.Text()); err != nil {
			return err
		}
	}
	out, err := b.status(tx, u.ID)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if change {
		select {
		case b.wake <- struct{}{}:
		default:
		}
	}
	write(w, code, out)
	return nil
}

func queueBackup(tx *sql.Tx, p backupPlan, actor int64) error {
	name := "knovia-" + time.Now().In(backupZone).Format("20060102-150405") + "-" + rand.Text() + ".zip"
	_, err := tx.Exec("INSERT INTO backup_runs(target,host,name,state,actor,started) VALUES(?,?,?,'queued',?,unixepoch())", p.Target, p.host, name, actor)
	return err
}

func (s *Server) initBackups(ctx context.Context, targets map[string]string) error {
	b := &backupScheduler{server: s, targets: targets, run: s.OnlineBackup, wake: make(chan struct{}, 1)}
	s.backups = b
	if err := b.recoverInterrupted(ctx); err != nil {
		return err
	}
	if len(targets) == 0 {
		return nil
	}
	b.done = make(chan struct{})
	go func() {
		defer close(b.done)
		timer := time.NewTicker(30 * time.Second)
		defer timer.Stop()
		for ctx.Err() == nil {
			if err := b.tick(ctx); err != nil && ctx.Err() == nil {
				log.Print("backup job state could not be updated")
			}
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			case <-b.wake:
			}
		}
	}()
	return nil
}

// Every online backup captures its own running row. A restored database
// must remain configurable even when no destinations are installed here.
func (b *backupScheduler) recoverInterrupted(ctx context.Context) error {
	tx, err := b.server.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	p, err := readBackupPlan(tx)
	if err != nil {
		return err
	}
	j := backupJob{plan: p}
	err = tx.QueryRow("SELECT id,actor FROM backup_runs WHERE state IN ('queued','running')").Scan(&j.id, &j.actor)
	if err != nil && err != sql.ErrNoRows {
		return err
	}
	if p.Enabled {
		host, e := b.binding(p.Target, false)
		if e != nil || host != p.host {
			return pauseUnboundPlan(tx, j)
		}
	}
	if j.id == 0 {
		return nil
	}
	if err = finishJob(tx, j, "interrupted", 0, 0); err != nil {
		return err
	}
	return tx.Commit()
}

// Removing a target or restoring a schedule on another host requires an
// explicit reactivation. Disable it and warn once, even without a worker.
func pauseUnboundPlan(tx *sql.Tx, j backupJob) error {
	state := "interrupted"
	if j.id == 0 {
		state = "destination"
		if err := queueBackup(tx, j.plan, 0); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT id FROM backup_runs WHERE state='queued'").Scan(&j.id); err != nil {
			return err
		}
	}
	if _, err := tx.Exec("UPDATE backup_schedule SET enabled=0,next_at=0,host='',revision=revision+1 WHERE id=1"); err != nil {
		return err
	}
	if err := finishJob(tx, j, state, 0, 0); err != nil {
		return err
	}
	return tx.Commit()
}

type backupJob struct {
	id    int64
	name  string
	actor int64
	plan  backupPlan
}

// There is only one scheduler per locked directory. Claim in a short
// transaction. Missed calendar slots are coalesced into one catch-up run.
func (b *backupScheduler) claim(ctx context.Context) (backupJob, error) {
	var j backupJob
	tx, err := b.server.db.BeginTx(ctx, nil)
	if err != nil {
		return j, err
	}
	defer tx.Rollback()
	p, err := readBackupPlan(tx)
	if err != nil {
		return j, err
	}
	j.plan = p
	var state, host, target string
	err = tx.QueryRow("SELECT id,name,actor,state,target,host FROM backup_runs WHERE state IN ('running','queued')").Scan(&j.id, &j.name, &j.actor, &state, &target, &host)
	if err != nil && err != sql.ErrNoRows {
		return j, err
	}
	if err == sql.ErrNoRows && (!p.Enabled || p.Next > time.Now().Unix()) {
		return backupJob{}, nil
	}
	binding, e := b.binding(p.Target, false)
	valid := e == nil && binding == p.host
	if !valid {
		return backupJob{}, pauseUnboundPlan(tx, j)
	}
	if state == "queued" && j.actor != 0 {
		if e := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND admin=1
			AND NOT EXISTS(SELECT 1 FROM suspended_users WHERE user_id=users.id))`, j.actor).Scan(&valid); e != nil {
			return backupJob{}, e
		}
	}
	if state != "" && (!valid || host != binding || target != p.Target || state == "running") {
		if err = finishJob(tx, j, "interrupted", 0, 0); err != nil {
			return j, err
		}
		return backupJob{}, tx.Commit()
	}
	if err == sql.ErrNoRows {
		if err = queueBackup(tx, p, 0); err != nil {
			return j, err
		}
		if _, err = tx.Exec("UPDATE backup_schedule SET next_at=? WHERE id=1", nextBackupTime(time.Now(), p.Weekday, p.minutes).Unix()); err != nil {
			return j, err
		}
		if err = tx.QueryRow("SELECT id,name FROM backup_runs WHERE state='queued'").Scan(&j.id, &j.name); err != nil {
			return j, err
		}
	}
	if _, err = tx.Exec("UPDATE backup_runs SET state='running' WHERE id=?", j.id); err != nil {
		return j, err
	}
	return j, tx.Commit()
}

func (b *backupScheduler) tick(ctx context.Context) error {
	j, err := b.claim(ctx)
	if err != nil || j.id == 0 {
		return err
	}
	state := "failed"
	var size, mtime int64
	dir, err := b.checkTarget(ctx, j.plan.Target)
	if err != nil {
		state = "destination"
	} else if ownedBackup.MatchString(j.name) {
		path := filepath.Join(dir, j.name)
		if err = b.run(ctx, path); err == nil {
			if info, e := os.Lstat(path); e == nil && info.Mode().IsRegular() {
				size, mtime = info.Size(), info.ModTime().UnixNano()
				state = "verified"
				if err = b.rotate(ctx, dir, j); err != nil {
					state = "rotation"
				}
			}
		}
	}
	if ctx.Err() != nil && state != "verified" && state != "rotation" {
		state = "interrupted"
	}
	tx, err := b.server.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = finishJob(tx, j, state, size, mtime); err != nil {
		return err
	}
	return tx.Commit()
}

func finishJob(tx *sql.Tx, j backupJob, state string, size, mtime int64) error {
	if _, err := tx.Exec("UPDATE backup_runs SET state=?,finished=unixepoch(),bytes=?,mtime=? WHERE id=?", state, size, mtime, j.id); err != nil {
		return err
	}
	result := "success"
	if state == "verified" {
		if _, err := tx.Exec("UPDATE backup_schedule SET failures=0"); err != nil {
			return err
		}
	} else {
		result = "failed"
		if _, err := tx.Exec("UPDATE backup_schedule SET failures=failures+1"); err != nil {
			return err
		}
		if _, err := tx.Exec(`INSERT INTO activity_alerts(user_id,kind,request_id,detail)
   SELECT id,'backupFailure',?,CASE WHEN (SELECT failures FROM backup_schedule)>1 THEN 'repeated' ELSE 'first' END
   FROM users WHERE admin=1 AND id NOT IN (SELECT user_id FROM suspended_users)`, j.id); err != nil {
			return err
		}
	}
	_, err := tx.Exec(`INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
   VALUES(?,0,?,'server','backup',?,'backup.run',?,?,'backup')`, rand.Text(), j.actor, j.id, result, rand.Text())
	return err
}

// Only rotate names created by this deployment in this destination. A
// replaced, moved or unrecognized file is never silently removed.
func (b *backupScheduler) rotate(ctx context.Context, dir string, j backupJob) error {
	if j.plan.Retention < 1 {
		return backupConflict
	}
	rows, err := b.server.readers.QueryContext(ctx, `SELECT id,name,bytes,mtime FROM backup_runs
 WHERE host=? AND state IN ('verified','rotation') ORDER BY id DESC`, j.plan.host)
	if err != nil {
		return err
	}
	defer rows.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	// The newly published file accounts for the first copy. Missing names
	// do not count toward the number that should remain on disk.
	kept := 1
	for rows.Next() {
		var id, size, mtime int64
		var name string
		if err = rows.Scan(&id, &name, &size, &mtime); err != nil {
			return err
		}
		if !ownedBackup.MatchString(name) || ctx.Err() != nil {
			return backupConflict
		}
		info, err := root.Lstat(name)
		if err == nil {
			if !info.Mode().IsRegular() || info.Size() != size || info.ModTime().UnixNano() != mtime {
				return backupConflict
			}
			if kept < j.plan.Retention {
				kept++
				continue
			}
			if err = root.Remove(name); err != nil {
				return err
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if _, err = b.server.db.ExecContext(ctx, "UPDATE backup_runs SET state='retired' WHERE id=?", id); err != nil {
			return err
		}
	}
	return rows.Err()
}
