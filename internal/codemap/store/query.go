//go:build !wasip1

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/cfmleditor/clif/internal/codemap"
	"github.com/cfmleditor/clif/internal/conv"
)

type sqlQuerier interface {
	Query(query string, args ...any) (*sql.Rows, error)
}

var likeEscapeReplacer = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

const symbolCols = `id, kind, name, file, line, access, component, entry, reachable, utility, island, in_degree, out_degree`

// nodeCols is symbolCols qualified by the nodes table's alias, spelled out so
// the queries built from it are constants. TestNodeColsQualifySymbolCols holds
// the two together.
const nodeCols = `n.id, n.kind, n.name, n.file, n.line, n.access, n.component, n.entry, n.reachable, n.utility, n.island, n.in_degree, n.out_degree`

func scanSymbols(rows *sql.Rows) ([]Symbol, error) {
	defer func() { _ = rows.Close() }()

	var out []Symbol

	for rows.Next() {
		var (
			s                     Symbol
			entry, reach, ln, uti int
			access, component     sql.NullString
		)

		err := rows.Scan(&s.ID, &s.Kind, &s.Name, &s.File, &ln, &access, &component,
			&entry, &reach, &uti, &s.Island, &s.InDegree, &s.OutDegree)
		if err != nil {
			return nil, fmt.Errorf("scanning symbol: %w", err)
		}

		s.Line = conv.Uint32(ln)
		s.Access = access.String
		s.Component = component.String
		s.Entry = entry != 0
		s.Reachable = reach != 0
		s.Utility = uti != 0
		out = append(out, s)
	}

	return out, rows.Err()
}

const (
	// maxQueryLimit bounds every store query result set so an MCP client passing
	// a huge limit cannot force unbounded memory/JSON allocation.
	maxQueryLimit = 1000
	// maxImpactVisited bounds reverse-BFS expansion in Impact so high-fan-in
	// core utilities do not materialize tens of thousands of nodes into RAM.
	maxImpactVisited = 5000
)

func clampLimit(limit, def int) int {
	if limit <= 0 {
		return def
	}

	if limit > maxQueryLimit {
		return maxQueryLimit
	}

	return limit
}

// SearchSymbols finds nodes matching the options.
//
// A blank query lists by the other filters, which is what makes "every unreachable
// function under packages/acme" a single call rather than a fetch-everything-then-
// filter. The text match goes through the FTS5 trigram index when there is a
// query, and falls back to the plain table when there is not.
func (s *Store) SearchSymbols(opts *SearchOptions) ([]Symbol, error) {
	limit := clampLimit(opts.Limit, 50)

	var (
		where []string
		args  []any
	)

	from := "nodes n"

	switch q := strings.TrimSpace(opts.Query); {
	case q == "":
	case utf8.RuneCountInString(q) < 3:
		// The trigram index holds nothing shorter than three characters.
		where = append(where, "(instr(n.name_lower, ?) > 0 OR instr(lower(n.file), ?) > 0 OR instr(lower(n.component), ?) > 0)")

		low := strings.ToLower(q)
		args = append(args, low, low, low)
	default:
		// FTS5 treats a bare string as a query expression, where an unbalanced
		// quote or a bare AND is a syntax error rather than a search for that text.
		// Quoting makes the user's input a phrase, which is what they meant.
		from = "symbols s JOIN nodes n ON n.id = s.id"

		where = append(where, "symbols MATCH ?")
		args = append(args, `"`+strings.ReplaceAll(q, `"`, `""`)+`"`)
	}

	if opts.Kind != "" {
		where = append(where, "n.kind = ?")
		args = append(args, opts.Kind)
	}

	if opts.File != "" {
		// "_" is common in CFML file names, and a wildcard to LIKE.
		where = append(where, `n.file LIKE ? ESCAPE '\'`)
		args = append(args, likeEscapeReplacer.Replace(opts.File)+"%")
	}

	if opts.Island != nil {
		where = append(where, "n.island = ?")
		args = append(args, *opts.Island)
	}

	if opts.OnlyDead {
		where = append(where, "n.reachable = 0")
	}

	if opts.Uncalled {
		where = append(where, "n.in_degree = 0")
	}

	order := "n.in_degree DESC, n.id"
	if !opts.SortByFan {
		order = "n.name_lower, n.id"
	}

	// Every fragment concatenated here is a package constant: the column list, one
	// of two literal FROM clauses, conditions chosen by a switch over fixed
	// strings, and one of two literal ORDER BYs. Not one byte comes from the
	// caller — every value the caller supplies, including the search text, goes in
	// as a bound parameter below.
	query := "SELECT " + nodeCols + " FROM " + from
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ") //nolint:gosec // G202: fixed conditions; all values are bound
	}

	query += " ORDER BY " + order + " LIMIT ?"

	args = append(args, limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("searching symbols: %w", err)
	}

	return scanSymbols(rows)
}

