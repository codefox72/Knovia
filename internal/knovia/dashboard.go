package knovia

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// A row identifies the business object, not a delivery. In particular two
// identical task labels have independent cycles and a resubmission has a new
// round. Only the detail endpoints return drafts, notes and approval forms.
type dashboardItem struct {
	Kind        string `json:"kind"`
	ID          int64  `json:"id"`
	SpaceID     int64  `json:"spaceId"`
	Title       string `json:"title"`
	PageID      int64  `json:"pageId,omitempty"`
	RoundID     int64  `json:"roundId,omitempty"`
	Status      string `json:"status,omitempty"`
	Text        string `json:"text,omitempty"`
	Block       string `json:"block,omitempty"`
	Due         string `json:"due,omitempty"`
	Feedback    bool   `json:"feedback,omitempty"`
	CanCheck    bool   `json:"canCheck,omitempty"`
	CanFeedback bool   `json:"canFeedback,omitempty"`
	Review      bool   `json:"review,omitempty"`
	Revision    int64  `json:"revision,omitempty"`
	Epoch       *int64 `json:"epoch,omitempty"`
}

type dashboardSpace struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type personalDashboard struct {
	Items     []dashboardItem  `json:"items"`
	Count     int              `json:"count"`
	Initiated []dashboardItem  `json:"initiated"`
	Spaces    []dashboardSpace `json:"spaces"`
	Unread    []notification   `json:"unread"`
	Today     string           `json:"today"`
}

// Derive badges from the same authorized objects as the workbench. Never
// include the inbox, initiated items, document text or applicant identities.
type dashboardSummary struct {
	Count           int           `json:"count"`
	Applications    map[int64]int `json:"applications"`
	Signups         int           `json:"signups"`
	Deletions       int           `json:"deletions"`
	Templates       int           `json:"templates"`
	BackupFailure   bool          `json:"backupFailure,omitempty"`
	ProviderFailure bool          `json:"providerFailure,omitempty"`
	WebhookFailure  bool          `json:"webhookFailure,omitempty"`
}

