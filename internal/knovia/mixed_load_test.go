//go:build knovia_load

package knovia

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Opt-in because it creates tens of thousands of real files. All HTTP
// requests go through the normal handler, without network or browser time.
func TestMixedWorkspaceLoad(t *testing.T) {
	pages := 10000
	if raw := os.Getenv("KNOVIA_LOAD_PAGES"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 100 || n > 10000 {
			t.Fatal("KNOVIA_LOAD_PAGES must be 100..10000")
		}
		pages = n
	}
	f := setupFixture(t)
	space := permissionScenarioSpace(f, "edit")
	var clients [10]permissionAccount
	var docs [10]Page
	var links [10]string
	for i := range clients {
		clients[i] = addPermissionAccount(f, fmt.Sprintf("load%d", i), space.ID)
		docs[i] = f.page(space.ID, 0, fmt.Sprintf("Notes %d", i))
		for j := range 2 {
			var upload map[string]string
			f.request(f.admin, "POST", docs[i].api()+"/files", 201, uploadBody(t, fmt.Sprintf("notes-%d.txt", j), []byte(strings.Repeat("working notes ", 40))), &upload)
			links[i] += fmt.Sprintf(`<p><a href="%s">file</a></p>`, upload["url"])
		}
		f.request(f.admin, "PUT", docs[i].api(), 200, saveInput{Title: docs[i].Title, HTML: "<p>Notes</p>" + links[i], Body: "Notes"}, &docs[i])
	}
	started := time.Now()
	for base := 10; base < pages; base += 200 {
		entries := make([]importEntry, 0, 200)
		assets := map[string][]byte{}
		for i := base; i < min(pages, base+200); i++ {
			label := fmt.Sprintf("Runbook %05d", i)
			a, b := fmt.Sprintf("left-%d.txt", i), fmt.Sprintf("right-%d.txt", i)
			for _, name := range []string{a, b} {
				assets[name] = []byte(strings.Repeat(name+" sample record ", 20))
			}
			content := fmt.Sprintf("<p>%s</p><p><a href=\"%s\">left</a> <a href=\"%s\">right</a></p>", strings.Repeat("现场操作记录。", 40), a, b)
			entries = append(entries, importEntry{fmt.Sprintf("%d.md", i), label, content})
		}
		r := workspaceRequest(f, f.admin, "POST", "/api/import", nil)
		if err := f.app.publishImport(r, User{ID: 1, Admin: true}, space.ID, entries, assets, f.app.storeDocument); err != nil {
			t.Fatal(base, err)
		}
		if base%2000 == 10 {
			t.Logf("seeded %d pages in %s", base+len(entries), time.Since(started).Round(time.Millisecond))
		}
	}
	var uploaded int
	if err := f.app.db.QueryRow("SELECT count(*) FROM files").Scan(&uploaded); err != nil || uploaded != pages*2 {
		t.Fatal(uploaded, err)
	}
	// Imports allocate consecutive IDs in this otherwise idle fixture. Create
	// ten-level paths, and make every tenth branch private to its creator.
	first := docs[9].ID + 1
	tx, err := f.app.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		"UPDATE pages SET parent_id=id-1 WHERE id>=?1 AND (id-?1)%10!=0",
		"INSERT INTO page_restrictions SELECT id FROM pages WHERE id>=?1 AND (id-?1)%100=0",
		"INSERT INTO page_default_permissions SELECT page_id,'none' FROM page_restrictions WHERE page_id>=?1",
	} {
		if _, err := tx.Exec(stmt, first); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	f.request(clients[3].client, "GET", fmt.Sprintf("/api/pages/%d", first+9), 404, nil, nil)
	f.request(clients[3].client, "GET", fmt.Sprintf("/api/pages/%d", first+19), 200, nil, nil)
	t.Logf("ready %d pages %d uploads in %s", pages, uploaded, time.Since(started).Round(time.Millisecond))
	// Each member keeps one outstanding request at most. Count only requests
	// that began inside the actual backup window, even on fast machines.
	type sample struct {
		kind    string
		start   time.Time
		elapsed time.Duration
	}
	var sequence int
	measure := func(name string, rounds int, online bool) map[string]time.Duration {
		sequence++
		var results [10][]sample
		var failures [10]error
		var wg sync.WaitGroup
		start := make(chan struct{})
		var completed time.Time
		var backupErr error
		if online {
			destination := filepath.Join(t.TempDir(), "snapshot.zip")
			wg.Go(func() { <-start; backupErr = f.app.OnlineBackup(t.Context(), destination); completed = time.Now() })
		}
		for i, client := range clients {
			wg.Go(func() {
				<-start
				for round := range rounds {
					if t.Context().Err() != nil {
						return
					}
					p := docs[i]
					method, path, kind := "GET", p.api(), "read"
					var data []byte
					switch {
					case i < 3:
						method, kind = "PUT", "save"
						text := fmt.Sprintf("worker %d stage %d round %d", i, sequence, round)
						data, _ = json.Marshal(saveInput{Title: p.Title, Revision: p.Revision, Epoch: p.Epoch, HTML: "<p>" + text + "</p>" + links[i], Body: text})
					case i < 5:
						kind = "search"
						path = fmt.Sprintf("/api/search?paged=1&kind=page&q=Runbook&space=%d", space.ID)
					}
					req := workspaceRequest(f, client.client, method, path, bytes.NewReader(data))
					w := httptest.NewRecorder()
					begin := time.Now()
					f.app.ServeHTTP(w, req)
					elapsed := time.Since(begin)
					if w.Code != 200 {
						failures[i] = fmt.Errorf("%s HTTP %d", kind, w.Code)
						return
					}
					if kind == "save" {
						if json.Unmarshal(w.Body.Bytes(), &docs[i]) != nil || docs[i].Revision <= p.Revision {
							failures[i] = fmt.Errorf("save did not advance revision")
							return
						}
					} else if kind == "search" {
						var found searchResponse
						if json.Unmarshal(w.Body.Bytes(), &found) != nil || len(found.Results) != 30 {
							failures[i] = fmt.Errorf("search returned %d results", len(found.Results))
							return
						}
						for _, hit := range found.Results {
							if hit.ID < first || (hit.ID-first)%100 < 10 {
								failures[i] = fmt.Errorf("unexpected search result %d", hit.ID)
								return
							}
						}
					}
					results[i] = append(results[i], sample{kind, begin, elapsed})
					if round+1 < rounds {
						time.Sleep(max(0, 250*time.Millisecond-time.Since(begin)))
					}
				}
			})
		}
		begin := time.Now()
		close(start)
		wg.Wait()
		if backupErr != nil {
			t.Fatal(backupErr)
		}
		if online {
			t.Logf("online backup completed in %v", completed.Sub(begin).Round(time.Millisecond))
		}
		times := map[string][]time.Duration{}
		for i, rows := range results {
			if failures[i] != nil {
				t.Fatal(i, failures[i])
			}
			for _, r := range rows {
				if !online || r.start.Before(completed) {
					times[r.kind] = append(times[r.kind], r.elapsed)
				}
			}
		}
		p95 := map[string]time.Duration{}
		for _, kind := range []string{"read", "search", "save"} {
			values := times[kind]
			if len(values) == 0 {
				t.Fatal("no samples", kind)
			}
			slices.Sort(values)
			p95[kind] = values[int(math.Ceil(float64(len(values))*.95))-1]
			t.Logf("%s %s n=%d median=%v p95=%v max=%v", name, kind, len(values), values[len(values)/2].Round(time.Microsecond), p95[kind].Round(time.Microsecond), values[len(values)-1].Round(time.Microsecond))
		}
		return p95
	}
	measure("warm-up", 3, false)
	baseline := measure("baseline", 40, false)
	backup := measure("during backup", 40, true)
	measure("after backup", 40, false)
	t.Logf("save p95 change %+.1f%%", 100*(float64(backup["save"])/float64(baseline["save"])-1))
}
