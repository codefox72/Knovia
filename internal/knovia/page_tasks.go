package knovia

import (
	"crypto/rand"
	"database/sql"
	"fmt"
)

// The index has no delivery state. A cycle covers one uninterrupted
// assignment. Completing, removing or reassigning closes the cycle, while
// rescheduling preserves its feedback and assignment receipt.
const taskSchema = `
-- The pre-archive reader unconditionally inserts the seed at startup.
-- Keep this guard even if only an old version or abandoned draft remains.
CREATE TABLE IF NOT EXISTS task_usage(id INTEGER PRIMARY KEY CHECK(id=1));
CREATE TRIGGER IF NOT EXISTS require_task_reader BEFORE INSERT ON backup_identity
 WHEN EXISTS(SELECT 1 FROM backup_identity) AND EXISTS(SELECT 1 FROM task_usage) BEGIN
 SELECT raise(ABORT,'Knovia data requires a task-aware version');
END;
CREATE TABLE IF NOT EXISTS task_documents(
 page_id INTEGER PRIMARY KEY REFERENCES pages ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS draft_tasks(
 draft_id INTEGER PRIMARY KEY REFERENCES page_review_drafts(id) ON DELETE CASCADE,
 plans TEXT NOT NULL
);
CREATE TRIGGER IF NOT EXISTS mark_task_usage AFTER INSERT ON task_documents BEGIN
 INSERT OR IGNORE INTO task_usage VALUES(1);
END;
CREATE TRIGGER IF NOT EXISTS mark_draft_task_usage AFTER INSERT ON draft_tasks BEGIN
 INSERT OR IGNORE INTO task_usage VALUES(1);
END;
CREATE TABLE IF NOT EXISTS published_tasks(
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 block TEXT NOT NULL, assignee INTEGER NOT NULL, due TEXT NOT NULL, remind INTEGER NOT NULL,
 text TEXT NOT NULL, done INTEGER NOT NULL, PRIMARY KEY(page_id,block)
);
CREATE INDEX IF NOT EXISTS my_open_tasks ON published_tasks(assignee,due) WHERE done=0;
CREATE INDEX IF NOT EXISTS task_deadlines ON published_tasks(due) WHERE done=0 AND remind=1;
CREATE TABLE IF NOT EXISTS task_cycles(
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 page_id INTEGER NOT NULL REFERENCES pages ON DELETE CASCADE,
 block TEXT NOT NULL, actor INTEGER NOT NULL, active INTEGER NOT NULL DEFAULT 1
);
CREATE UNIQUE INDEX IF NOT EXISTS current_task_cycle ON task_cycles(page_id,block) WHERE active=1;
CREATE INDEX IF NOT EXISTS cycles_by_page ON task_cycles(page_id);
CREATE TABLE IF NOT EXISTS task_feedback(
 cycle INTEGER PRIMARY KEY REFERENCES task_cycles ON DELETE CASCADE,
 user_id INTEGER NOT NULL, created INTEGER NOT NULL DEFAULT(unixepoch())
);
CREATE TABLE IF NOT EXISTS task_reminders(
 cycle INTEGER NOT NULL REFERENCES task_cycles ON DELETE CASCADE, due TEXT NOT NULL, detail TEXT NOT NULL,
 created INTEGER NOT NULL DEFAULT(unixepoch()), PRIMARY KEY(cycle,due,detail)
);
CREATE TRIGGER IF NOT EXISTS cancel_task_mail AFTER DELETE ON activity_alerts WHEN OLD.kind='pageTask' BEGIN
 DELETE FROM notification_outbox WHERE kind=OLD.kind AND alert_id=OLD.id;
END;
CREATE TRIGGER IF NOT EXISTS trash_task_mail AFTER UPDATE OF deleted ON pages WHEN NEW.deleted=1 BEGIN
 DELETE FROM notification_outbox WHERE kind='pageTask' AND alert_id IN
 (SELECT id FROM activity_alerts WHERE page_id=NEW.id AND kind='pageTask');
END;
CREATE TRIGGER IF NOT EXISTS trash_space_task_mail AFTER INSERT ON space_trash BEGIN
 DELETE FROM notification_outbox WHERE kind='pageTask' AND alert_id IN
 (SELECT a.id FROM activity_alerts a JOIN pages p ON p.id=a.page_id WHERE p.space_id=NEW.space_id AND a.kind='pageTask');
END;
UPDATE workspace_schema SET version=max(version,3),min_reader=3 WHERE id=1;
`

func indexTask(tx *sql.Tx, page int64, block string, plan taskPlan, body taskBody) error {
	_, err := tx.Exec(`INSERT INTO published_tasks VALUES(?,?,?,?,?,?,?) ON CONFLICT(page_id,block) DO UPDATE SET
 assignee=excluded.assignee,due=excluded.due,remind=excluded.remind,text=excluded.text,done=excluded.done`,
		page, block, plan.Assignee, plan.Due, plan.Remind, body.Text, body.Done)
	return err
}

