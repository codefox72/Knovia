package knovia

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

// Five explicit shares overlap the branch at level 10. A sibling stays
// visible through all five links. Only the database part of the preview
// runs here, so fixture creation needs no document files.
func overlappingArchive(t testing.TB, pages int) *Server {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "workspace.db"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	<-s.attachmentIndexDone // Finish startup scans before seeding database-only fixtures.
	_, err = s.db.Exec(`
 INSERT INTO users(id,email,name,password,admin)
 SELECT value,'user'||value||'@example.test','member '||value,X'',value=1 FROM json_each('[1,2,3,4,5]');
 INSERT INTO spaces(id,name) VALUES(1,'manual');
 INSERT INTO space_memberships SELECT 1,id FROM users;
 INSERT INTO space_administrators VALUES(1,1);
 UPDATE space_profiles SET sharing=1 WHERE space_id=1;
 WITH RECURSIVE branch(id) AS (VALUES(1) UNION ALL SELECT id+1 FROM branch WHERE id<?+10)
 INSERT INTO pages(id,space_id,parent_id,title)
 SELECT id,1,CASE WHEN id=?+10 THEN 9 WHEN id>1 THEN min(id-1,10) END,'chapter '||id FROM branch;
 INSERT INTO page_creation SELECT id,1,unixepoch() FROM pages;
 INSERT INTO page_documents SELECT id,printf('%064x',id) FROM pages;
 INSERT INTO external_shares(id,page_id,space_id,user_id,descendants,selected_only)
 SELECT id,id,1,1,1,1 FROM pages WHERE id<=5;
 INSERT INTO share_selected_chapters SELECT x.id,p.id FROM external_shares x JOIN pages p ON p.id>x.page_id`, pages, pages)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func overlappingPlan(t testing.TB, tx *sql.Tx, pages int) archivePlan {
	t.Helper()
	plan, err := planPageArchive(tx, 1, archiveRequest{UserID: 1, PageID: 10, Branch: true, Expires: time.Now().Unix() + 300})
	if err != nil || plan.Count != pages || len(plan.Shares) != 5 {
		t.Fatalf("pages=%d shares=%d err=%v", plan.Count, len(plan.Shares), err)
	}
	for _, link := range plan.Shares {
		if link.Revoke || len(link.Chapters) != pages || link.Chapters[0].ID != 10 || link.Chapters[pages-1].ID != int64(pages+9) {
			t.Fatalf("link %d: revoke=%t chapters=%d", link.ID, link.Revoke, len(link.Chapters))
		}
	}
	return plan
}

// Count actual SQLite reads on the one connection used by the plan.
type archiveReadCounter struct {
	driver  driver.Driver
	path    string
	queries int
}

func (c *archiveReadCounter) Driver() driver.Driver { return c.driver }
func (c *archiveReadCounter) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.driver.Open(c.path)
	if err != nil {
		return nil, err
	}
	return archiveCountedConn{conn, c}, nil
}

type archiveCountedConn struct {
	driver.Conn
	counter *archiveReadCounter
}

func (c archiveCountedConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	c.counter.queries++
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func TestPageArchiveOverlappingShareReads(t *testing.T) {
	reads := func(pages int, restore bool) int {
		s := overlappingArchive(t, pages)
		if restore {
			// Archive only the outer root. The active descendants still belong
			// to the branch preview and to all five newer personal links.
			if _, err := s.db.Exec(`UPDATE external_shares SET selected_only=0, page_id=6 WHERE id=1;
 UPDATE external_shares SET selected_only=0;
 DELETE FROM share_selected_chapters;
 INSERT INTO page_archives VALUES(1,'previous',unixepoch())`); err != nil {
				t.Fatal(err)
			}
		}
		counter := &archiveReadCounter{driver: s.readers.Driver(), path: s.database}
		db := sql.OpenDB(counter)
		defer db.Close()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if restore {
			plan, err := planPageArchive(tx, 1, archiveRequest{UserID: 1, PageID: 1, Restore: true, Branch: true, Expires: time.Now().Unix() + 300})
			if err != nil || plan.Count != 1 || plan.ImplicitShares != 5 {
				t.Fatalf("restore pages=%d implicit=%d err=%v", plan.Count, plan.ImplicitShares, err)
			}
		} else {
			overlappingPlan(t, tx, pages)
		}
		return counter.queries
	}
	for _, restore := range []bool{false, true} {
		small, large := reads(4, restore), reads(36, restore)
		t.Logf("overlapping preview reads (restore=%t): 4 pages=%d, 36 pages=%d", restore, small, large)
		if large-small > 32 {
			t.Errorf("32 more pages under the same creator's five links cost %d extra queries, want at most 32", large-small)
		}
	}
}

func BenchmarkPageArchiveOverlap(b *testing.B) {
	for _, pages := range []int{100, 300} {
		s := overlappingArchive(b, pages)
		for _, mode := range []string{"preview", "write"} {
			b.Run(fmt.Sprintf("%d/%s", pages, mode), func(b *testing.B) {
				db := s.readers
				if mode == "write" {
					db = s.db
				}
				b.ReportAllocs()
				for b.Loop() {
					tx, err := db.Begin()
					if err != nil {
						b.Fatal(err)
					}
					plan := overlappingPlan(b, tx, pages)
					if mode == "write" {
						for _, link := range plan.Shares {
							if err := link.apply(tx, 1, "batch"); err != nil {
								b.Fatal(err)
							}
						}
						now := time.Now().Unix()
						for _, p := range plan.Items {
							if err := p.apply(tx, 1, 1, "batch", now, false); err != nil {
								b.Fatal(err)
							}
						}
					}
					// Reuse the same pre-archive database for every iteration.
					if err := tx.Rollback(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}