// Node returns one symbol by id.
func (s *Store) Node(id string) (Symbol, error) {
	return nodeOn(s.db, id)
}

func nodeOn(q sqlQuerier, id string) (Symbol, error) {
	rows, err := q.Query("SELECT "+symbolCols+" FROM nodes WHERE id = ?", id)
	if err != nil {
		return Symbol{}, fmt.Errorf("reading node %s: %w", id, err)
	}

	found, err := scanSymbols(rows)
	if err != nil {
		return Symbol{}, err
	}

	if len(found) == 0 {
		return Symbol{}, fmt.Errorf("%w: node %q", ErrNotFound, id)
	}

	return found[0], nil
}

// NodeID is the id of the node a caller names: as stored, or in another letter
// case, or by a path as a person types it (codemap.TypedPath). A name the map
// does not have is ErrNotFound.
func (s *Store) NodeID(name string) (string, error) {
	file, fn, isFunc := strings.Cut(name, "::")

	id := file
	if root, err := s.Meta("root"); err == nil {
		id = codemap.TypedPath(root, file)
	}

	if isFunc {
		id += "::" + fn
	}

	var found string

	err := s.db.QueryRow(`SELECT id FROM nodes WHERE id IN (?, ?) LIMIT 1`, name, id).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		err = s.db.QueryRow(`SELECT id FROM nodes WHERE id = ? COLLATE NOCASE ORDER BY id LIMIT 1`, id).Scan(&found)
	}

	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", fmt.Errorf("%w: node %q", ErrNotFound, name)
	case err != nil:
		return "", fmt.Errorf("reading node %s: %w", name, err)
	}

	return found, nil
}

// Callers returns what depends on id; Callees what id depends on.
func (s *Store) Callers(id string, limit int) ([]Neighbour, error) {
	return s.neighbours(callersQuery, id, limit)
}

// Callees returns what id depends on.
func (s *Store) Callees(id string, limit int) ([]Neighbour, error) {
	return s.neighbours(calleesQuery, id, limit)
}

// callersQuery and calleesQuery differ only in which end of the edge is id.
const (
	callersQuery = `SELECT ` + nodeCols + `, e.kind, e.count, e.dynamic
	                FROM edges e JOIN nodes n ON n.id = e.from_id
	                WHERE e.to_id = ? AND e.kind != 'contains'
	                ORDER BY e.count DESC, n.id LIMIT ?`
	calleesQuery = `SELECT ` + nodeCols + `, e.kind, e.count, e.dynamic
	                FROM edges e JOIN nodes n ON n.id = e.to_id
	                WHERE e.from_id = ? AND e.kind != 'contains'
	                ORDER BY e.count DESC, n.id LIMIT ?`
)

func (s *Store) neighbours(query, id string, limit int) ([]Neighbour, error) {
	limit = clampLimit(limit, 200)

	rows, err := s.db.Query(query, id, limit)
	if err != nil {
		return nil, fmt.Errorf("reading neighbours of %s: %w", id, err)
	}

	defer func() { _ = rows.Close() }()

	var out []Neighbour

	for rows.Next() {
		var (
			n                      Neighbour
			entry, reach, dyn, uti int
			ln                     int
			access, component      sql.NullString
		)

		err := rows.Scan(&n.ID, &n.Kind, &n.Name, &n.File, &ln, &access, &component,
			&entry, &reach, &uti, &n.Island, &n.InDegree, &n.OutDegree,
			&n.EdgeKind, &n.Count, &dyn)
		if err != nil {
			return nil, fmt.Errorf("scanning neighbour: %w", err)
		}

		n.Line = conv.Uint32(ln)
		n.Access = access.String
		n.Component = component.String
		n.Entry = entry != 0
		n.Reachable = reach != 0
		n.Utility = uti != 0
		n.Dynamic = dyn != 0
		out = append(out, n)
	}

	return out, rows.Err()
}