func (d *personalDashboard) summary(tx *sql.Tx, u User) (dashboardSummary, error) {
	result := dashboardSummary{Count: len(d.Items), Applications: map[int64]int{}}
	for _, item := range d.Items {
		switch item.Kind {
		case "apply":
			result.Applications[item.SpaceID]++
		case "signupApproval":
			result.Signups++
		case "spaceDeletion":
			result.Deletions++
		case "templateSubmission":
			result.Templates++
		}
	}
	if !u.Admin {
		return result, nil
	}
	// Connection incident records are cleared on recovery. Reading a
	// notification must not resolve a failure or change the pending count.
	err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM backup_schedule WHERE enabled AND failures>0),
		EXISTS(SELECT 1 FROM identity_provider_failures WHERE repeated),
		EXISTS(SELECT 1 FROM activity_alerts WHERE user_id=? AND space_id=0 AND kind IN ('mattermostFailure','groupHookFailure'))`, u.ID).
		Scan(&result.BackupFailure, &result.ProviderFailure, &result.WebhookFailure)
	return result, err
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request, u User) error {
	if ids, ok := r.URL.Query()["userId"]; ok && (len(ids) != 1 || ids[0] != strconv.FormatInt(u.ID, 10)) {
		return sql.ErrNoRows
	}
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyAccountSession(tx, r, u.ID, u.Admin); err != nil {
		return err
	}
	now := time.Now()
	out := personalDashboard{Items: []dashboardItem{}, Initiated: []dashboardItem{}, Spaces: []dashboardSpace{}, Today: now.Format(time.DateOnly)}
	if err = out.reviews(tx, u); err != nil {
		return err
	}
	tasks, err := assignedTasks(tx, u)
	if err != nil {
		return err
	}
	for _, task := range tasks {
		if !task.CanCheck && !task.CanFeedback {
			continue
		}
		out.Items = append(out.Items, dashboardItem{Kind: "task", ID: task.cycle, Title: task.Title, PageID: task.PageID, SpaceID: task.SpaceID,
			Block: task.Block, Text: task.Text, Due: task.Due, Feedback: task.Feedback, CanFeedback: task.CanFeedback, CanCheck: task.CanCheck, Review: task.Review, Revision: task.Revision, Epoch: &task.Epoch})
	}
	if err = out.maintenance(tx, u, now.Unix()); err != nil {
		return err
	}
	for _, load := range []func(*sql.Tx, User) error{out.access, out.invitations, out.requests} {
		if err = load(tx, u); err != nil {
			return err
		}
	}
	if r.URL.Query().Get("summary") == "1" {
		summary, err := out.summary(tx, u)
		if err != nil {
			return err
		}
		if err = tx.Commit(); err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "private, no-store")
		write(w, 200, summary)
		return nil
	}
	if err = out.spaces(tx, u); err != nil {
		return err
	}
	out.Count = len(out.Items)

	// Follow the same bounded, authorized inbox as the bell. Historical
	// space updates survive leaving a space in the inbox. Don't bring those
	// old names back into the dashboard or use them to populate its picker.
	ids := make([]int64, len(out.Spaces))
	for i, space := range out.Spaces {
		ids[i] = space.ID
	}
	spaces, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	out.Unread, err = queryNotifications(r.Context(), tx, u, true, false, 100, ` WHERE
	((space=0 AND kind NOT IN ('spaceUpdate','spaceTrashed','spacePurged','spaceDeletionCancelled'))
	OR space IN (SELECT value FROM json_each(?4)))
	AND (kind<>'shareInvite' OR request IN (SELECT id FROM external_shares WHERE space_id IN (SELECT value FROM json_each(?4))))
	ORDER BY created DESC,id DESC,kind`, string(spaces))
	if err != nil {
		return err
	}
	for i, a := range out.Unread {
		if a.Kind == "shareInvite" {
			if err = tx.QueryRow("SELECT space_id FROM external_shares WHERE id=?", a.Request).Scan(&out.Unread[i].Space); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	write(w, 200, out)
	return nil
}

// Only current memberships and spaces of independently visible invitations,
// applications and deletion requests can provide filter labels.
func (d *personalDashboard) spaces(tx *sql.Tx, u User) error {
	rows, err := tx.Query(`SELECT s.id,s.name FROM active_spaces s JOIN space_memberships m ON m.space_id=s.id
	WHERE m.user_id=? AND NOT EXISTS(SELECT 1 FROM space_bans b WHERE b.space_id=s.id AND b.user_id=m.user_id)
	ORDER BY s.name,s.id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	seen := map[int64]bool{}
	for rows.Next() {
		var sp dashboardSpace
		if err = rows.Scan(&sp.ID, &sp.Name); err != nil {
			return err
		}
		d.Spaces = append(d.Spaces, sp)
		seen[sp.ID] = true
	}
	for _, items := range [][]dashboardItem{d.Items, d.Initiated} {
		for _, item := range items {
			switch item.Kind {
			case "invite", "apply", "spaceDeletion":
				if !seen[item.SpaceID] {
					d.Spaces = append(d.Spaces, dashboardSpace{item.SpaceID, item.Title})
					seen[item.SpaceID] = true
				}
			}
		}
	}
	return rows.Err()
}

const actionablePage = taskActive + ` AND EXISTS(SELECT 1 FROM active_managers WHERE space_id=p.space_id)`

