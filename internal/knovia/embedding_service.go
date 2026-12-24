package knovia

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed embeddings.sql
var embeddingSchema string

type embeddingLimits struct {
	Calls  int   `json:"calls"`
	Tokens int64 `json:"tokens"`
}
type embeddingOptions struct {
	Background embeddingLimits `json:"background"`
	Default    embeddingLimits `json:"default"`
	Batch      int             `json:"batch"`
}
type embeddingConfig struct {
	embeddingOptions
	Dimensions int  `json:"dimensions"`
	Reports    bool `json:"reports"`
}
type embeddingService struct {
	confirmations sync.Map
	model         *answerModel
	conn          connectionConfig
	embeddingConfig
}

func (s *Server) loadEmbeddings() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Earlier installations only created a row after approval. Preserve those
	// grants while keeping every new space off until explicitly approved.
	var legacy bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('embedding_spaces'))
 AND NOT EXISTS(SELECT 1 FROM pragma_table_info('embedding_spaces') WHERE name='enabled')`).Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		if _, err = tx.Exec(`ALTER TABLE embedding_spaces ADD COLUMN enabled INTEGER NOT NULL DEFAULT 0;
 UPDATE embedding_spaces SET enabled=1`); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(embeddingSchema); err != nil {
		return err
	}
	// Older spaces only recorded the files in the approved snapshot. Never
	// infer a preference from files that became eligible after approval.
	var hasFilesOption bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('embedding_spaces') WHERE name='include_files')`).Scan(&hasFilesOption); err != nil {
		return err
	}
	if !hasFilesOption {
		if _, err = tx.Exec(`ALTER TABLE embedding_spaces ADD COLUMN include_files INTEGER NOT NULL DEFAULT 0;
 UPDATE embedding_spaces SET include_files=1 WHERE space_id IN (SELECT space_id FROM embedding_jobs WHERE file!='')`); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	var ref string
	err = s.db.QueryRow("SELECT ref FROM managed_connections WHERE kind='embeddings' AND key='workspace'").Scan(&ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	c, err := s.readConnection("embeddings", "workspace", ref)
	if err != nil || c.Answers == nil || c.Index == nil || c.Index.Batch < 1 || c.Index.Batch > 32 || c.Index.Dimensions < 1 || c.Answers.normalizeModelPath("/embeddings") != nil {
		return connectionStorageError
	}
	m, err := c.Answers.buildModel(c.Secret, "/embeddings")
	if err != nil || m == nil {
		return connectionStorageError
	}
	s.embeddings.Store(&embeddingService{model: m, conn: c, embeddingConfig: *c.Index})
	return nil
}

var errEmbedding = problem{400, "向量服务未返回有效的向量，请检查 Embeddings 接口、模型、密钥和代理"}
var errEmbeddingQuota = errors.New("embedding budget exhausted")

// Pack unit vectors as little-endian float32. Keep provider indices, never
// assume the response is in input order, and refuse partial or malformed batches.
func (m *answerModel) embed(ctx context.Context, input []string, dim int, check func(context.Context) error) ([][]byte, answerUsage, error) {
	var usage answerUsage
	body, _ := json.Marshal(map[string]any{"model": m.model, "input": input, "encoding_format": "float"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, usage, errEmbedding
	}
	req.Header.Set("Content-Type", "application/json")
	if m.external == nil && m.trustedTransport == nil && check != nil {
		if err = check(ctx); err != nil {
			return nil, usage, err
		}
		check = nil
	}
	resp, finish, err := m.send(req, check)
	if err != nil {
		return nil, usage, errEmbedding
	}
	defer finish()
	if resp.StatusCode != 200 {
		return nil, usage, errEmbedding
	}
	const maxReply = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReply+1))
	var reply struct {
		Data []struct {
			Index     *int
			Embedding []json.Number
		}
		Usage json.RawMessage
	}
	if err != nil || len(raw) > maxReply || json.Unmarshal(raw, &reply) != nil {
		return nil, usage, errEmbedding
	}
	usage = reportedUsage(reply.Usage)
	if len(reply.Data) != len(input) {
		return nil, usage, errEmbedding
	}
	out := make([][]byte, len(input))
	for _, row := range reply.Data {
		if dim == 0 {
			dim = len(row.Embedding)
		}
		if row.Index == nil || *row.Index < 0 || *row.Index >= len(out) || out[*row.Index] != nil || dim < 1 || dim > 8192 || len(row.Embedding) != dim {
			return nil, usage, errEmbedding
		}
		var norm float64
		data := make([]byte, 4*dim)
		for i, x := range row.Embedding {
			f, err := x.Float64()
			if err != nil || math.IsNaN(f) || math.Abs(f) > math.MaxFloat32 {
				return nil, usage, errEmbedding
			}
			f = float64(float32(f))
			norm += f * f
			binary.LittleEndian.PutUint32(data[i*4:], math.Float32bits(float32(f)))
		}
		if norm == 0 {
			return nil, usage, errEmbedding
		}
		for i := 0; i < len(data); i += 4 {
			f := math.Float32frombits(binary.LittleEndian.Uint32(data[i:]))
			binary.LittleEndian.PutUint32(data[i:], math.Float32bits(float32(float64(f)/math.Sqrt(norm))))
		}
		out[*row.Index] = data
	}
	return out, usage, nil
}

