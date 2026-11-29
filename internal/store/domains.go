package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Domain struct {
	ID             string `json:"id"`
	Domain         string `json:"domain"`
	DKIMSelector   string `json:"dkim_selector"`
	DKIMKeyPath    string `json:"dkim_key_path"`
	IsPrimary      bool   `json:"is_primary"`
	Enabled        bool   `json:"enabled"`
	CreatedAt      int64  `json:"created_at"`
	UserCount      int    `json:"user_count"`
	ForwarderCount int    `json:"forwarder_count"`
	MessageCount   int    `json:"message_count"`
}

type Forwarder struct {
	ID           string   `json:"id"`
	SourceEmail  string   `json:"source_email"`
	Domain       string   `json:"domain"`
	Destinations []string `json:"destinations"`
	KeepCopy     bool     `json:"keep_copy"`
	Enabled      bool     `json:"enabled"`
	CreatedAt    int64    `json:"created_at"`
	UpdatedAt    int64    `json:"updated_at"`
}

func normalizeDomain(d string) string {
	return strings.ToLower(strings.TrimSpace(d))
}

func normalizeEmail(e string) string {
	return strings.ToLower(strings.TrimSpace(e))
}

func splitEmailParts(email string) (string, string) {
	clean := normalizeEmail(strings.Trim(email, "<>"))
	parts := strings.SplitN(clean, "@", 2)
	if len(parts) != 2 {
		return clean, ""
	}
	return parts[0], parts[1]
}

// EnsurePrimaryDomain registers or updates the primary domain in the domains table.
func (s *Store) EnsurePrimaryDomain(domain, selector, keyPath string) (*Domain, error) {
	dom := normalizeDomain(domain)
	if dom == "" {
		return nil, fmt.Errorf("domain cannot be empty")
	}
	if selector == "" {
		selector = "default"
	}

	s.mu.Lock()
	tx, err := s.db.Begin()
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}

	_, _ = tx.Exec(`UPDATE domains SET is_primary = 0 WHERE LOWER(domain) != ?`, dom)

	var existingID string
	err = tx.QueryRow(`SELECT id FROM domains WHERE LOWER(domain) = ?`, dom).Scan(&existingID)
	now := time.Now().Unix()

	if err == sql.ErrNoRows {
		existingID = uuid.New().String()
		_, err = tx.Exec(`
			INSERT INTO domains (id, domain, dkim_selector, dkim_key_path, is_primary, enabled, created_at)
			VALUES (?, ?, ?, ?, 1, 1, ?)
		`, existingID, dom, selector, keyPath, now)
		if err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return nil, err
		}
	} else if err == nil {
		_, err = tx.Exec(`
			UPDATE domains
			SET is_primary = 1,
			    enabled = 1,
			    dkim_selector = CASE WHEN ? != '' THEN ? ELSE dkim_selector END,
			    dkim_key_path = CASE WHEN ? != '' THEN ? ELSE dkim_key_path END
			WHERE id = ?
		`, selector, selector, keyPath, keyPath, existingID)
		if err != nil {
			_ = tx.Rollback()
			s.mu.Unlock()
			return nil, err
		}
	} else {
		_ = tx.Rollback()
		s.mu.Unlock()
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	s.mu.Unlock()

	return s.GetDomain(existingID)
}

func (s *Store) ListDomains() ([]*Domain, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rows, err := s.db.Query(`
		SELECT d.id, d.domain, d.dkim_selector, d.dkim_key_path, d.is_primary, d.enabled, d.created_at,
		       (SELECT COUNT(*) FROM users u WHERE LOWER(u.email) LIKE '%@' || LOWER(d.domain)) AS user_count,
		       (SELECT COUNT(*) FROM forwarders f WHERE LOWER(f.domain) = LOWER(d.domain)) AS forwarder_count,
		       (SELECT COUNT(*) FROM messages m JOIN users u ON m.user_id = u.id WHERE LOWER(u.email) LIKE '%@' || LOWER(d.domain)) AS message_count
		FROM domains d
		ORDER BY d.is_primary DESC, d.domain ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*Domain
	for rows.Next() {
		var d Domain
		var isPrimary, enabled int
		if err := rows.Scan(
			&d.ID, &d.Domain, &d.DKIMSelector, &d.DKIMKeyPath,
			&isPrimary, &enabled, &d.CreatedAt,
			&d.UserCount, &d.ForwarderCount, &d.MessageCount,
		); err != nil {
			return nil, err
		}
		d.IsPrimary = isPrimary == 1
		d.Enabled = enabled == 1
		result = append(result, &d)
	}
	return result, nil
}

func (s *Store) GetDomain(idOrName string) (*Domain, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	target := normalizeDomain(idOrName)
	row := s.db.QueryRow(`
		SELECT d.id, d.domain, d.dkim_selector, d.dkim_key_path, d.is_primary, d.enabled, d.created_at,
		       (SELECT COUNT(*) FROM users u WHERE LOWER(u.email) LIKE '%@' || LOWER(d.domain)) AS user_count,
		       (SELECT COUNT(*) FROM forwarders f WHERE LOWER(f.domain) = LOWER(d.domain)) AS forwarder_count,
		       (SELECT COUNT(*) FROM messages m JOIN users u ON m.user_id = u.id WHERE LOWER(u.email) LIKE '%@' || LOWER(d.domain)) AS message_count
		FROM domains d
		WHERE d.id = ? OR LOWER(d.domain) = ?
		LIMIT 1
	`, idOrName, target)

	var d Domain
	var isPrimary, enabled int
	if err := row.Scan(
		&d.ID, &d.Domain, &d.DKIMSelector, &d.DKIMKeyPath,
		&isPrimary, &enabled, &d.CreatedAt,
		&d.UserCount, &d.ForwarderCount, &d.MessageCount,
	); err != nil {
		return nil, err
	}
	d.IsPrimary = isPrimary == 1
	d.Enabled = enabled == 1
	return &d, nil
}

func (s *Store) IsLocalDomain(domain string) bool {
	dom := normalizeDomain(domain)
	if dom == "" {
		return false
	}

	s.mu.RLock()
	defer s.mu.RUnlock()

	var count int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM domains WHERE LOWER(domain) = ? AND enabled = 1`, dom).Scan(&count)
	return err == nil && count > 0
}