func (d *personalDashboard) reviews(tx *sql.Tx, u User) error {
	rows, err := tx.Query(`SELECT p.id,p.space_id,p.title,d.id,d.author_id,coalesce(d.initiator_id,d.author_id),d.state,coalesce(r.id,0),
	coalesce(r.state,''),coalesce(v.decision,''),b.id IS NOT NULL,coalesce(b.request_id,0)
	FROM page_review_drafts d JOIN pages p ON p.id=d.page_id JOIN page_review_settings s ON s.page_id=p.id
	LEFT JOIN page_review_rounds r ON r.id=(SELECT id FROM page_review_rounds WHERE draft_id=d.id ORDER BY id DESC LIMIT 1)
	LEFT JOIN page_review_round_votes v ON v.round_id=r.id AND v.user_id=?1
	LEFT JOIN activity_alerts b ON b.id=(SELECT id FROM activity_alerts WHERE kind='reviewBlocked'
		AND draft_id=d.id AND user_id=?1 ORDER BY id DESC LIMIT 1)
	WHERE d.abandoned_at IS NULL AND d.state<>'published' AND `+actionablePage+`
	AND (d.author_id=?1 OR d.initiator_id=?1 OR v.user_id IS NOT NULL OR b.id IS NOT NULL)
	ORDER BY d.updated DESC,d.id DESC`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item dashboardItem
		var draft reviewDraft
		var round, vote string
		var blocked bool
		var request int64
		if err = rows.Scan(&item.PageID, &item.SpaceID, &item.Title, &item.ID, &draft.AuthorID, &draft.InitiatorID, &draft.State, &item.RoundID, &round, &vote, &blocked, &request); err != nil {
			return err
		}
		_, p, err := currentReviewUser(tx, item.PageID, u.ID)
		if err == nil {
			err = requireReviewContent(tx, p, u.ID)
		}
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		draft.ID, draft.PageID = item.ID, item.PageID
		role, err := pageReviewRole(tx, u, draft)
		if err != nil {
			return err
		}
		item.Status = draft.State
		switch {
		case blocked && reviewActivityVisible(tx, u, notification{Kind: "reviewBlocked", Page: p.ID, Draft: item.ID, Request: request}):
			item.Kind = "reviewBlocked"
		case draft.State == "pending" && round == "pending" && p.Writable && role.pendingVote && !role.author && !role.contributor:
			item.Kind = "review"
		case role.author && draft.State == "draft" && (round == "returned" || draft.InitiatorID != u.ID):
			item.Kind = "revision"
			if round == "returned" {
				item.Status = "returned"
			}
		case draft.InitiatorID == u.ID || draft.State == "pending" && vote == "approved":
			item.Kind = "draft"
			if vote == "approved" {
				item.Status = "approved"
			}
			d.Initiated = append(d.Initiated, item)
			continue
		default:
			continue
		}
		d.Items = append(d.Items, item)
	}
	return rows.Err()
}

func (d *personalDashboard) maintenance(tx *sql.Tx, u User, now int64) error {
	rows, err := tx.Query(`SELECT p.id,p.space_id,p.title,o.revision FROM page_owners o JOIN pages p ON p.id=o.page_id
	WHERE o.enabled=1 AND (o.owner_id=?1 OR p.space_id IN (SELECT space_id FROM active_managers WHERE user_id=?1))
	AND `+actionablePage+` ORDER BY o.due_at=0,o.due_at,p.id`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item dashboardItem
		if err = rows.Scan(&item.PageID, &item.SpaceID, &item.Title, &item.Revision); err != nil {
			return err
		}
		v, err := readVerification(tx, Page{ID: item.PageID, Space: item.SpaceID}, u.ID, now)
		if err != nil {
			return err
		}
		if v.Status == "handover" {
			if !canManagePagePermissions(tx, u, item.SpaceID) {
				continue
			}
		} else if v.OwnerID != u.ID || v.Status == "off" || v.Status == "valid" {
			continue
		}
		item.Kind, item.ID, item.Status = "verification", item.PageID, v.Status
		d.Items = append(d.Items, item)
	}
	if err = rows.Err(); err != nil {
		return err
	}

	feedback, err := tx.Query(`SELECT f.id,p.id,p.space_id,f.status FROM page_feedback f JOIN pages p ON p.id=f.page_id AND p.space_id=f.space_id
	WHERE f.status IN ('pending','processing') AND (f.handler=?1 OR (f.handler=0 AND p.space_id IN (SELECT space_id FROM active_managers WHERE user_id=?1)))
	AND `+actionablePage+` ORDER BY f.id DESC`, u.ID)
	if err != nil {
		return err
	}
	defer feedback.Close()
	checked := map[int64]Page{}
	for feedback.Next() {
		item := dashboardItem{Kind: "feedback"}
		if err = feedback.Scan(&item.ID, &item.PageID, &item.SpaceID, &item.Status); err != nil {
			return err
		}
		p, ok := checked[item.PageID]
		if !ok {
			p, err = feedbackWorkPage(tx, u, item.PageID, item.SpaceID)
			if err == sql.ErrNoRows {
				continue
			}
			if err != nil {
				return err
			}
			checked[item.PageID] = p
		}
		item.Title = p.Title
		d.Items = append(d.Items, item)
	}
	return feedback.Err()
}