// maxPathDepth bounds the hops Path follows, whatever it is asked for.
const maxPathDepth = 32

// Path returns the shortest dependency path from one node to another, or nil when
// there is none within maxDepth.
//
// Breadth-first in Go, one query per frontier level, rather than the recursive CTE
// this obviously wants to be. A CTE can express the walk but not a visited set
// shared across branches: SQLite can only stop a trail revisiting its own nodes,
// so every path to a node is explored separately and a search from a high-fanout
// node with no answer to find is exponential in the depth limit. A visited map
// makes the whole search O(V+E) no matter what it is asked, which matters because
// "is there any path" is asked most often about pairs that have none.
//
// Each level is one query over the frontier rather than one per node, so the
// number of round trips is the depth, not the number of nodes visited.
func (s *Store) Path(from, to string, maxDepth int) ([]Symbol, error) {
	if maxDepth <= 0 {
		maxDepth = 12
	}

	maxDepth = min(maxDepth, maxPathDepth)

	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("starting read transaction for path: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if from == to {
		sym, err := nodeOn(tx, from)
		if err != nil {
			return nil, err
		}

		return []Symbol{sym}, nil
	}

	came := map[string]string{from: ""}
	frontier := []string{from}

	for depth := 0; depth < maxDepth && len(frontier) > 0; depth++ {
		next, found, err := expandOn(tx, frontier, to, came)
		if err != nil {
			return nil, err
		}

		if found {
			return rebuildOn(tx, came, from, to)
		}

		frontier = next
	}

	return nil, nil
}

// sqlBatch bounds how many ids go into one query, so a frontier of tens of
// thousands is read in pieces and the search stops at the piece that finds the
// target rather than after reading every edge out of the frontier.
const sqlBatch = 400

// expandQuery takes the frontier as one JSON array, so the statement is the
// same whatever the batch size: one bound parameter rather than a run of
// placeholders spliced into the SQL.
const expandQuery = `SELECT from_id, to_id FROM edges
                     WHERE kind != 'contains' AND from_id IN (SELECT value FROM json_each(?))`

// expandOn reads every edge out of the frontier in batched queries, recording
// how each newly-seen node was reached. It stops as soon as the target appears.
func expandOn(q sqlQuerier, frontier []string, target string, came map[string]string) ([]string, bool, error) {
	var next []string

	for start := 0; start < len(frontier); start += sqlBatch {
		end := min(start+sqlBatch, len(frontier))
		batch := frontier[start:end]

		ids, err := json.Marshal(batch)
		if err != nil {
			return nil, false, fmt.Errorf("encoding path frontier: %w", err)
		}

		rows, err := q.Query(expandQuery, string(ids))
		if err != nil {
			return nil, false, fmt.Errorf("expanding path frontier: %w", err)
		}

		found, err := collectFrontier(rows, target, came, &next)
		if err != nil {
			return nil, false, err
		}

		if found {
			return nil, true, nil
		}
	}

	return next, false, nil
}

func collectFrontier(rows *sql.Rows, target string, came map[string]string, next *[]string) (bool, error) {
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var fromID, toID string
		if err := rows.Scan(&fromID, &toID); err != nil {
			return false, fmt.Errorf("scanning edge: %w", err)
		}

		if _, seen := came[toID]; seen {
			continue
		}

		came[toID] = fromID

		if toID == target {
			return true, rows.Err()
		}

		*next = append(*next, toID)
	}

	return false, rows.Err()
}

// rebuildOn walks the predecessor map backwards from the target and loads each hop.
func rebuildOn(q sqlQuerier, came map[string]string, from, to string) ([]Symbol, error) {
	var ids []string

	for id := to; id != ""; id = came[id] {
		ids = append(ids, id)

		if id == from {
			break
		}
	}

	slices.Reverse(ids)

	out := make([]Symbol, 0, len(ids))

	for _, id := range ids {
		sym, err := nodeOn(q, id)
		if err != nil {
			return nil, err
		}

		out = append(out, sym)
	}

	return out, nil
}