func (s *Store) CreateDomain(domain, selector, keyPath string) (*Domain, error) {
	dom := normalizeDomain(domain)
	if dom == "" || !strings.Contains(dom, ".") || strings.ContainsAny(dom, " @/\\") {
		return nil, fmt.Errorf("invalid domain name: %q", domain)
	}
	if selector == "" {
		selector = "default"
	}

	id := uuid.New().String()
	now := time.Now().Unix()

	s.mu.Lock()
	_, err := s.db.Exec(`
		INSERT INTO domains (id, domain, dkim_selector, dkim_key_path, is_primary, enabled, created_at)
		VALUES (?, ?, ?, ?, 0, 1, ?)
	`, id, dom, selector, keyPath, now)
	s.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("failed to add domain: %w", err)
	}

	return s.GetDomain(id)
}

// DeleteDomainCascade deletes a secondary domain along with all tied accounts, messages, blobs, and forwarders.
func (s *Store) DeleteDomainCascade(id, dataDir string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var dom, keyPath string
	var isPrimary int
	err := s.db.QueryRow(`SELECT domain, dkim_key_path, is_primary FROM domains WHERE id = ? OR LOWER(domain) = ? LIMIT 1`, id, normalizeDomain(id)).Scan(&dom, &keyPath, &isPrimary)
	if err != nil {
		return "", fmt.Errorf("domain not found: %w", err)
	}
	if isPrimary == 1 {
		return "", fmt.Errorf("cannot delete the primary domain")
	}

	likePattern := "%@" + strings.ToLower(dom)

	// Collect blob paths for messages belonging to users on this domain before deleting
	var blobPaths []string
	if dataDir != "" {
		rows, err := s.db.Query(`
			SELECT m.raw_blob_path
			FROM messages m
			JOIN users u ON m.user_id = u.id
			WHERE LOWER(u.email) LIKE ? AND m.raw_blob_path != ''
		`, likePattern)
		if err == nil {
			for rows.Next() {
				var p string
				if rows.Scan(&p) == nil && p != "" {
					blobPaths = append(blobPaths, p)
				}
			}
			rows.Close()
		}
	}

	tx, err := s.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	_, _ = tx.Exec(`
		DELETE FROM messages_fts
		WHERE message_id IN (
			SELECT m.id FROM messages m
			JOIN users u ON m.user_id = u.id
			WHERE LOWER(u.email) LIKE ?
		)
	`, likePattern)
	_, _ = tx.Exec(`DELETE FROM email_templates WHERE user_id IN (SELECT id FROM users WHERE LOWER(email) LIKE ?)`, likePattern)
	_, _ = tx.Exec(`DELETE FROM users WHERE LOWER(email) LIKE ?`, likePattern)
	_, _ = tx.Exec(`DELETE FROM forwarders WHERE LOWER(domain) = ?`, strings.ToLower(dom))
	_, err = tx.Exec(`DELETE FROM domains WHERE LOWER(domain) = ?`, strings.ToLower(dom))
	if err != nil {
		return "", err
	}

	if err := tx.Commit(); err != nil {
		return "", err
	}

	if dataDir != "" {
		for _, rel := range blobPaths {
			_ = os.Remove(filepath.Join(dataDir, "blobs", rel))
		}
		if keyPath != "" {
			_ = os.Remove(keyPath)
		}
	}

	return dom, nil
}

// Forwarder CRUD