func (v *embeddingService) settings() answerSettingsView {
	if v == nil {
		return connectionView(connectionConfig{}, answerSettingsView{answerSettings: answerSettings{Mode: "off"}})
	}
	return connectionView(v.conn, answerSettingsView{HasSecret: v.conn.Secret != "", Tested: true, SupportsTokens: v.Reports})
}
func (v *embeddingService) current(q reader) bool {
	var ref string
	if q.QueryRow("SELECT coalesce((SELECT ref FROM managed_connections WHERE kind='embeddings' AND key='workspace'),'')").Scan(&ref) != nil {
		return false
	}
	return v == nil && ref == "" || v != nil && ref == v.conn.ref
}

type embeddingMeter struct {
	embeddingLimits
	Used     int   `json:"used"`
	Consumed int64 `json:"consumed"`
	Reported int   `json:"reported"`
}

func (m embeddingMeter) full(tokens bool) bool {
	return m.Calls > 0 && m.Used >= m.Calls || tokens && m.Tokens > 0 && m.Consumed >= m.Tokens
}
func embeddingUsage(q reader, space int64, bg bool, limits embeddingLimits) (embeddingMeter, error) {
	m := embeddingMeter{embeddingLimits: limits}
	err := q.QueryRow(`SELECT coalesce(sum(calls),0),coalesce(sum(tokens),0),coalesce(sum(reported),0)
 FROM embedding_usage WHERE day=date('now') AND space_id=?1 AND (?2=0 OR background=1)`, space, bg).Scan(&m.Used, &m.Consumed, &m.Reported)
	return m, err
}
func (v *embeddingService) meter(q reader, space int64) (embeddingMeter, bool, error) {
	l := v.Default
	err := q.QueryRow("SELECT calls,tokens FROM embedding_limits WHERE space_id=?", space).Scan(&l.Calls, &l.Tokens)
	inherit := errors.Is(err, sql.ErrNoRows)
	if err != nil && !inherit {
		return embeddingMeter{}, false, err
	}
	m, err := embeddingUsage(q, space, false, l)
	return m, inherit, err
}
func (v *embeddingService) total(q reader) (embeddingMeter, error) {
	return embeddingUsage(q, 0, false, embeddingLimits{v.model.dailyCalls, v.model.dailyTokens})
}
func (v *embeddingService) budget(q reader, space int64, bg bool) (string, error) {
	total, err := v.total(q)
	if err != nil {
		return "", err
	}
	if total.full(v.Reports) {
		return "workspace", nil
	}
	m, _, err := v.meter(q, space)
	if err != nil {
		return "", err
	}
	if m.full(v.Reports) {
		return "space", nil
	}
	if bg {
		b, err := embeddingUsage(q, 0, true, v.Background)
		if err != nil {
			return "", err
		}
		if b.full(v.Reports) {
			return "background", nil
		}
	}
	return "", nil
}