// Impact returns the transitive reverse-dependency blast radius of id up to
// maxDepth hops (default 4, capped at 10), using the same O(V+E) batched
// frontier BFS strategy as Path.
func (s *Store) Impact(id string, maxDepth, limit int) (*ImpactResult, error) {
	if maxDepth <= 0 {
		maxDepth = 4
	}

	if maxDepth > 10 {
		maxDepth = 10
	}

	limit = clampLimit(limit, 100)

	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("starting read transaction for impact: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	target, err := nodeOn(tx, id)
	if err != nil {
		return nil, err
	}

	type impactMeta struct {
		depth    int
		edgeKind string
		via      string
	}

	visited := map[string]impactMeta{id: {depth: 0}}
	frontier := []string{id}
	bfsCapped := false

	for depth := 1; depth <= maxDepth && len(frontier) > 0 && !bfsCapped; depth++ {
		var next []string

		for start := 0; start < len(frontier) && !bfsCapped; start += sqlBatch {
			end := min(start+sqlBatch, len(frontier))
			batch := frontier[start:end]

			ids, merr := json.Marshal(batch)
			if merr != nil {
				return nil, fmt.Errorf("encoding impact frontier: %w", merr)
			}

			rows, qerr := tx.Query(reverseExpandQuery, string(ids))
			if qerr != nil {
				return nil, fmt.Errorf("expanding impact frontier: %w", qerr)
			}

			capped, cerr := collectReverseFrontier(rows, depth, visited, &next, maxImpactVisited)
			if cerr != nil {
				return nil, cerr
			}

			if capped {
				bfsCapped = true
			}
		}

		frontier = next
	}

	delete(visited, id)

	allIDs := make([]string, 0, len(visited))
	for nid := range visited {
		allIDs = append(allIDs, nid)
	}

	syms, err := nodesByIDsOn(tx, allIDs)
	if err != nil {
		return nil, err
	}

	nodes := make([]ImpactNode, 0, len(syms))
	fileSet := make(map[string]struct{})
	entrySet := make(map[string]struct{})

	for i := range syms {
		sym := syms[i]
		meta := visited[sym.ID]

		if sym.File != "" {
			fileSet[sym.File] = struct{}{}
		}

		if sym.Entry {
			entrySet[sym.ID] = struct{}{}
		}

		nodes = append(nodes, ImpactNode{
			Symbol:   sym,
			Depth:    meta.depth,
			EdgeKind: meta.edgeKind,
			Via:      meta.via,
		})
	}

	slices.SortFunc(nodes, func(a, b ImpactNode) int {
		if a.Depth != b.Depth {
			return a.Depth - b.Depth
		}

		if a.InDegree != b.InDegree {
			return b.InDegree - a.InDegree
		}

		return strings.Compare(a.ID, b.ID)
	})

	affectedFiles := make([]string, 0, len(fileSet))
	for f := range fileSet {
		affectedFiles = append(affectedFiles, f)
	}

	slices.Sort(affectedFiles)

	entryPoints := make([]string, 0, len(entrySet))
	for e := range entrySet {
		entryPoints = append(entryPoints, e)
	}

	slices.Sort(entryPoints)

	total := len(nodes)
	truncated := bfsCapped || total > limit || len(affectedFiles) > limit || len(entryPoints) > limit

	if len(nodes) > limit {
		nodes = nodes[:limit]
	}

	if len(affectedFiles) > limit {
		affectedFiles = affectedFiles[:limit]
	}

	if len(entryPoints) > limit {
		entryPoints = entryPoints[:limit]
	}

	return &ImpactResult{
		Target:        target,
		MaxDepth:      maxDepth,
		Total:         total,
		Truncated:     truncated,
		AffectedFiles: affectedFiles,
		EntryPoints:   entryPoints,
		Nodes:         nodes,
	}, nil
}

const reverseExpandQuery = `SELECT from_id, to_id, kind FROM edges
                            WHERE kind != 'contains' AND to_id IN (SELECT value FROM json_each(?))`

func collectReverseFrontier[M ~struct {
	depth    int
	edgeKind string
	via      string
}](rows *sql.Rows, depth int, visited map[string]M, next *[]string, maxVisited int) (bool, error) {
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var fromID, toID, kind string
		if err := rows.Scan(&fromID, &toID, &kind); err != nil {
			return false, fmt.Errorf("scanning reverse edge: %w", err)
		}

		if _, seen := visited[fromID]; seen {
			continue
		}

		if maxVisited > 0 && len(visited) >= maxVisited {
			return true, nil
		}

		visited[fromID] = M{depth: depth, edgeKind: kind, via: toID}
		*next = append(*next, fromID)
	}

	return false, rows.Err()
}

