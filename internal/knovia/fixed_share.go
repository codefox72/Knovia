package knovia

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"time"
)

type fixedChange struct {
	shareChange
	Versions     map[int64]int64
	Confirmation string
}

type fixedVersion struct {
	ID       int64  `json:"id"`
	Revision int64  `json:"revision"`
	Name     string `json:"name"`
}

type fixedCandidate struct {
	publicChapter
	Versions []fixedVersion `json:"versions,omitempty"`
}

type fixedPreview struct {
	PolicyBlocked bool             `json:"policyBlocked,omitempty"`
	Share         *shareRecord     `json:"share"`
	Candidates    []fixedCandidate `json:"candidates,omitempty"`
	Chapters      []fixedEntry     `json:"chapters,omitempty"`
	Bytes         int64            `json:"bytes"`
	Ready         bool             `json:"ready"`
	Confirmation  string           `json:"confirmation,omitempty"`
	ServerTime    int64            `json:"serverTimeMs"`
}

var staleDelivery = problem{409, "交付清单、版本或授权已变化，请重新核对"}

// Traverse through shareable parents only. A selected descendant must include
// every ancestor. No draft table, hidden ancestor or unselected branch is used.
func (item shareRecord) fixedSelection(q reader, in fixedChange) ([]fixedCandidate, []fixedEntry, error) {
	choosing := in.Action == "prepare"
	selected := map[int64]bool{item.PageID: true}
	for _, id := range in.Pages {
		if id <= 0 || selected[id] {
			return nil, nil, staleDelivery
		}
		selected[id] = true
	}
	for page, id := range in.Versions {
		if !selected[page] || id <= 0 {
			return nil, nil, staleDelivery
		}
	}
	ids, err := json.Marshal(in.Pages)
	if err != nil {
		return nil, nil, err
	}
	rows, err := q.Query(`WITH RECURSIVE tree(id,parent,depth) AS (
 SELECT ?1,0,0 UNION ALL SELECT p.id,t.id,t.depth+1 FROM tree t JOIN pages p ON p.parent_id=t.id
 WHERE p.space_id=?2 AND p.deleted=0 AND (NOT ?3 OR p.id IN (SELECT value FROM json_each(?4))))
 SELECT t.id,t.parent,p.title,c.creator_id,p.epoch,d.version,p.revision
 FROM tree t JOIN pages p ON p.id=t.id JOIN page_creation c ON c.page_id=t.id JOIN page_documents d ON d.page_id=t.id
 ORDER BY t.depth,p.sort,t.id`, item.PageID, item.space, choosing, string(ids))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var candidates []fixedCandidate
	var entries []fixedEntry
	visible := map[int64]bool{0: true}
	for rows.Next() {
		var p fixedEntry
		if err := rows.Scan(&p.ID, &p.Parent, &p.Title, &p.author, &p.epoch, &p.version, &p.Revision); err != nil {
			return nil, nil, err
		}
		if !visible[p.Parent] {
			continue
		}
		ops, _, err := memberAbilities(q, User{ID: item.CreatorID}, p.ID, item.space)
		if err != nil {
			return nil, nil, err
		}
		if !ops.Has("share") {
			continue
		}
		p.HistoryID = in.Versions[p.ID]
		p.Named = p.HistoryID != 0
		if p.author != item.CreatorID {
			right := "read"
			if p.Named {
				right = "history"
			}
			if !allowed(q, User{ID: p.author}, p.ID, item.space, right) {
				continue
			}
		}
		visible[p.ID] = true
		if choosing {
			if p.Named {
				if !ops.Has("history") {
					return nil, nil, sql.ErrNoRows
				}
				err = q.QueryRow(`SELECT h.title,h.revision,d.version FROM history h JOIN history_documents d ON d.history_id=h.id
 JOIN history_labels l ON l.history_id=h.id AND l.page_id=h.page_id AND l.name<>'' WHERE h.id=? AND h.page_id=?`, p.HistoryID, p.ID).Scan(&p.Title, &p.Revision, &p.version)
				if err != nil {
					return nil, nil, err
				}
			}
			p.present = true
			entries = append(entries, p)
		} else {
			c := fixedCandidate{publicChapter: p.publicChapter}
			if ops.Has("history") && (p.author == item.CreatorID || allowed(q, User{ID: p.author}, p.ID, item.space, "history")) {
				versions, err := q.Query(`SELECT h.id,h.revision,l.name FROM history_labels l JOIN history h ON h.id=l.history_id AND h.page_id=l.page_id
 WHERE l.page_id=? AND l.name<>'' ORDER BY h.id DESC`, p.ID)
				if err != nil {
					return nil, nil, err
				}
				for versions.Next() {
					var v fixedVersion
					if err = versions.Scan(&v.ID, &v.Revision, &v.Name); err != nil {
						versions.Close()
						return nil, nil, err
					}
					c.Versions = append(c.Versions, v)
				}
				versions.Close()
				if err = versions.Err(); err != nil {
					return nil, nil, err
				}
			}
			candidates = append(candidates, c)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	if !visible[item.PageID] || choosing && len(entries) != len(selected) {
		return nil, nil, sql.ErrNoRows
	}
	return candidates, entries, nil
}

// Load immutable documents and inspect referenced resources before taking
// SQLite's writer. A new write snapshot checks every page and file pointer.
type fixedResources struct {
	version string
	size    int64
	refs    []string
	lengths map[string]int64
}

// A replacement pointer marks a pending snapshot superseded by a newer
// published version. Keep the changed chapter actionable without exposing
// its historical resources to a creator who no longer has history access.
func (p fixedEntry) canInspectResources() bool {
	return p.present && (p.currentVersion == "" || p.CanHistory)
}

func (s *Server) inspectFixed(entries []fixedEntry) map[int64]fixedResources {
	resources := make(map[int64]fixedResources, len(entries))
	for _, p := range entries {
		if !p.canInspectResources() {
			continue
		}
		doc, err := s.loadDocument(p.ID, p.version)
		if err != nil {
			continue
		}
		size, err := s.documentSize(p.ID, p.version)
		if err != nil {
			continue
		}
		r := fixedResources{version: p.version, size: size, refs: attachmentIDs(doc.HTML), lengths: map[string]int64{}}
		for _, id := range r.refs {
			if !documentVersion.MatchString(id) {
				continue
			}
			if info, err := os.Lstat(filepath.Join(s.uploads, id)); err == nil && info.Mode().IsRegular() {
				r.lengths[id] = info.Size()
			}
		}
		resources[p.ID] = r
	}
	return resources
}

func (s *Server) previewFixed(q reader, item shareRecord, policy sharePolicy, resources map[int64]fixedResources) (fixedPreview, error) {
	managed := item.forManager(q, User{ID: item.CreatorID})
	out := fixedPreview{Share: &managed, Ready: item.Prepared && !managed.Paused}
	if item.Prepared && policy.validate(item.ExpiresAt, item.PasswordProtected) != nil {
		out.PolicyBlocked = true
		out.Ready = false
	}
	entries, err := item.fixedEntries(q, false)
	if err != nil {
		return out, err
	}
	if len(entries) == 0 || entries[0].ID != item.PageID {
		return out, staleDelivery
	}
	downloads := map[int64]bool{}
	for _, p := range entries {
		if p.canInspectResources() {
			downloads[p.ID] = p.download
		}
	}
	seen := map[string]bool{}
	mac := hmac.New(sha256.New, s.visitorKey)
	enc := json.NewEncoder(mac)
	if err = enc.Encode([]any{"fixed", s.restoreGeneration, item.ID, item.CreatorID, item.space, item.PageID, item.AccessGeneration, item.ExpiresAt, item.PasswordProtected, policy}); err != nil {
		return out, err
	}
	for _, p := range entries {
		if !p.present {
			out.Ready = false
			continue
		}
		r, ok := resources[p.ID]
		if !p.canInspectResources() || !ok || r.version != p.version || !p.intact {
			p.State = "missing"
		} else {
			out.Bytes += r.size
			for _, id := range r.refs {
				var file fixedFile
				file.id = id
				err = q.QueryRow("SELECT page_id,name,mime FROM files WHERE id=?", id).Scan(&file.owner, &file.Name, &file.mime)
				if err != nil && err != sql.ErrNoRows {
					return out, err
				}
				size, present := r.lengths[id]
				if err != nil || !present || !downloads[file.owner] || !slices.Contains(resources[file.owner].refs, id) {
					p.State = "missing"
					continue
				}
				file.Bytes = size
				if !seen[id] {
					out.Bytes += size
					seen[id] = true
				}
				p.Files = append(p.Files, file)
				if err = enc.Encode([]any{id, file.owner, file.mime}); err != nil {
					return out, err
				}
			}
		}
		if item.Prepared && !p.current && p.intact {
			p.State = "changed"
		}
		if p.State != "approved" {
			out.Ready = false
		}
		if err = enc.Encode([]any{p, p.version, p.author, p.epoch, p.currentVersion}); err != nil {
			return out, err
		}
		out.Chapters = append(out.Chapters, p)
	}
	out.Confirmation = hex.EncodeToString(mac.Sum(nil))
	return out, nil
}

func (s *Server) prepareFixed(tx *sql.Tx, u User, item shareRecord, entries []fixedEntry, in fixedChange, policy sharePolicy) (shareRecord, error) {
	deadline, err := in.deadline()
	if err != nil {
		return item, err
	}
	if _, err = in.checkCurrent(tx, item.PageID, u.ID, deadline, policy); err != nil {
		return item, err
	}
	if deadline != nil {
		item.ExpiresAt = *deadline
	}
	hash := in.nextHash
	if hash == nil {
		hash = []byte{}
	}
	err = tx.QueryRow(`INSERT INTO external_shares(page_id,space_id,user_id,descendants,selected_only,expires_at,password_hash)
 VALUES(?,?,?,?,1,?,?) RETURNING id`, item.PageID, item.space, u.ID, len(entries) > 1, item.ExpiresAt, hash).Scan(&item.ID)
	if err != nil {
		return item, err
	}
	if _, err = tx.Exec("INSERT INTO fixed_shares VALUES(?,1)", item.ID); err != nil {
		return item, err
	}
	// The deadline starts at preparation. Publication must preserve any
	// reminder (and mail) already issued for that same deadline.
	if err = planShareReminder(tx, item.ID, item.ExpiresAt); err != nil {
		return item, err
	}
	request := rand.Text()
	if err = s.pinFixedEntries(tx, u, item, entries, false, request); err != nil {
		return item, err
	}
	if err = item.auditSummary(tx, u.ID, "share.prepare", "versions,expiresAt,passwordProtected", request); err != nil {
		return item, err
	}
	if len(hash) > 0 {
		if err = item.auditSummary(tx, u.ID, "share.password", "passwordProtected", request); err != nil {
			return item, err
		}
	}
	return scanShare(tx.QueryRow(selectShare+"WHERE x.id=?", item.ID))
}

// Replacing a default snapshot removes the consent for that version only.
// Named versions and all unchanged chapters keep their original grants.
func (s *Server) pinFixedEntries(tx *sql.Tx, u User, item shareRecord, entries []fixedEntry, refreshing bool, request string) error {
	var invitations []shareCandidate
	var ids []int64
	var err error
	for i, p := range entries {
		if refreshing {
			if p.current || p.Named || !p.present || !p.intact {
				continue
			}
			i = p.position
			if _, err = tx.Exec("DELETE FROM fixed_share_pages WHERE share_id=? AND page_id=?", item.ID, p.ID); err != nil {
				return err
			}
			if _, err = tx.Exec("DELETE FROM share_page_consents WHERE share_id=? AND page_id=?", item.ID, p.ID); err != nil {
				return err
			}
		}
		if !p.Named {
			page, err := s.live(tx, u, p.ID, false)
			if err != nil {
				return err
			}
			p.version, p.epoch = page.document, page.Epoch
			if err = s.pinHistorySnapshot(tx, page, u.ID); err != nil {
				return err
			}
			if err = tx.QueryRow("SELECT ("+officialHistoryID+") FROM pages WHERE id=?", p.ID).Scan(&p.HistoryID); err != nil {
				return err
			}
		}
		if _, err = tx.Exec("INSERT INTO fixed_share_pages VALUES(?,?,?,?,?,?,?,?,?)", item.ID, p.ID, p.Parent, i, p.author, p.HistoryID, p.version, p.epoch, p.Named); err != nil {
			return err
		}
		decision := "prepared"
		if refreshing {
			decision = "refreshed"
		}
		if err = item.auditPage(tx, u.ID, p.ID, p.HistoryID, decision, request); err != nil {
			return err
		}
		if _, err = tx.Exec("INSERT INTO history_holds VALUES(?,'fixed',?)", p.HistoryID, item.ID); err != nil {
			return err
		}
		if p.author != u.ID {
			invitations = append(invitations, shareCandidate{ID: p.ID, State: "available", authorID: p.author})
			ids = append(ids, p.ID)
		}
	}
	if err = requestShareConsents(tx, item.ID, invitations, ids); err != nil {
		return err
	}
	return nil
}

func (item shareRecord) publishFixed(tx *sql.Tx, chapters []fixedEntry) error {
	request := rand.Text()
	var pages []int64
	for _, p := range chapters {
		if err := item.auditPage(tx, item.CreatorID, p.ID, p.HistoryID, "published", request); err != nil {
			return err
		}
		pages = append(pages, p.ID)
		for _, file := range p.Files {
			if _, err := tx.Exec("INSERT INTO fixed_share_files VALUES(?,?,?,?,?,?)", item.ID, p.ID, file.id, file.owner, file.Name, file.mime); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec("UPDATE fixed_shares SET prepared=0 WHERE share_id=?", item.ID); err != nil {
		return err
	}
	if err := item.auditSummary(tx, item.CreatorID, "share.publish", "versions,files", request); err != nil {
		return err
	}
	item.Prepared = false
	return item.notifyPublished(tx, pages)
}

// Read once to stage immutable resources and again inside the write transaction
// to reject replaced links, changed selections and stale browser sessions.
func (s *Server) fixedInput(tx *sql.Tx, r *http.Request, u User, in fixedChange) (shareRecord, []fixedEntry, []fixedCandidate, error) {
	var item shareRecord
	if err := verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return item, nil, nil, err
	}
	page, err := s.live(tx, u, pageID(r), false)
	if err != nil {
		return item, nil, nil, err
	}
	can, err := canCreateShare(tx, page.ID, u.ID)
	if err != nil {
		return item, nil, nil, err
	}
	if !can {
		return item, nil, nil, problem{403, "站外分享未开启或你没有分享权限"}
	}
	item, err = scanShare(tx.QueryRow(selectShare+"WHERE x.page_id=? AND x.user_id=?", page.ID, u.ID))
	if err == sql.ErrNoRows {
		if in.ID != nil || in.Action != "" && in.Action != "prepare" {
			return item, nil, nil, staleDelivery
		}
		item = shareRecord{PageID: page.ID, CreatorID: u.ID, space: page.Space}
		candidates, entries, err := item.fixedSelection(tx, in)
		return item, entries, candidates, err
	}
	if err != nil {
		return item, nil, nil, err
	}
	if !item.Fixed || in.Action == "prepare" || in.Action != "" && (!item.Prepared || in.ID == nil || *in.ID != item.ID) || shareDeadlinePassed(item.ExpiresAt) {
		return item, nil, nil, staleDelivery
	}
	entries, err := item.fixedEntries(tx, false)
	return item, entries, nil, err
}

func (s *Server) fixedDelivery(w http.ResponseWriter, r *http.Request, u User) error {
	started := time.Now().UnixMilli()
	var in fixedChange
	if r.Method == http.MethodPost {
		if err := read(w, r, &in); err != nil {
			return err
		}
		if in.Descendants != nil || in.AutoNewChildren != nil || in.ReplaceExpired {
			return staleDelivery
		}
		switch in.Action {
		case "prepare":
			if err := in.prepare(s, r, u); err != nil {
				return err
			}
		case "remove", "refresh", "publish":
			if len(in.Versions) > 0 || in.PasswordAction != "" || in.ExpiresAt != nil || in.ExpiresInDays != nil || (in.Action != "remove" && len(in.Pages) > 0) {
				return staleDelivery
			}
		default:
			return staleDelivery
		}
	}
	s.documentWrites.RLock()
	defer s.documentWrites.RUnlock()
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	item, entries, candidates, err := s.fixedInput(tx, r, u, in)
	tx.Rollback()
	if err != nil {
		return err
	}
	if in.Action == "" && item.ID == 0 {
		write(w, 200, fixedPreview{Candidates: candidates, ServerTime: started})
		return nil
	}
	resources := s.inspectFixed(entries)
	var replacements map[int64]fixedResources
	if in.Action == "refresh" {
		var changed []fixedEntry
		for _, p := range entries {
			if p.currentVersion != "" && p.present && p.intact {
				p.version, p.currentVersion = p.currentVersion, ""
				changed = append(changed, p)
			}
		}
		if len(changed) == 0 {
			return staleDelivery
		}
		replacements = s.inspectFixed(changed)
	}
	db := s.db
	if in.Action == "" {
		db = s.readers
	}
	tx, err = db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	fresh, current, _, err := s.fixedInput(tx, r, u, in)
	if err != nil {
		return err
	}
	if fresh.ID != item.ID || fresh.space != item.space || len(entries) != len(current) {
		return staleDelivery
	}
	for i, p := range current {
		old := entries[i]
		if p.currentVersion != old.currentVersion || p.CurrentRevision != old.CurrentRevision || p.ID != old.ID || p.version != old.version || p.epoch != old.epoch || p.author != old.author || p.Parent != old.Parent || p.Revision != old.Revision || p.Title != old.Title {
			return staleDelivery
		}
	}
	item = fresh
	policy, err := readSharePolicy(tx, item.space)
	if err != nil {
		return err
	}
	if in.ExpectedPolicyRevision != nil && *in.ExpectedPolicyRevision != policy.Revision {
		return staleDelivery
	}
	if in.Action == "prepare" {
		item, err = s.prepareFixed(tx, u, item, current, in, policy)
		if err != nil {
			return err
		}
	}
	out, err := s.previewFixed(tx, item, policy, resources)
	if err != nil {
		return err
	}
	if in.Action == "remove" || in.Action == "publish" || in.Action == "refresh" {
		if !hmac.Equal([]byte(in.Confirmation), []byte(out.Confirmation)) {
			return staleDelivery
		}
		if in.Action != "remove" {
			if err = policy.validate(item.ExpiresAt, item.PasswordProtected); err != nil {
				return err
			}
		}
		switch in.Action {
		case "refresh":
			request := rand.Text()
			if err = s.pinFixedEntries(tx, u, item, current, true, request); err != nil {
				return err
			}
			if err = item.auditSummary(tx, u.ID, "share.refresh", "versions", request); err != nil {
				return err
			}
			for id, resource := range replacements {
				resources[id] = resource
			}
			out, err = s.previewFixed(tx, item, policy, resources)
			if err != nil {
				return err
			}
		case "publish":
			if !out.Ready {
				return staleDelivery
			}
			if err = item.publishFixed(tx, out.Chapters); err != nil {
				return err
			}
			out.Share.Prepared = false
			out.Share.Token = item.Token
			out.Ready = false
		case "remove":
			if len(in.Pages) == 0 {
				return staleDelivery
			}
			for _, id := range in.Pages {
				if id == item.PageID || !slices.ContainsFunc(out.Chapters, func(p fixedEntry) bool { return p.ID == id }) {
					return staleDelivery
				}
			}
			request := rand.Text()
			removed := make(map[int64]bool)
			for _, id := range in.Pages {
				removed[id] = true
			}
			// Entries are ordered parent first, including nested removed branches.
			for _, p := range current {
				if removed[p.ID] || removed[p.Parent] {
					removed[p.ID] = true
					if err = item.auditPage(tx, u.ID, p.ID, p.HistoryID, "removed", request); err != nil {
						return err
					}
				}
			}
			if err = item.removeFixedBranches(tx, in.Pages); err != nil {
				return err
			}
			if err = item.auditSummary(tx, u.ID, "share.remove", "versions", request); err != nil {
				return err
			}
			out, err = s.previewFixed(tx, item, policy, resources)
			if err != nil {
				return err
			}
		}
	}
	out.ServerTime = started
	if shareDeadlinePassed(item.ExpiresAt) {
		return problem{409, shareExpired}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	write(w, 200, out)
	return nil
}
