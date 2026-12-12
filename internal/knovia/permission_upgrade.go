package knovia

import (
	"database/sql"
	"strings"
)

// Carry earlier space exceptions to existing root pages. New root pages use
// the space default, and an existing page-specific rule takes precedence.
func upgradePagePermissions(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := initializeSpaceMemberships(tx); err != nil {
		return err
	}
	var migrateSpaceGrants bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name IN ('space_users','space_groups'))").Scan(&migrateSpaceGrants); err != nil {
		return err
	}
	if migrateSpaceGrants {
		if _, err := tx.Exec(`CREATE TEMP TABLE permission_upgrade_roots AS
   SELECT p.id,p.space_id FROM pages p JOIN spaces s ON s.id=p.space_id
   WHERE p.parent_id IS NULL AND s.open=0 AND p.id NOT IN (SELECT page_id FROM page_restrictions)`); err != nil {
			return err
		}
	}
	for _, subject := range []struct{ table, key, principals, legacy string }{
		{"page_user_grants", "user_id", "users", "space_users"},
		{"page_group_grants", "group_id", "groups", "space_groups"},
	} {
		var definition string
		if err := tx.QueryRow("SELECT sql FROM sqlite_schema WHERE type='table' AND name=?", subject.table).Scan(&definition); err != nil {
			return err
		}
		if !strings.Contains(definition, "'none'") {
			old := subject.table + "_before_none"
			for _, statement := range []string{
				"ALTER TABLE " + subject.table + " RENAME TO " + old,
				"CREATE TABLE " + subject.table + "(page_id INTEGER NOT NULL REFERENCES page_restrictions(page_id) ON DELETE CASCADE," + subject.key + " INTEGER NOT NULL REFERENCES " + subject.principals + "(id) ON DELETE CASCADE,role TEXT NOT NULL CHECK(role IN ('view','edit','none')),PRIMARY KEY(page_id," + subject.key + "))",
				"INSERT INTO " + subject.table + " SELECT * FROM " + old,
				"DROP TABLE " + old,
			} {
				if _, err := tx.Exec(statement); err != nil {
					return err
				}
			}
		}
		var legacyExists bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name=?)", subject.legacy).Scan(&legacyExists); err != nil {
			return err
		}
		if !legacyExists {
			continue
		}
		users := "SELECT g.space_id,g.user_id FROM " + subject.legacy + " g"
		if subject.key == "group_id" {
			users = "SELECT g.space_id,gu.user_id FROM " + subject.legacy + " g JOIN group_users gu USING(group_id)"
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO space_memberships " + users + " WHERE g.role IN ('view','edit')"); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO page_restrictions SELECT p.id FROM permission_upgrade_roots p JOIN " + subject.legacy + " g USING(space_id) WHERE g.role IN ('view','edit')"); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO " + subject.table + " SELECT p.id,g." + subject.key + ",g.role FROM permission_upgrade_roots p JOIN " + subject.legacy + " g USING(space_id) WHERE g.role IN ('view','edit')"); err != nil {
			return err
		}
		if _, err := tx.Exec("DROP TABLE " + subject.legacy); err != nil {
			return err
		}
	}
	if migrateSpaceGrants {
		if _, err := tx.Exec("DROP TABLE permission_upgrade_roots"); err != nil {
			return err
		}
	}
	// Creating the table and recording preexisting spaces is a single upgrade.
	// A subsequent startup must preserve spaces that an administrator switched.
	var modelsInitialized bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_schema WHERE type='table' AND name='space_permission_legacy')").Scan(&modelsInitialized); err != nil {
		return err
	}
	if !modelsInitialized {
		if _, err := tx.Exec(`CREATE TABLE space_permission_legacy (
		 space_id INTEGER PRIMARY KEY REFERENCES spaces(id) ON DELETE CASCADE
		);
		INSERT INTO space_permission_legacy(space_id)
		 SELECT DISTINCT p.space_id FROM pages p JOIN page_restrictions r ON r.page_id=p.id;`); err != nil {
			return err
		}
	}
	return tx.Commit()
}
