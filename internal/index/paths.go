package index

import (
	"fmt"
	"slices"
)

// ParentPaths resolves just the containing folders of one page. A shared
// ancestor at the same depth is visited once, not once per descendant.
func (s *Store) ParentPaths(page []Row) (map[string][]Crumb, error) {
	paths := make(map[string][]Crumb)
	var ids []string
	for i := range page {
		id := page[i].ParentID
		if _, seen := paths[id]; !seen {
			paths[id] = []Crumb{}
			if id != "" {
				ids = append(ids, id)
			}
		}
	}
	if len(ids) == 0 {
		return paths, nil
	}
	if len(ids) == 1 {
		id := ids[0]
		crumbs, err := s.Path(id)
		if err != nil {
			return nil, err
		}
		paths[id] = crumbs
		return paths, nil
	}

	type node struct{ name, parent string }
	// Keep all batches on the same snapshot even if another connection
	// renames a common ancestor during a media-library enumeration.
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	nodes := make(map[string]node, len(ids))
	for batch := range slices.Chunk(ids, inBatch) {
		args := make([]any, len(batch)+1)
		for i, id := range batch {
			args[i] = id
		}
		args[len(batch)] = maxDepth
		rows, err := tx.Query(`WITH RECURSIVE chain(id, name, parent_id, depth) AS (
  SELECT id, name, parent_id, 1 FROM files WHERE id IN (`+placeholders(len(batch))+`)
  UNION
  SELECT f.id, f.name, f.parent_id, c.depth+1 FROM chain c JOIN files f ON f.id=c.parent_id
  WHERE c.parent_id!='' AND c.depth<?)
SELECT id, name, parent_id FROM chain`, args...)
		if err != nil {
			return nil, fmt.Errorf("index: page paths: %w", err)
		}
		for rows.Next() {
			var id string
			var n node
			if err := rows.Scan(&id, &n.name, &n.parent); err != nil {
				rows.Close()
				return nil, fmt.Errorf("index: page paths: %w", err)
			}
			nodes[id] = n
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("index: page paths: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	// Match Path even for broken links, cycles and trash. Never cache a
	// rendered path across pages: sync can move any ancestor between reads.
	for parent, crumbs := range paths {
		for id := parent; id != "" && len(crumbs) < maxDepth; {
			n, ok := nodes[id]
			if !ok {
				break
			}
			crumbs = append(crumbs, Crumb{ID: id, Name: n.name})
			id = n.parent
		}
		slices.Reverse(crumbs)
		paths[parent] = crumbs
	}
	return paths, nil
}