func taskAudit(tx *sql.Tx, p Page, actor int64, action string) error {
	return recordWebAudit(tx, actor, p.Space, p.ID, "page", "task."+action, "task", rand.Text())
}

func publishTasks(tx *sql.Tx, p Page, actor int64, old, next taskPlans, before, after taskFacts) error {
	if err := checkTaskRecipients(tx, p, old, next); err != nil {
		return err
	}
	if len(old) == 0 && len(next) > 0 {
		if _, err := tx.Exec("INSERT INTO task_documents VALUES(?)", p.ID); err != nil {
			return err
		}
	} else if len(old) > 0 && len(next) == 0 {
		if _, err := tx.Exec("DELETE FROM task_documents WHERE page_id=?", p.ID); err != nil {
			return err
		}
	}
	ids := map[string]bool{}
	for id := range old {
		ids[id] = true
	}
	for id := range next {
		ids[id] = true
	}
	for id := range ids {
		was, had := old[id]
		now, has := next[id]
		a, b := before[id], after[id]
		if had && was == now && a == b {
			continue
		}
		if has {
			if _, ok := after[id]; !ok {
				return invalidTask
			}
			if err := indexTask(tx, p.ID, id, now, b); err != nil {
				return err
			}
		} else if _, err := tx.Exec("DELETE FROM published_tasks WHERE page_id=? AND block=?", p.ID, id); err != nil {
			return err
		}
		changed := was.Assignee != now.Assignee
		closing := had && !a.Done && (changed || b.Done)
		opening := has && !b.Done && (changed || a.Done)
		if closing || had && was != now {
			if _, err := tx.Exec(`DELETE FROM activity_alerts WHERE kind='pageTask' AND request_id IN
    (SELECT id FROM task_cycles WHERE page_id=? AND block=? AND active=1)
    AND (? OR detail IN ('soon','overdue'))`, p.ID, id, closing); err != nil {
				return err
			}
			if closing {
				if _, err := tx.Exec("UPDATE task_cycles SET active=0 WHERE page_id=? AND block=? AND active=1", p.ID, id); err != nil {
					return err
				}
			}
		}
		if opening {
			var cycle int64
			if err := tx.QueryRow("INSERT INTO task_cycles(page_id,block,actor) VALUES(?,?,?) RETURNING id", p.ID, id, actor).Scan(&cycle); err != nil {
				return err
			}
			detail := "assigned"
			if had && changed {
				detail = "reassigned"
			}
			if allowed(tx, User{ID: now.Assignee}, p.ID, p.Space, "read") {
				if err := addActivity(tx, activityAlert{User: now.Assignee, Page: p.ID, Request: cycle, Kind: "pageTask", Detail: detail}); err != nil {
					return err
				}
			}
		}
		var actions []string
		switch {
		case !has:
			actions = append(actions, "remove")
		case !had:
			actions = append(actions, "assign")
		case changed:
			actions = append(actions, "reassign")
		case was != now:
			actions = append(actions, "reschedule")
		}
		if had && has && a.Done != b.Done {
			action := "reopen"
			if b.Done {
				action = "complete"
			}
			actions = append(actions, action)
		}
		for _, action := range actions {
			if err := taskAudit(tx, p, actor, action); err != nil {
				return err
			}
		}
	}
	return nil
}

// Rebuild only from immutable current documents. No history, draft, inbox
// or reminder writes are replayed. Existing repositories have no task pages.
func (s *Server) rebuildTaskIndex() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT d.page_id,d.version FROM page_documents d
 WHERE d.page_id IN (SELECT page_id FROM task_documents)`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var version string
		if err = rows.Scan(&id, &version); err != nil {
			return err
		}
		doc, err := s.loadDocument(id, version)
		if err != nil {
			return err
		}
		if _, err = tx.Exec("DELETE FROM published_tasks WHERE page_id=?", id); err != nil {
			return err
		}
		if len(doc.Tasks) == 0 {
			continue
		}
		facts, err := taskBlocks(doc.HTML)
		if err != nil {
			return err
		}
		for block, plan := range doc.Tasks {
			body, ok := facts[block]
			if !ok {
				return fmt.Errorf("invalid task block in page %d", id)
			}
			if err = indexTask(tx, id, block, plan, body); err != nil {
				return err
			}
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) replacePageTasks(tx *sql.Tx, previous, proposal Page, actor int64) error {
	if err := s.loadPage(&previous); err != nil {
		return err
	}
	if len(previous.tasks)+len(proposal.tasks) == 0 {
		return nil
	}
	before, err := taskBlocks(previous.HTML)
	if err != nil {
		return err
	}
	after, err := taskBlocks(proposal.HTML)
	if err != nil {
		return err
	}
	return publishTasks(tx, previous, actor, previous.tasks, proposal.tasks, before, after)
}