func (s *Store) ListForwarders(domainFilter string) ([]*Forwarder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var rows *sql.Rows
	var err error
	if dom := normalizeDomain(domainFilter); dom != "" {
		rows, err = s.db.Query(`
			SELECT id, source_email, domain, destinations, keep_copy, enabled, created_at, updated_at
			FROM forwarders
			WHERE LOWER(domain) = ?
			ORDER BY source_email ASC
		`, dom)
	} else {
		rows, err = s.db.Query(`
			SELECT id, source_email, domain, destinations, keep_copy, enabled, created_at, updated_at
			FROM forwarders
			ORDER BY domain ASC, source_email ASC
		`)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*Forwarder
	for rows.Next() {
		f, err := scanForwarderRow(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, f)
	}
	return result, nil
}

func (s *Store) GetForwarderBySource(sourceEmail string) (*Forwarder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	row := s.db.QueryRow(`
		SELECT id, source_email, domain, destinations, keep_copy, enabled, created_at, updated_at
		FROM forwarders
		WHERE LOWER(source_email) = ? AND enabled = 1
		LIMIT 1
	`, normalizeEmail(strings.Trim(sourceEmail, "<>")))

	var f Forwarder
	var destJSON string
	var keepCopy, enabled int
	if err := row.Scan(&f.ID, &f.SourceEmail, &f.Domain, &destJSON, &keepCopy, &enabled, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(destJSON), &f.Destinations)
	f.KeepCopy = keepCopy == 1
	f.Enabled = enabled == 1
	return &f, nil
}

func (s *Store) GetForwarderByID(id string) (*Forwarder, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	row := s.db.QueryRow(`
		SELECT id, source_email, domain, destinations, keep_copy, enabled, created_at, updated_at
		FROM forwarders
		WHERE id = ?
		LIMIT 1
	`, id)

	var f Forwarder
	var destJSON string
	var keepCopy, enabled int
	if err := row.Scan(&f.ID, &f.SourceEmail, &f.Domain, &destJSON, &keepCopy, &enabled, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(destJSON), &f.Destinations)
	f.KeepCopy = keepCopy == 1
	f.Enabled = enabled == 1
	return &f, nil
}

func (s *Store) CreateForwarder(sourceEmail string, destinations []string, keepCopy, enabled bool) (*Forwarder, error) {
	src := normalizeEmail(sourceEmail)
	local, dom := splitEmailParts(src)
	if local == "" || dom == "" || local == "*" {
		return nil, fmt.Errorf("forwarder source must be a specific email address (e.g. alias@domain.com)")
	}

	cleanDests := sanitizeDestinations(destinations, src)
	if len(cleanDests) == 0 {
		return nil, fmt.Errorf("at least one valid destination email is required")
	}

	destJSON, _ := json.Marshal(cleanDests)
	now := time.Now().Unix()
	id := uuid.New().String()
	keepCopyInt, enabledInt := 0, 0
	if keepCopy {
		keepCopyInt = 1
	}
	if enabled {
		enabledInt = 1
	}

	s.mu.Lock()
	_, err := s.db.Exec(`
		INSERT INTO forwarders (id, source_email, domain, destinations, keep_copy, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, id, src, dom, string(destJSON), keepCopyInt, enabledInt, now, now)
	s.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("failed to create forwarder: %w", err)
	}

	return s.GetForwarderByID(id)
}

func (s *Store) UpdateForwarder(id, sourceEmail string, destinations []string, keepCopy, enabled bool) (*Forwarder, error) {
	src := normalizeEmail(sourceEmail)
	local, dom := splitEmailParts(src)
	if local == "" || dom == "" || local == "*" {
		return nil, fmt.Errorf("forwarder source must be a specific email address (e.g. alias@domain.com)")
	}

	cleanDests := sanitizeDestinations(destinations, src)
	if len(cleanDests) == 0 {
		return nil, fmt.Errorf("at least one valid destination email is required")
	}

	destJSON, _ := json.Marshal(cleanDests)
	now := time.Now().Unix()
	keepCopyInt, enabledInt := 0, 0
	if keepCopy {
		keepCopyInt = 1
	}
	if enabled {
		enabledInt = 1
	}

	s.mu.Lock()
	res, err := s.db.Exec(`
		UPDATE forwarders
		SET source_email = ?, domain = ?, destinations = ?, keep_copy = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, src, dom, string(destJSON), keepCopyInt, enabledInt, now, id)
	s.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("failed to update forwarder: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, fmt.Errorf("forwarder not found")
	}

	return s.GetForwarderByID(id)
}

func (s *Store) DeleteForwarder(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	res, err := s.db.Exec(`DELETE FROM forwarders WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("forwarder not found")
	}
	return nil
}

func sanitizeDestinations(destinations []string, excludeSource string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, d := range destinations {
		clean := normalizeEmail(d)
		if clean == "" || !strings.Contains(clean, "@") || clean == excludeSource || seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

func scanForwarderRow(rows *sql.Rows) (*Forwarder, error) {
	var f Forwarder
	var destJSON string
	var keepCopy, enabled int
	if err := rows.Scan(&f.ID, &f.SourceEmail, &f.Domain, &destJSON, &keepCopy, &enabled, &f.CreatedAt, &f.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(destJSON), &f.Destinations)
	f.KeepCopy = keepCopy == 1
	f.Enabled = enabled == 1
	return &f, nil
}
