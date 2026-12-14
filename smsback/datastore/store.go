package datastore

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"smsback/jsontypes"

	_ "modernc.org/sqlite" // 触发注册
)

type DataStore struct {
	db *sql.DB
}

const (
	memoryDb     = ":memory:"
	DefaultLimit = 50
	MaxLimit     = 500
	MaxExport    = 50000
)

func Open(dbPath string) (*DataStore, error) {
	if dbPath != memoryDb && !strings.HasPrefix(dbPath, "file:") {
		dir := filepath.Dir(dbPath)
		if dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("making db dir %s: %w", dir, err)
			}
		}
	}

	const driverSqlite = "sqlite"
	db, err := sql.Open(driverSqlite, dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	db.SetMaxOpenConns(1)
	if err := initializeDb(db, dbPath == memoryDb); err != nil {
		_ = db.Close()
		return nil, err
	}
	return &DataStore{db: db}, nil
}

func initializeDb(db *sql.DB, isMemory bool) error {
	if !isMemory {
		_, _ = db.Exec(`PRAGMA journal_mode=WAL;`)
	}
	_, _ = db.Exec(`PRAGMA busy_timeout=5000;`)

	stmts := []string{
		`CREATE TABLE IF NOT EXISTS sms (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			direction INTEGER NOT NULL,
			content TEXT NOT NULL,
			time INTEGER NOT NULL,
			peer TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_sms_time ON sms(time DESC, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_sms_peer_time ON sms(peer, time DESC, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_sms_direction_time ON sms(direction, time DESC, id DESC);`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("init db: %w", err)
		}
	}
	return nil
}

func (d *DataStore) Close() error {
	return d.db.Close()
}

func scanSMS(scan func(dest ...any) error) (sms SMS, err error) {
	var (
		direction int
		timestamp int64
		peer      string
	)
	if err := scan(&sms.ID, &direction, &sms.Content, &timestamp, &peer); err != nil {
		return SMS{}, err
	}
	sms.Peer = jsontypes.PhoneNumber(peer)
	sms.Direction = ParseDirection(direction)
	sms.Time = jsontypes.Time(time.Unix(timestamp, 0).UTC())
	return sms, nil
}

func scanSMSRows(rows *sql.Rows) ([]SMS, error) {
	var items []SMS
	for rows.Next() {
		sms, err := scanSMS(rows.Scan)
		if err != nil {
			return nil, fmt.Errorf("scanning sms row: %w", err)
		}
		items = append(items, sms)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating sms rows: %w", err)
	}
	return items, nil
}

// Insert validates and inserts a new SMS, returning the stored record with its generated ID.
func (d *DataStore) Insert(ctx context.Context, sms SMS) (SMS, error) {
	if err := sms.Validate(); err != nil {
		return SMS{}, fmt.Errorf("validate sms: %w", err)
	}
	direction := sms.Direction.ToInt()
	timestamp := time.Time(sms.Time).UTC().Unix()
	res, err := d.db.ExecContext(
		ctx,
		`INSERT INTO sms (direction, content, time, peer) VALUES (?, ?, ?, ?)`,
		direction, sms.Content, timestamp, string(sms.Peer),
	)
	if err != nil {
		return SMS{}, err
	}
	id, err := res.LastInsertId()
	if err == nil {
		sms.ID = int(id)
	}
	return sms, nil
}

func (d *DataStore) Delete(ctx context.Context, id int) error {
	result, err := d.db.ExecContext(ctx, `DELETE FROM sms WHERE id = ?`, id)
	if err != nil {
		return err
	}
	n, _ := result.RowsAffected()
	if n == 0 {
		return ErrNothingDelete
	}
	return nil
}

func (d *DataStore) DeleteBatch(ctx context.Context, ids []int) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	query := "DELETE FROM sms WHERE id IN (" + strings.Join(placeholders, ",") + ")"
	res, err := d.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	return n, nil
}

func coerceLimit(limit uint64, maxLimit int64) int64 {
	v := cmp.Or(int64(limit), int64(DefaultLimit))
	if v < 0 || v > maxLimit {
		return maxLimit
	}
	return v
}

