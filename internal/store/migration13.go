package store

import "fmt"

// migration13 adds scenes.detail_missing. Existing rows read back as false,
// a scene saved with its detail page. See docs/storage.md.
const migration13 = `ALTER TABLE scenes ADD COLUMN detail_missing INTEGER NOT NULL DEFAULT 0`

func (s *SQLite) applyMigration13() error {
	var n int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM pragma_table_info('scenes') WHERE name = 'detail_missing'`,
	).Scan(&n); err != nil {
		return fmt.Errorf("inspecting scenes: %w", err)
	}
	if n > 0 {
		return s.applyMigration("", 13)
	}
	return s.applyMigration(migration13, 13)
}