// A single inference lane serializes reservations with token reconciliation.
// Row zero tracks physical calls. Each participating space also records
// one call, splitting the reported tokens across spaces in stable ID order.
func (s *Server) embeddingCall(ctx context.Context, v *embeddingService, spaces []int64, bg bool, input []string, guard func(*sql.Tx) error) ([][]byte, error) {
	select {
	case s.embeddingGate <- struct{}{}:
		defer func() { <-s.embeddingGate }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	var day string
	meters := append([]int64{0}, spaces...)
	check := func(ctx context.Context) error {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if !v.current(tx) {
			return changedConnection
		}
		if err = guard(tx); err != nil {
			return err
		}
		if day == "" {
			for _, space := range spaces {
				reason, err := v.budget(tx, space, bg)
				if err != nil {
					return err
				}
				if reason != "" {
					return errEmbeddingQuota
				}
			}
			if err = tx.QueryRow("SELECT date('now')").Scan(&day); err != nil {
				return err
			}
			for _, space := range meters {
				_, err = tx.Exec(`INSERT INTO embedding_usage(day,space_id,background,calls) VALUES(?,?,?,1)
 ON CONFLICT(day,space_id,background) DO UPDATE SET calls=calls+1`, day, space, bg)
				if err != nil {
					return err
				}
			}
		}
		return tx.Commit()
	}
	if err := check(ctx); err != nil {
		return nil, err
	}
	vectors, u, err := v.model.embed(ctx, input, v.Dimensions, check)
	if u.Reported != 0 {
		tx, e := s.db.Begin()
		if e != nil {
			return nil, e
		}
		defer tx.Rollback()
		for i, space := range meters {
			tokens := u.Total
			if space != 0 {
				n := int64(len(spaces))
				tokens = u.Total / n
				if int64(i-1) < u.Total%n {
					tokens++
				}
			}
			if _, e := tx.Exec("UPDATE embedding_usage SET tokens=tokens+?,reported=reported+1 WHERE day=? AND space_id=? AND background=?", tokens, day, space, bg); e != nil {
				return nil, e
			}
		}
		if e = tx.Commit(); e != nil {
			return nil, e
		}
	}
	return vectors, err
}

func (s *Server) embeddingSettings(w http.ResponseWriter, r *http.Request, user User) error {
	tx, err := s.readers.BeginTx(r.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, user, 0); err != nil {
		return err
	}
	v := s.embeddings.Load()
	if !v.current(tx) {
		return changedConnection
	}
	data := struct {
		answerSettingsView
		embeddingConfig
		Total      embeddingMeter   `json:"total"`
		IndexUsage embeddingMeter   `json:"indexUsage"`
		Spaces     []map[string]any `json:"spaces"`
	}{answerSettingsView: v.settings()}
	if v != nil {
		data.embeddingConfig = v.embeddingConfig
		if data.Total, err = v.total(tx); err != nil {
			return err
		}
		if data.IndexUsage, err = embeddingUsage(tx, 0, true, v.Background); err != nil {
			return err
		}
		rows, err := tx.Query(`SELECT a.id,a.name,coalesce(e.enabled,0)
 FROM active_spaces a LEFT JOIN embedding_spaces e ON e.space_id=a.id ORDER BY a.name,a.id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var name string
			var enabled bool
			if err = rows.Scan(&id, &name, &enabled); err != nil {
				return err
			}
			m, inherited, err := v.meter(tx, id)
			if err != nil {
				return err
			}
			data.Spaces = append(data.Spaces, map[string]any{"id": id, "name": name, "meter": m, "inherited": inherited, "enabled": enabled})
		}
		if err = rows.Err(); err != nil {
			return err
		}
	}
	write(w, 200, data)
	return nil
}

func (s *Server) manageEmbeddings(w http.ResponseWriter, r *http.Request, user User) error {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" {
		return s.embeddingSettings(w, r, user)
	}
	var in struct {
		modelUpdate
		embeddingOptions
		Approve bool `json:"approve"`
	}
	if err := readMattermost(w, r, &in); err != nil {
		return err
	}
	tx, err := s.identityPassword(w, r, user, in.Password, true)
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	previous := s.embeddings.Load()
	view := previous.settings()
	if in.Revision != view.Revision {
		return changedConnection
	}
	var c connectionConfig
	if previous != nil {
		c = previous.conn
	}
	if in.TokenLimit != nil {
		in.DailyTokens = *in.TokenLimit
	}
	list := strings.HasSuffix(r.URL.Path, "/models")
	if list {
		in.Model = "discovery"
		in.TimeoutSeconds = 10
	}
	if err = in.normalizeModelPath("/embeddings"); err != nil {
		return err
	}
	if err = in.prepare(view, c); err != nil {
		return err
	}
	m, err := in.buildModel(in.Secret, "/embeddings")
	if err != nil {
		return err
	}
	var next *embeddingService
	var replaceIndex bool
	if m != nil {
		if list {
			return listAnswerModels(w, r, m)
		}
		if in.Batch == 0 {
			in.Batch = 8
		}
		if in.Batch < 1 || in.Batch > 32 {
			return problem{400, "每批片段数应为 1 至 32"}
		}
		for _, l := range []embeddingLimits{in.Background, in.Default} {
			if err = validateWorkspaceLimits(l.Calls, l.Tokens); err != nil {
				return err
			}
		}
		vec, usage, err := m.embed(r.Context(), []string{"Knovia", "Connection test"}, 0, nil)
		if err != nil {
			return err
		}
		cfg := embeddingConfig{in.embeddingOptions, len(vec[0]) / 4, usage.Reported > 0}
		if r.Method == "POST" {
			write(w, 200, cfg)
			return nil
		}
		if !cfg.Reports && (in.DailyTokens > 0 || in.Default.Tokens > 0 || in.Background.Tokens > 0) {
			return problem{400, "当前模型未返回 token 用量，只能限制调用次数"}
		}
		// An enabled connection has already been approved. Reuse that approval
		// only while the same model and index can keep the existing space grants.
		replaceIndex = previous == nil || previous.model.identity() != m.identity() || previous.Dimensions != cfg.Dimensions
		if replaceIndex && !in.Approve {
			return problem{http.StatusPreconditionRequired, "请确认向量服务的数据处理范围"}
		}
		next = &embeddingService{model: m, conn: connectionConfig{Kind: "embeddings", Key: "workspace", ref: rand.Text(), Answers: &in.answerSettings, Secret: in.Secret, Index: &cfg}, embeddingConfig: cfg}
	} else if r.Method == "POST" {
		return invalidAnswerSettings
	}
	s.embeddingMu.Lock()
	defer s.embeddingMu.Unlock()
	tx, err = s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, user, 0); err != nil {
		return err
	}
	if !previous.current(tx) {
		return changedConnection
	}
	if next == nil {
		_, err = tx.Exec("DELETE FROM managed_connections WHERE kind='embeddings' AND key='workspace'")
	} else {
		if replaceIndex {
			if _, err = tx.Exec("DELETE FROM embedding_spaces"); err != nil {
				return err
			}
		}
		_, err = tx.Exec(`INSERT INTO managed_connections(kind,key,ref) VALUES('embeddings','workspace',?) ON CONFLICT(kind,key) DO UPDATE SET ref=excluded.ref`, next.conn.ref)
	}
	if err != nil {
		return err
	}
	if err = recordAuditAction(tx, user.ID, 0, "embeddings.settings", in.auditMode()); err != nil {
		return err
	}
	if next != nil {
		if err = s.saveConnectionFile(next.conn); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		if next != nil {
			_ = os.Remove(filepath.Join(s.connectionDir(), next.conn.ref))
		}
		return err
	}
	s.embeddings.Store(next)
	if previous != nil {
		_ = os.Remove(filepath.Join(s.connectionDir(), c.ref))
	}
	s.wakeEmbeddings()
	return s.embeddingSettings(w, r, user)
}

func (s *Server) embeddingLimit(w http.ResponseWriter, r *http.Request, u User) error {
	if !u.Admin {
		return problem{403, "需要管理员权限"}
	}
	var in struct {
		Space    int64
		Revision string
		Inherit  bool
		embeddingLimits
	}
	if err := readMattermost(w, r, &in); err != nil {
		return err
	}
	if in.Space <= 0 {
		return sql.ErrNoRows
	}
	if err := validateWorkspaceLimits(in.Calls, in.Tokens); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = verifyManagementScope(tx, r, u, 0); err != nil {
		return err
	}
	v := s.embeddings.Load()
	if v == nil || v.settings().Revision != in.Revision || !v.current(tx) {
		return changedConnection
	}
	var one int
	if err := tx.QueryRow("SELECT 1 FROM active_spaces WHERE id=?", in.Space).Scan(&one); err != nil {
		return err
	}
	if !v.Reports && in.Tokens > 0 && !in.Inherit {
		return problem{400, "当前模型未返回 token 用量，只能限制调用次数"}
	}
	if in.Inherit {
		_, err = tx.Exec("DELETE FROM embedding_limits WHERE space_id=?", in.Space)
	} else {
		// Editing calls while token reporting is unavailable must not erase a saved cap.
		if !v.Reports {
			prior, _, err := v.meter(tx, in.Space)
			if err != nil {
				return err
			}
			in.Tokens = prior.Tokens
		}
		_, err = tx.Exec("INSERT OR REPLACE INTO embedding_limits(space_id,calls,tokens) VALUES(?,?,?)", in.Space, in.Calls, in.Tokens)
	}
	if err != nil {
		return err
	}
	if err = recordAuditAction(tx, u.ID, in.Space, "embeddings.limits", "calls,tokens"); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.wakeEmbeddings()
	return s.embeddingSettings(w, r, u)
}