var searchReplacer = strings.NewReplacer(
	`\`, `\\`,
	`%`, `\%`,
	`_`, `\_`,
)

func escapeLike(term string) string {
	return "%" + searchReplacer.Replace(term) + "%"
}

// parseSearchTerms tokenizes a search string without regex.
// Supports whitespace-separated AND terms, "quoted phrases", and -excluded terms.
func parseSearchTerms(raw string) (includes []string, excludes []string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
			i++
		}
		if i >= len(s) {
			break
		}
		exclude := false
		if s[i] == '-' && i+1 < len(s) && s[i+1] != ' ' && s[i+1] != '\t' {
			exclude = true
			i++
		}
		var token string
		if s[i] == '"' {
			i++
			start := i
			for i < len(s) && s[i] != '"' {
				i++
			}
			token = s[start:i]
			if i < len(s) && s[i] == '"' {
				i++
			}
		} else {
			start := i
			for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != '\n' && s[i] != '\r' {
				i++
			}
			token = s[start:i]
		}
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		if exclude {
			excludes = append(excludes, token)
		} else {
			includes = append(includes, token)
		}
	}
	return includes, excludes
}

type QueryOptions struct {
	Query     string
	Exclude   string
	Scope     string // "all" (default), "content", "peer"
	Direction *Direction
	Peer      string
	PeerExact bool
	TimeFrom  *int64
	TimeTo    *int64
	SortBy    string // "time" (default), "id", "peer", "length"
	SortOrder string // "desc" (default), "asc"
	Limit     uint64
	Offset    uint64
}

type QueryResult struct {
	Items  []SMS `json:"items"`
	Total  int64 `json:"total"`
	Limit  int64 `json:"limit"`
	Offset int64 `json:"offset"`
}

func buildWhereClause(opts QueryOptions) (string, []any) {
	var clauses []string
	var args []any

	if opts.Direction != nil {
		clauses = append(clauses, "direction = ?")
		args = append(args, opts.Direction.ToInt())
	}

	if peer := strings.TrimSpace(opts.Peer); peer != "" {
		if opts.PeerExact {
			norm, err := jsontypes.NormalizePeer(peer)
			if err == nil && norm != peer {
				clauses = append(clauses, "(peer = ? OR peer = ?)")
				args = append(args, norm, peer)
			} else {
				clauses = append(clauses, "peer = ?")
				args = append(args, cmp.Or(norm, peer))
			}
		} else {
			clauses = append(clauses, `LOWER(peer) LIKE LOWER(?) ESCAPE '\'`)
			args = append(args, escapeLike(peer))
		}
	}

	if opts.TimeFrom != nil {
		clauses = append(clauses, "time >= ?")
		args = append(args, *opts.TimeFrom)
	}
	if opts.TimeTo != nil {
		clauses = append(clauses, "time <= ?")
		args = append(args, *opts.TimeTo)
	}

	scope := strings.ToLower(strings.TrimSpace(opts.Scope))
	includes, inlineExcludes := parseSearchTerms(opts.Query)
	extraExcludes, extraNeg := parseSearchTerms(opts.Exclude)
	allExcludes := make([]string, 0, len(inlineExcludes)+len(extraExcludes)+len(extraNeg))
	allExcludes = append(allExcludes, inlineExcludes...)
	allExcludes = append(allExcludes, extraExcludes...)
	allExcludes = append(allExcludes, extraNeg...)

	for _, term := range includes {
		pat := escapeLike(term)
		switch scope {
		case "content":
			clauses = append(clauses, `LOWER(content) LIKE LOWER(?) ESCAPE '\'`)
			args = append(args, pat)
		case "peer":
			clauses = append(clauses, `LOWER(peer) LIKE LOWER(?) ESCAPE '\'`)
			args = append(args, pat)
		default:
			clauses = append(clauses, `(LOWER(content) LIKE LOWER(?) ESCAPE '\' OR LOWER(peer) LIKE LOWER(?) ESCAPE '\')`)
			args = append(args, pat, pat)
		}
	}

	for _, term := range allExcludes {
		pat := escapeLike(term)
		switch scope {
		case "peer":
			clauses = append(clauses, `LOWER(peer) NOT LIKE LOWER(?) ESCAPE '\'`)
			args = append(args, pat)
		default:
			clauses = append(clauses, `LOWER(content) NOT LIKE LOWER(?) ESCAPE '\'`)
			args = append(args, pat)
		}
	}

	if len(clauses) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

func buildOrderClause(sortBy, sortOrder string) string {
	dir := "DESC"
	if strings.EqualFold(strings.TrimSpace(sortOrder), "asc") {
		dir = "ASC"
	}
	switch strings.ToLower(strings.TrimSpace(sortBy)) {
	case "id":
		return " ORDER BY id " + dir
	case "peer":
		return " ORDER BY peer " + dir + ", time DESC, id DESC"
	case "length":
		return " ORDER BY LENGTH(content) " + dir + ", time DESC, id DESC"
	default:
		return " ORDER BY time " + dir + ", id " + dir
	}
}

func (d *DataStore) Query(ctx context.Context, opts QueryOptions) (QueryResult, error) {
	return d.queryWithMax(ctx, opts, MaxLimit)
}

func (d *DataStore) QueryForExport(ctx context.Context, opts QueryOptions) (QueryResult, error) {
	if opts.Limit == 0 {
		opts.Limit = MaxExport
	}
	return d.queryWithMax(ctx, opts, MaxExport)
}

