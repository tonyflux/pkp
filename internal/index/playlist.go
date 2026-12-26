package index

import "context"

// PlaylistItem omits artwork, links and other metadata that the player
// doesn't need to order a folder. The service revalidates before playback.
type PlaylistItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Size int64  `json:"size"`
}

func (s *Store) Playlist(ctx context.Context, parent, category string) ([]PlaylistItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, size FROM files
		WHERE parent_id=? AND trashed=0 AND kind='drive#file' AND category=?
		AND phase='PHASE_TYPE_COMPLETE' AND delete_time='' AND name<>'' AND id<>parent_id
		AND rtrim(name_lower, ' .') NOT LIKE '%.pkp' AND lower(file_extension) NOT IN ('pkp','.pkp')`, parent, category)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []PlaylistItem
	for rows.Next() {
		var item PlaylistItem
		if err := rows.Scan(&item.ID, &item.Name, &item.Size); err != nil {
			return nil, err
		}
		list = append(list, item)
	}
	return list, rows.Err()
}
