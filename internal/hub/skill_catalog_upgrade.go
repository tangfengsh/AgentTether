package hub

import (
	"context"
	"encoding/json"
	"log"
	"maps"
	"net/http"
	"slices"

	"agenttether/internal/protocol"
)

// Older builds kept one catalog per space. Only the primary can publish the
// first shared revision, including when the first request came from a standby.
func (s *Server) prepareSharedSkillCatalog(w http.ResponseWriter, ctx context.Context) bool {
	if s.cluster != nil && s.cluster.options.Node == protocol.OfficeHub {
		return true
	}
	var needsImport bool
	err := s.reader().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM skill_sync_revisions)
		AND NOT EXISTS(SELECT 1 FROM skill_sync_revisions WHERE space=?)`, protocol.SharedSkillCatalog).Scan(&needsImport)
	if err == nil && needsImport {
		err = s.importLegacySkillCatalogs(ctx)
	}
	if err != nil {
		internalError(w, err)
	}
	return err == nil
}

func (s *Server) importLegacySkillCatalogs(ctx context.Context) error {
	tx, finish, err := s.beginSQLiteWrite(ctx, "skill_catalog_upgrade")
	if err != nil {
		return err
	}
	defer finish()
	manifest, err := readSkillManifest(ctx, tx)
	if err != nil || manifest.Revision != 0 {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT a.space,a.files FROM skill_sync_revisions a
		WHERE a.space<>? AND a.revision=(SELECT max(b.revision) FROM skill_sync_revisions b WHERE b.space=a.space)
		ORDER BY (a.space=?) DESC,a.created_at DESC,a.space`, manifest.Space, defaultSpace)
	if err != nil {
		return err
	}
	defer rows.Close()
	type legacyCatalog struct{ space, files string }
	var legacy []legacyCatalog
	for rows.Next() {
		var catalog legacyCatalog
		if err := rows.Scan(&catalog.space, &catalog.files); err != nil {
			return err
		}
		legacy = append(legacy, catalog)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = rows.Close()
	if len(legacy) == 0 {
		return nil
	}
	// Keep disagreeing paths in their original history. Existing Workers will
	// reconcile their local copies through the regular conflict handling.
	skipped := 0
	for _, catalog := range legacy {
		var files map[string]protocol.SkillFile
		if err := json.Unmarshal([]byte(catalog.files), &files); err != nil {
			return err
		}
		for _, name := range slices.Sorted(maps.Keys(files)) {
			file := files[name]
			if shared, exists := manifest.Files[name]; exists {
				if shared != file {
					skipped++
				}
				continue
			}
			manifest.Files[name] = file
			if err := protocol.ValidateSkillFiles(manifest.Files); err != nil {
				delete(manifest.Files, name)
				skipped++
				continue
			}
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO skill_sync_contents(space,digest,content)
				SELECT ?,digest,content FROM skill_sync_contents WHERE space=? AND digest=?`, manifest.Space, catalog.space, file.Digest); err != nil {
				return err
			}
		}
	}
	manifest.Revision = 1
	if err := saveSkillManifest(ctx, tx, manifest, "catalog-upgrade"); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	log.Printf("Imported %d files into the shared Skill catalog; retained %d conflicting or over-limit entries in previous catalogs", len(manifest.Files), skipped)
	return nil
}