func (d *DataStore) queryWithMax(ctx context.Context, opts QueryOptions, maxLimit int64) (QueryResult, error) {
	where, args := buildWhereClause(opts)

	var total int64
	if err := d.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sms"+where, args...).Scan(&total); err != nil {
		return QueryResult{}, fmt.Errorf("count sms: %w", err)
	}

	limit := coerceLimit(opts.Limit, maxLimit)
	offset := int64(opts.Offset)
	if offset < 0 {
		offset = 0
	}

	order := buildOrderClause(opts.SortBy, opts.SortOrder)
	selectArgs := make([]any, 0, len(args)+2)
	selectArgs = append(selectArgs, args...)
	selectArgs = append(selectArgs, limit, offset)

	rows, err := d.db.QueryContext(
		ctx,
		"SELECT id, direction, content, time, peer FROM sms"+where+order+" LIMIT ? OFFSET ?",
		selectArgs...,
	)
	if err != nil {
		return QueryResult{}, fmt.Errorf("query sms: %w", err)
	}
	defer rows.Close()

	items, err := scanSMSRows(rows)
	if err != nil {
		return QueryResult{}, err
	}
	return QueryResult{
		Items:  items,
		Total:  total,
		Limit:  limit,
		Offset: offset,
	}, nil
}

func (d *DataStore) ListConversations(ctx context.Context, search string, direction *Direction) ([]ConversationSummary, error) {
	var clauses []string
	var args []any

	if direction != nil {
		clauses = append(clauses, "direction = ?")
		args = append(args, direction.ToInt())
	}

	includes, excludes := parseSearchTerms(search)
	for _, term := range includes {
		pat := escapeLike(term)
		clauses = append(clauses, `(LOWER(peer) LIKE LOWER(?) ESCAPE '\' OR LOWER(content) LIKE LOWER(?) ESCAPE '\')`)
		args = append(args, pat, pat)
	}
	for _, term := range excludes {
		pat := escapeLike(term)
		clauses = append(clauses, `LOWER(content) NOT LIKE LOWER(?) ESCAPE '\'`)
		args = append(args, pat)
	}

	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}

	query := `
	WITH filtered AS (
		SELECT id, direction, content, time, peer FROM sms` + where + `
	),
	ranked AS (
		SELECT
			id, direction, content, time, peer,
			ROW_NUMBER() OVER (PARTITION BY peer ORDER BY time DESC, id DESC) AS rn
		FROM filtered
	),
	agg AS (
		SELECT
			peer,
			COUNT(*) AS total_count,
			SUM(CASE WHEN direction = 0 THEN 1 ELSE 0 END) AS receive_count,
			SUM(CASE WHEN direction = 1 THEN 1 ELSE 0 END) AS send_count
		FROM filtered
		GROUP BY peer
	)
	SELECT
		r.peer, r.id, r.direction, r.time, r.content,
		a.total_count, a.receive_count, a.send_count
	FROM ranked r
	JOIN agg a ON a.peer = r.peer
	WHERE r.rn = 1
	ORDER BY r.time DESC, r.id DESC;`

	rows, err := d.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("list conversations: %w", err)
	}
	defer rows.Close()

	convs := make([]ConversationSummary, 0)
	for rows.Next() {
		var (
			c         ConversationSummary
			peer      string
			dir       int
			timestamp int64
		)
		if err := rows.Scan(
			&peer, &c.LastID, &dir, &timestamp, &c.LastContent,
			&c.TotalCount, &c.ReceiveCount, &c.SendCount,
		); err != nil {
			return nil, fmt.Errorf("scan conversation: %w", err)
		}
		c.Peer = jsontypes.PhoneNumber(peer)
		c.LastDirection = ParseDirection(dir)
		c.LastTime = jsontypes.Time(time.Unix(timestamp, 0).UTC())
		convs = append(convs, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate conversations: %w", err)
	}
	return convs, nil
}

func (d *DataStore) Stats(ctx context.Context) (Stats, error) {
	var st Stats
	err := d.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN direction = 0 THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN direction = 1 THEN 1 ELSE 0 END), 0),
			COUNT(DISTINCT peer)
		FROM sms;
	`).Scan(&st.Total, &st.Received, &st.Sent, &st.Peers)
	if err != nil {
		return Stats{}, fmt.Errorf("query stats: %w", err)
	}
	return st, nil
}

// Search searches SMS content with proper LIKE escaping and wildcard matching.
func (d *DataStore) Search(ctx context.Context, query string, limit uint64) ([]SMS, error) {
	res, err := d.Query(ctx, QueryOptions{
		Query:     query,
		Scope:     "content",
		SortBy:    "time",
		SortOrder: "desc",
		Limit:     limit,
	})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

func (d *DataStore) Latest(ctx context.Context, limit uint64, offset uint64) ([]SMS, error) {
	res, err := d.Query(ctx, QueryOptions{
		SortBy:    "id",
		SortOrder: "desc",
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}

func (d *DataStore) LatestByPeer(ctx context.Context, peer string, limit uint64, offset uint64) ([]SMS, error) {
	if strings.TrimSpace(peer) == "" {
		return nil, errors.New("missing peer")
	}
	res, err := d.Query(ctx, QueryOptions{
		Peer:      peer,
		PeerExact: true,
		SortBy:    "time",
		SortOrder: "desc",
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		return nil, err
	}
	return res.Items, nil
}