func nodesByIDsOn(q sqlQuerier, ids []string) ([]Symbol, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	out := make([]Symbol, 0, len(ids))

	for start := 0; start < len(ids); start += sqlBatch {
		end := min(start+sqlBatch, len(ids))

		encoded, err := json.Marshal(ids[start:end])
		if err != nil {
			return nil, fmt.Errorf("encoding node ids: %w", err)
		}

		rows, err := q.Query(`SELECT `+nodeCols+` FROM nodes n WHERE n.id IN (SELECT value FROM json_each(?))`, string(encoded))
		if err != nil {
			return nil, fmt.Errorf("reading impact nodes: %w", err)
		}

		batch, err := scanSymbols(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, batch...)
	}

	return out, nil
}

// Islands lists the connected pieces, largest first. With detachedOnly it lists
// only those no entry point reaches — the detached trees, which is the list worth
// reading first on a codebase nobody has mapped before.
func (s *Store) Islands(detachedOnly bool, limit int) ([]IslandSummary, error) {
	limit = clampLimit(limit, 50)

	tx, err := s.db.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("starting read transaction for islands: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	query := `SELECT island, COUNT(*),
	                 SUM(kind = 'function'), SUM(kind = 'file'), MAX(reachable)
	          FROM nodes GROUP BY island`
	if detachedOnly {
		query += ` HAVING MAX(reachable) = 0`
	}

	query += ` ORDER BY COUNT(*) DESC LIMIT ?`

	rows, err := tx.Query(query, limit)
	if err != nil {
		return nil, fmt.Errorf("listing islands: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []IslandSummary

	for rows.Next() {
		var (
			isl   IslandSummary
			reach int
		)

		if err := rows.Scan(&isl.ID, &isl.Nodes, &isl.Functions, &isl.Files, &reach); err != nil {
			return nil, fmt.Errorf("scanning island: %w", err)
		}

		isl.Reachable = reach != 0
		out = append(out, isl)
	}

	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Release the cursor before running nested islandRoots queries on the same
	// transaction connection (database/sql rows.Close is idempotent with defer).
	_ = rows.Close()

	for i := range out {
		roots, err := islandRootsOn(tx, out[i].ID)
		if err != nil {
			return nil, err
		}

		out[i].Roots = roots
	}

	return out, nil
}

func islandRootsOn(q sqlQuerier, island int) ([]string, error) {
	rows, err := q.Query(`SELECT id FROM nodes WHERE island = ? AND root = 1 ORDER BY id LIMIT 5`, island)
	if err != nil {
		return nil, fmt.Errorf("reading island %d roots: %w", island, err)
	}

	defer func() { _ = rows.Close() }()

	var out []string

	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("scanning root: %w", err)
		}

		out = append(out, id)
	}

	return out, rows.Err()
}

// Orphans lists nodes nothing depends on and no entry point reaches. These are
// deletion candidates, not dead code proven: an unresolved call is an edge the map
// does not have. Read Stats().Unresolved alongside.
func (s *Store) Orphans(kind string, limit int) ([]Symbol, error) {
	return s.SearchSymbols(&SearchOptions{Kind: kind, OnlyDead: true, Uncalled: true, Limit: limit})
}

// Stats returns the build statistics recorded with the map.
func (s *Store) Stats() (codemap.Stats, error) {
	var raw string

	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = 'stats'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return codemap.Stats{}, fmt.Errorf("%w: no map has been saved", ErrNotFound)
	}

	if err != nil {
		return codemap.Stats{}, fmt.Errorf("reading stats: %w", err)
	}

	var stats codemap.Stats
	if err := json.Unmarshal([]byte(raw), &stats); err != nil {
		return codemap.Stats{}, fmt.Errorf("decoding stats: %w", err)
	}

	return stats, nil
}

// Meta reads one stored metadata value: "root", "level" or "stats".
func (s *Store) Meta(key string) (string, error) {
	var v string

	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("%w: meta %q", ErrNotFound, key)
	}

	if err != nil {
		return "", fmt.Errorf("reading meta %q: %w", key, err)
	}

	return v, nil
}

// SetMeta records value under key beside the map, replacing what was there.
// Save writes the keys "root", "level" and "stats" itself.
func (s *Store) SetMeta(key, value string) error {
	if _, err := s.db.Exec(`INSERT OR REPLACE INTO meta (key, value) VALUES (?,?)`, key, value); err != nil {
		return fmt.Errorf("writing meta %q: %w", key, err)
	}

	return nil
}