func (d *personalDashboard) access(tx *sql.Tx, u User) error {
	rows, err := tx.Query(accessItemSQL+` AND r.status='pending' AND r.expires_at>unixepoch()
	AND (r.requester=?1 AND r.operation='edit' OR r.space_id IN (SELECT space_id FROM active_managers WHERE user_id=?1))
	AND EXISTS(SELECT 1 FROM active_managers WHERE space_id=p.space_id)
	AND (r.operation='read' OR p.id NOT IN (SELECT page_id FROM page_archives))
	ORDER BY r.created DESC,r.id DESC`, u.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var a pageAccessItem
		if err = a.scan(rows); err != nil {
			return err
		}
		if err = a.project(tx, u); err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		item := dashboardItem{Kind: "pageAccessRequest", ID: a.ID, PageID: a.Page, SpaceID: a.Space, Title: a.Title, Text: a.Name, Status: a.Operation}
		if a.CanHandle {
			d.Items = append(d.Items, item)
		} else {
			d.Initiated = append(d.Initiated, item)
		}
	}
	return rows.Err()
}

func (d *personalDashboard) invitations(tx *sql.Tx, u User) error {
	shares, err := listShares(tx, `WHERE x.id IN (SELECT share_id FROM share_page_consents WHERE author_id=? AND state='pending')
	ORDER BY x.created DESC,x.id DESC`, u.ID)
	if err != nil {
		return err
	}
	for _, share := range shares {
		view, err := readShareInvitation(tx, share, u, false)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return err
		}
		if slices.ContainsFunc(view.Pages, func(p shareInvitationPage) bool { return p.State == "pending" && !p.Unreadable }) {
			d.Items = append(d.Items, dashboardItem{Kind: "shareInvite", ID: view.ShareID, SpaceID: share.space, Title: view.Title, Text: view.Sharer, RoundID: view.InvitationID})
		}
	}
	return nil
}

func (d *personalDashboard) requests(tx *sql.Tx, u User) error {
	rows, err := tx.Query(`SELECT x.kind,x.id,s.id,s.name,a.name,x.kind='apply' AND x.user_id=?1
	FROM space_requests x JOIN active_spaces s ON s.id=x.space_id JOIN users a ON a.id=x.actor
	WHERE (x.user_id=?1 OR (x.kind='apply' AND x.space_id IN (SELECT space_id FROM active_managers WHERE user_id=?1)))
	AND NOT EXISTS(SELECT 1 FROM space_bans WHERE space_id=s.id AND user_id IN (?1,x.user_id))
	AND x.user_id NOT IN (SELECT user_id FROM suspended_users)
	AND EXISTS(SELECT 1 FROM active_managers WHERE space_id=s.id)
	AND (x.kind='manager')=EXISTS(SELECT 1 FROM space_memberships WHERE space_id=s.id AND user_id=x.user_id)
	UNION ALL SELECT 'spaceDeletion',r.id,s.id,s.name,a.name,0 FROM space_deletion_requests r
	JOIN active_spaces s ON s.id=r.space_id JOIN users a ON a.id=r.requested_by WHERE ?2 AND r.requested_by<>?1
	UNION ALL SELECT 'signupApproval',id,0,name,'',0 FROM pending_signups WHERE ?2
	UNION ALL SELECT 'templateSubmission',id,0,name,'',0 FROM template_submissions WHERE ?2 AND status='pending'
	ORDER BY 1,2 DESC`, u.ID, u.Admin)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var item dashboardItem
		var mine bool
		if err = rows.Scan(&item.Kind, &item.ID, &item.SpaceID, &item.Title, &item.Text, &mine); err != nil {
			return err
		}
		if mine {
			d.Initiated = append(d.Initiated, item)
		} else {
			d.Items = append(d.Items, item)
		}
	}
	return rows.Err()
}
