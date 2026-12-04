package store

import (
	"database/sql"
	"encoding/json"
	stdhtml "html"
	"io"
	"io/fs"
	stdmime "mime"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

type StorageStats struct {
	DBSizeBytes       int64 `json:"db_size_bytes"`
	BlobsSizeBytes    int64 `json:"blobs_size_bytes"`
	BlobsFileCount    int   `json:"blobs_file_count"`
	OrphanedFileCount int   `json:"orphaned_file_count"`
	OrphanedBytes     int64 `json:"orphaned_bytes"`
	MessageCount      int   `json:"message_count"`
	TrashSpamCount    int   `json:"trash_spam_count"`
}

type StorageCleanupResult struct {
	RemovedOrphans int   `json:"removed_orphans"`
	PurgedMessages int   `json:"purged_messages"`
	ReclaimedBytes int64 `json:"reclaimed_bytes"`
	DBSizeBytes    int64 `json:"db_size_bytes"`
	BlobsSizeBytes int64 `json:"blobs_size_bytes"`
	BlobsFileCount int   `json:"blobs_file_count"`
}

// extractAttachmentPaths parses attachment JSON and returns normalized relative blob paths.
func extractAttachmentPaths(attJSON string) []string {
	if attJSON == "" || attJSON == "[]" {
		return nil
	}
	var atts []AttachmentMeta
	if err := json.Unmarshal([]byte(attJSON), &atts); err != nil {
		return nil
	}
	var paths []string
	for _, a := range atts {
		if p := strings.TrimSpace(a.Path); p != "" {
			paths = append(paths, filepath.ToSlash(p))
		}
	}
	return paths
}

func collectBlobsFromQuery(db *sql.DB, query string, args ...any) []string {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()

	seen := make(map[string]bool)
	var paths []string
	for rows.Next() {
		var rawPath, attJSON string
		if rows.Scan(&rawPath, &attJSON) != nil {
			continue
		}
		if p := strings.TrimSpace(rawPath); p != "" {
			norm := filepath.ToSlash(p)
			if !seen[norm] {
				seen[norm] = true
				paths = append(paths, norm)
			}
		}
		for _, ap := range extractAttachmentPaths(attJSON) {
			if !seen[ap] {
				seen[ap] = true
				paths = append(paths, ap)
			}
		}
	}
	return paths
}

// cleanupUnreferencedBlobs removes each candidate blob file only if no remaining
// message in SQLite references it, and prunes any resulting empty subdirectories.
func (s *Store) cleanupUnreferencedBlobs(candidates []string) (int, int64) {
	if s.dataDir == "" || len(candidates) == 0 {
		return 0, 0
	}

	blobsRoot := filepath.Join(s.dataDir, "blobs")
	removed := 0
	var reclaimed int64

	for _, rel := range candidates {
		cleanRel := filepath.Clean(rel)
		if cleanRel == "." || strings.HasPrefix(cleanRel, "..") {
			continue
		}
		slashRel := filepath.ToSlash(cleanRel)
		nativeRel := filepath.FromSlash(slashRel)

		// Verify no other message row (e.g. Sent copy or another recipient) still uses this file.
		var refCount int
		s.mu.RLock()
		err := s.db.QueryRow(`
			SELECT COUNT(*) FROM messages
			WHERE raw_blob_path = ? OR raw_blob_path = ?
			   OR attachments LIKE ? OR attachments LIKE ?
		`, slashRel, nativeRel, "%"+slashRel+"%", "%"+nativeRel+"%").Scan(&refCount)
		s.mu.RUnlock()

		if err != nil || refCount > 0 {
			continue
		}

		absPath := filepath.Join(blobsRoot, nativeRel)
		if info, statErr := os.Stat(absPath); statErr == nil && !info.IsDir() {
			if os.Remove(absPath) == nil {
				removed++
				reclaimed += info.Size()
				pruneEmptyParentDirs(filepath.Dir(absPath), blobsRoot)
			}
		}
	}

	return removed, reclaimed
}

func pruneEmptyParentDirs(dir, stopAt string) {
	cleanStop := filepath.Clean(stopAt)
	for {
		cleanDir := filepath.Clean(dir)
		if cleanDir == cleanStop || !strings.HasPrefix(cleanDir, cleanStop) {
			return
		}
		entries, err := os.ReadDir(cleanDir)
		if err != nil || len(entries) > 0 {
			return
		}
		if os.Remove(cleanDir) != nil {
			return
		}
		dir = filepath.Dir(cleanDir)
	}
}

func (s *Store) buildReferencedBlobSetLocked() map[string]bool {
	referenced := make(map[string]bool)
	rows, err := s.db.Query(`SELECT raw_blob_path, COALESCE(attachments, '[]') FROM messages`)
	if err != nil {
		return referenced
	}
	defer rows.Close()

	for rows.Next() {
		var rawPath, attJSON string
		if rows.Scan(&rawPath, &attJSON) != nil {
			continue
		}
		if p := strings.TrimSpace(rawPath); p != "" {
			referenced[filepath.ToSlash(filepath.Clean(p))] = true
		}
		for _, ap := range extractAttachmentPaths(attJSON) {
			referenced[filepath.ToSlash(filepath.Clean(ap))] = true
		}
	}
	return referenced
}

func (s *Store) GetStorageStats() (*StorageStats, error) {
	stats := &StorageStats{}

	if s.dataDir != "" {
		dbPath := filepath.Join(s.dataDir, "mail.db")
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if info, err := os.Stat(dbPath + suffix); err == nil {
				stats.DBSizeBytes += info.Size()
			}
		}
	}

	s.mu.RLock()
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&stats.MessageCount)
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM messages WHERE LOWER(folder) IN ('trash', 'spam')`).Scan(&stats.TrashSpamCount)
	referenced := s.buildReferencedBlobSetLocked()
	s.mu.RUnlock()

	if s.dataDir != "" {
		blobsRoot := filepath.Join(s.dataDir, "blobs")
		_ = filepath.WalkDir(blobsRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return nil
			}
			stats.BlobsFileCount++
			stats.BlobsSizeBytes += info.Size()

			if rel, relErr := filepath.Rel(blobsRoot, path); relErr == nil {
				if !referenced[filepath.ToSlash(filepath.Clean(rel))] {
					stats.OrphanedFileCount++
					stats.OrphanedBytes += info.Size()
				}
			}
			return nil
		})
	}

	return stats, nil
}

// CleanupStorage optionally purges Trash/Spam older than purgeOlderThanDays (>0),
// removes all unreferenced blob files + empty directories, and vacuums SQLite.
func (s *Store) CleanupStorage(purgeOlderThanDays int) (*StorageCleanupResult, error) {
	res := &StorageCleanupResult{}

	if purgeOlderThanDays > 0 {
		cutoff := time.Now().Add(-time.Duration(purgeOlderThanDays) * 24 * time.Hour).Unix()
		s.mu.Lock()
		tx, err := s.db.Begin()
		if err == nil {
			_, _ = tx.Exec(`
				DELETE FROM messages_fts
				WHERE message_id IN (
					SELECT id FROM messages
					WHERE LOWER(folder) IN ('trash', 'spam') AND created_at < ?
				)
			`, cutoff)
			delRes, delErr := tx.Exec(`
				DELETE FROM messages
				WHERE LOWER(folder) IN ('trash', 'spam') AND created_at < ?
			`, cutoff)
			if delErr == nil {
				if n, _ := delRes.RowsAffected(); n > 0 {
					res.PurgedMessages = int(n)
				}
				_ = tx.Commit()
			} else {
				_ = tx.Rollback()
			}
		}
		s.mu.Unlock()
	}

	// Build referenced set and sweep all orphaned files from blobs/
	s.mu.RLock()
	referenced := s.buildReferencedBlobSetLocked()
	s.mu.RUnlock()

	if s.dataDir != "" {
		blobsRoot := filepath.Join(s.dataDir, "blobs")
		var dirs []string
		_ = filepath.WalkDir(blobsRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				if filepath.Clean(path) != filepath.Clean(blobsRoot) {
					dirs = append(dirs, path)
				}
				return nil
			}
			info, infoErr := d.Info()
			if infoErr != nil {
				return nil
			}
			rel, relErr := filepath.Rel(blobsRoot, path)
			if relErr != nil {
				return nil
			}
			if !referenced[filepath.ToSlash(filepath.Clean(rel))] {
				if os.Remove(path) == nil {
					res.RemovedOrphans++
					res.ReclaimedBytes += info.Size()
				}
			}
			return nil
		})

		// Prune empty directories bottom-up
		for i := len(dirs) - 1; i >= 0; i-- {
			pruneEmptyParentDirs(dirs[i], blobsRoot)
		}
	}

	// Checkpoint WAL and VACUUM SQLite to reclaim deleted row space
	s.mu.Lock()
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	_, _ = s.db.Exec(`VACUUM`)
	s.mu.Unlock()

	afterStats, err := s.GetStorageStats()
	if err == nil {
		res.DBSizeBytes = afterStats.DBSizeBytes
		res.BlobsSizeBytes = afterStats.BlobsSizeBytes
		res.BlobsFileCount = afterStats.BlobsFileCount
	}

	return res, nil
}

var (
	reHTMLComment = regexp.MustCompile(`(?is)<!--[\s\S]*?-->`)
	reHTMLHidden  = regexp.MustCompile(`(?is)<(head|style|script|title|noscript)\b[^>]*>[\s\S]*?</(head|style|script|title|noscript)>`)
	reHTMLTag     = regexp.MustCompile(`(?s)<[^>]+>`)
)

// DecodeRFC2047 decodes RFC 2047 encoded-word email headers (e.g. =?utf-8?B?...?=).
func DecodeRFC2047(s string) string {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "=?") {
		return s
	}
	dec := &stdmime.WordDecoder{
		CharsetReader: func(charset string, input io.Reader) (io.Reader, error) {
			return input, nil
		},
	}
	if decoded, err := dec.DecodeHeader(s); err == nil && decoded != "" {
		return strings.TrimSpace(decoded)
	}
	return s
}

// LooksLikeHTML returns true if s appears to contain raw HTML markup.
func LooksLikeHTML(s string) bool {
	lower := strings.ToLower(s)
	return strings.Contains(lower, "<html") ||
		strings.Contains(lower, "<body") ||
		strings.Contains(lower, "<div") ||
		strings.Contains(lower, "<table") ||
		strings.Contains(lower, "<style")
}

// StripHTML removes HTML comments, style/script/head blocks, and tags, then unescapes entities.
func StripHTML(raw string) string {
	if raw == "" {
		return ""
	}
	s := reHTMLComment.ReplaceAllString(raw, " ")
	s = reHTMLHidden.ReplaceAllString(s, " ")
	s = reHTMLTag.ReplaceAllString(s, " ")
	s = stdhtml.UnescapeString(s)
	s = strings.ReplaceAll(s, "\u00a0", " ")
	return strings.Join(strings.Fields(s), " ")
}

// RepairMessageFormatting decodes any existing RFC 2047 subjects and cleans HTML/CSS
// snippets and fallback plain-text bodies already stored in SQLite.
func (s *Store) RepairMessageFormatting() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rows, err := s.db.Query(`
		SELECT id, COALESCE(subject, ''), COALESCE(snippet, ''), COALESCE(body_text, ''), COALESCE(body_html, '')
		FROM messages
		WHERE subject LIKE '%=?%'
		   OR body_html != ''
		   OR body_text LIKE '%<%'
		   OR snippet LIKE '%{%'
		   OR snippet LIKE '%<%'
		   OR snippet LIKE '%&%'
	`)
	if err != nil {
		return err
	}

	type repairItem struct {
		id       string
		subject  string
		snippet  string
		bodyText string
		bodyHTML string
	}
	var updates []repairItem

	for rows.Next() {
		var id, subj, snip, bText, bHTML string
		if rows.Scan(&id, &subj, &snip, &bText, &bHTML) != nil {
			continue
		}

		newSubj := DecodeRFC2047(subj)
		newText := bText
		newHTML := bHTML

		trimmedText := strings.TrimSpace(bText)
		if bHTML == "" && LooksLikeHTML(trimmedText) {
			newHTML = bText
			newText = StripHTML(bText)
		} else if trimmedText == "" && bHTML != "" {
			newText = StripHTML(bHTML)
		} else if LooksLikeHTML(trimmedText) {
			newText = StripHTML(trimmedText)
		}

		plainForSnip := strings.TrimSpace(newText)
		if plainForSnip == "" && newHTML != "" {
			plainForSnip = StripHTML(newHTML)
		}
		plainForSnip = strings.Join(strings.Fields(plainForSnip), " ")
		newSnip := plainForSnip
		if len(newSnip) > 160 {
			newSnip = newSnip[:157] + "..."
		}

		if newSubj != subj || newSnip != snip || newText != bText || newHTML != bHTML {
			updates = append(updates, repairItem{
				id:       id,
				subject:  newSubj,
				snippet:  newSnip,
				bodyText: newText,
				bodyHTML: newHTML,
			})
		}
	}
	rows.Close()

	if len(updates) == 0 {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	for _, u := range updates {
		_, _ = tx.Exec(`
			UPDATE messages
			SET subject = ?, snippet = ?, body_text = ?, body_html = ?
			WHERE id = ?
		`, u.subject, u.snippet, u.bodyText, u.bodyHTML, u.id)
		_, _ = tx.Exec(`
			UPDATE messages_fts
			SET subject = ?, body_text = ?
			WHERE message_id = ?
		`, u.subject, u.bodyText, u.id)
	}

	return tx.Commit()
}

// EncryptExistingUserData encrypts any legacy plaintext user TOTP secrets, recovery codes,
// message bodies/subjects/snippets, and email templates in SQLite using the hybrid PQC keyring,
// and purges plaintext content from messages_fts.
func (s *Store) EncryptExistingUserData() error {
	if s.pqcKeyring == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Encrypt user TOTP secrets & recovery codes
	uRows, err := tx.Query(`SELECT id, COALESCE(totp_secret, ''), COALESCE(totp_recovery_codes, '') FROM users`)
	if err == nil {
		type uUpd struct{ id, sec, rec string }
		var uList []uUpd
		for uRows.Next() {
			var id, sec, rec string
			if uRows.Scan(&id, &sec, &rec) == nil {
				encSec := s.encryptField(sec)
				encRec := s.encryptField(rec)
				if encSec != sec || encRec != rec {
					uList = append(uList, uUpd{id, encSec, encRec})
				}
			}
		}
		uRows.Close()
		for _, u := range uList {
			_, _ = tx.Exec(`UPDATE users SET totp_secret = ?, totp_recovery_codes = ? WHERE id = ?`, u.sec, u.rec, u.id)
		}
	}

	// 2. Encrypt message subjects, snippets, and bodies
	mRows, err := tx.Query(`
		SELECT id, COALESCE(subject, ''), COALESCE(snippet, ''), COALESCE(body_text, ''), COALESCE(body_html, '')
		FROM messages
		WHERE (subject != '' AND subject NOT LIKE 'MMHYB1:%')
		   OR (snippet != '' AND snippet NOT LIKE 'MMHYB1:%')
		   OR (body_text != '' AND body_text NOT LIKE 'MMHYB1:%')
		   OR (body_html != '' AND body_html NOT LIKE 'MMHYB1:%')
	`)
	if err == nil {
		type mUpd struct{ id, subj, snip, bText, bHTML string }
		var mList []mUpd
		for mRows.Next() {
			var id, subj, snip, bText, bHTML string
			if mRows.Scan(&id, &subj, &snip, &bText, &bHTML) == nil {
				mList = append(mList, mUpd{
					id:    id,
					subj:  s.encryptField(subj),
					snip:  s.encryptField(snip),
					bText: s.encryptField(bText),
					bHTML: s.encryptField(bHTML),
				})
			}
		}
		mRows.Close()
		for _, m := range mList {
			_, _ = tx.Exec(`UPDATE messages SET subject = ?, snippet = ?, body_text = ?, body_html = ? WHERE id = ?`,
				m.subj, m.snip, m.bText, m.bHTML, m.id)
		}
	}

	// 3. Encrypt email templates
	tRows, err := tx.Query(`SELECT id, COALESCE(subject, ''), COALESCE(body, '') FROM email_templates`)
	if err == nil {
		type tUpd struct{ id, subj, body string }
		var tList []tUpd
		for tRows.Next() {
			var id, subj, body string
			if tRows.Scan(&id, &subj, &body) == nil {
				encSubj := s.encryptField(subj)
				encBody := s.encryptField(body)
				if encSubj != subj || encBody != body {
					tList = append(tList, tUpd{id, encSubj, encBody})
				}
			}
		}
		tRows.Close()
		for _, t := range tList {
			_, _ = tx.Exec(`UPDATE email_templates SET subject = ?, body = ? WHERE id = ?`, t.subj, t.body, t.id)
		}
	}

	// Clear plaintext FTS5 index so no unencrypted message content remains on disk
	_, _ = tx.Exec(`DELETE FROM messages_fts`)

	return tx.Commit()
}
