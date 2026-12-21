package knovia

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"io/fs"
	"math"
	"net/url"
	"os"
	"path/filepath"
)

type RestoreReport struct {
	Sessions int64 `json:"sessionsInvalidated"`
	Shares   int64 `json:"sharesPaused"`
	HeldMail int64 `json:"heldMail"`
}

type restorePlan struct {
	dir, version string
	report       RestoreReport
}

// RestoreBackupContext reserves a fresh container before accessing the ZIP.
// Only data/ is a completed restore. All checks and changes happen in private
// staging, on the same volume. Never extract over a running or existing site.
func RestoreBackupContext(ctx context.Context, filename, target, version string) (report BackupReport, err error) {
	report.Status, report.Stage = "failed", "destination"
	if ctx.Err() != nil {
		return report, ctx.Err()
	}
	if target == "" {
		return report, errors.New("restore needs a new destination")
	}
	root, err := filepath.Abs(target)
	if err != nil || !outsideWorkspace(root) || os.Mkdir(root, 0700) != nil {
		return report, errors.New("restore needs a new directory under an existing parent")
	}
	defer func() {
		if err != nil {
			_ = os.Remove(root)
		} // Only if empty.
	}()
	stage, err := os.MkdirTemp(root, ".staging-")
	if err != nil {
		return report, errors.New("cannot create private restore staging")
	}
	defer func() {
		if stage != "" && os.RemoveAll(stage) != nil {
			report.Status, report.Stage = "failed", "cleanup"
			err = errors.New("cannot remove restore staging")
		}
	}()
	plan := restorePlan{dir: stage, version: version}
	report, err = verifyBackupContext(ctx, filename, nil, &plan)
	if err != nil {
		return report, err
	}
	report.Status, report.Stage = "failed", "publish"
	if err = ctx.Err(); err != nil {
		return report, err
	}
	final := filepath.Join(root, "data")
	if err = syncRestoredTree(ctx, stage); err != nil {
		return report, err
	}
	if err = ctx.Err(); err != nil {
		return report, err
	}
	if _, e := os.Lstat(final); !os.IsNotExist(e) || os.Rename(stage, final) != nil {
		return report, errors.New("cannot publish restored data")
	}
	stage = ""
	if syncDirectory(root) != nil || syncDirectory(filepath.Dir(root)) != nil {
		return report, errors.New("restored data published but directory sync failed, verify before use")
	}
	report.Status, report.Stage = "verified", "complete"
	return report, nil
}

func outsideWorkspace(root string) bool {
	parent, err := filepath.EvalSymlinks(filepath.Dir(root))
	if err != nil {
		return false
	}
	for dir := parent; ; dir = filepath.Dir(dir) {
		for _, name := range []string{dataLockName, databaseName, previousDatabase} {
			if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
				return false
			}
		}
		if dir == filepath.Dir(dir) {
			return true
		}
	}
}

// Flush files and directories, children first, before making the data visible.
func syncRestoredTree(ctx context.Context, root string) (err error) {
	defer func() {
		if ctx.Err() != nil {
			err = ctx.Err()
		} else if err != nil {
			err = errors.New("cannot sync restored files")
		}
	}()
	var dirs []string
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if entry.IsDir() {
			dirs = append(dirs, path)
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("unexpected restore object")
		}
		file, err := os.OpenFile(path, os.O_RDWR, 0)
		if err != nil {
			return err
		}
		return errors.Join(file.Sync(), file.Close())
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = syncDirectory(dirs[i]); err != nil {
			return err
		}
	}
	return nil
}

// The original archive is unchanged. Old public URLs cannot become valid
// again even if a manager later enables sharing in the restored workspace.
func quarantineRestore(ctx context.Context, s *Server, restore *restorePlan) error {
	// A pending formal edit may otherwise create a fresh digest on startup
	// after the operator has already discarded pre-restore mail.
	if restore != nil {
		if err := s.flushHistory(ctx, math.MaxInt64); err != nil {
			return err
		}
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if restore != nil {
		r := &restore.report
		if err = tx.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM sessions),
      (SELECT count(*) FROM external_shares),(SELECT count(*) FROM notification_outbox)`).Scan(&r.Sessions, &r.Shares, &r.HeldMail); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM account_links;
   INSERT OR REPLACE INTO restore_generation VALUES(1,lower(hex(randomblob(16))));
   DELETE FROM member_invitations;
   DELETE FROM signup_requests;
   UPDATE external_shares SET token='s_'||lower(hex(randomblob(32)));
   UPDATE space_profiles SET sharing=0;
   INSERT OR IGNORE INTO restored_mail_hold(id) SELECT id FROM notification_outbox;
   -- Seal the old calendar bucket. An edit after recovery on the same day
   -- must neither release an old digest nor disappear into a held one.
   UPDATE page_watch_digests SET day=substr(day,1,10)||':restored:'||id
     WHERE id IN (SELECT alert_id FROM notification_outbox WHERE kind='pageWatch');
   UPDATE identity_providers SET enabled=0,tested=0,revision=revision+1;
   UPDATE backup_schedule SET enabled=0,next_at=0,host='',revision=revision+1;
   UPDATE backup_runs SET state='interrupted',finished=unixepoch() WHERE state IN ('queued','running');`); err != nil {
			return err
		}
		if err = recordRestoreAction(ctx, tx, "backup.restore"); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, resetExternalAnswerSpaces+`
 DELETE FROM external_answer_policy;
 DELETE FROM answer_model_state;
 DELETE FROM managed_connections;
 DELETE FROM group_hooks;
 DELETE FROM mattermost_connections;
 DELETE FROM mattermost_throttle;
 DELETE FROM activity_alerts WHERE kind='mattermostFailure';
 DELETE FROM sessions;
  DELETE FROM storage_objects WHERE kind='reserved';
  UPDATE smtp_settings SET host='',username='',password='',signup_enabled=0;`); err != nil {
		return err
	}
	return tx.Commit()
}

func recordRestoreAction(ctx context.Context, tx *sql.Tx, action string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO audit_events(event_id,space_id,actor_id,source,object_type,object_id,action,result,request_id,fields)
 VALUES(?,0,0,'server','workspace',1,?,'success',?,'restore')`, rand.Text(), action, rand.Text())
	return err
}

// ResolveRestoredMail has no transport. A later normal startup revalidates
// recipients, preferences and object access in the usual delivery path.
func ResolveRestoredMail(ctx context.Context, dir, action string) (int64, error) {
	if dir == "" || (action != "resume" && action != "discard") {
		return 0, errors.New("choose resume or discard for an existing restored data directory")
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return 0, errors.New("invalid data directory")
	}
	lock, err := os.OpenFile(filepath.Join(dir, dataLockName), os.O_RDWR, 0)
	if err != nil {
		return 0, errors.New("cannot open restored data lock")
	}
	defer lock.Close()
	if err = tryDataLock(lock); err != nil {
		return 0, errors.New("stop the restored workspace first")
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(dir, databaseName), RawQuery: "mode=rw&_pragma=foreign_keys(1)&_pragma=trusted_schema(0)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return 0, errors.New("cannot open restored database")
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, errors.New("cannot open restored transaction")
	}
	defer tx.Rollback()
	var count int64
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM restored_mail_hold").Scan(&count); err != nil {
		return 0, errors.New("cannot read restored mail status")
	}
	if count == 0 {
		return 0, nil
	}
	if action == "resume" {
		config, e := scanSMTPSettings(tx.QueryRowContext(ctx, smtpSettingsQuery))
		if e != nil || config.Host == "" || config.From == "" || config.BaseURL == "" {
			return 0, errors.New("configure SMTP, the sender and site URL before resuming held mail")
		}
	}
	query := "DELETE FROM restored_mail_hold"
	if action == "discard" {
		query = "DELETE FROM notification_outbox WHERE id IN (SELECT id FROM restored_mail_hold)"
	}
	if _, err = tx.ExecContext(ctx, query); err != nil || recordRestoreAction(ctx, tx, "backup.mail."+action) != nil || tx.Commit() != nil {
		return 0, errors.New("cannot resolve restored mail")
	}
	return count, nil
}
